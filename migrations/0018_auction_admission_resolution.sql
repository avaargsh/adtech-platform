-- V0.3 extension of the single source 0017 authority. Terminal resolution
-- is NOT a new attempt, a DSP outcome, a lease, or a financial transition.
BEGIN;
CREATE ROLE adtech_budget_admission_resolver NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_budget.auction_admission_resolution (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 claim_generation bigint NOT NULL CHECK (claim_generation>0),
 closed_generation bigint NOT NULL CHECK (closed_generation>claim_generation),
 operation_id text NOT NULL CHECK (operation_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 reason text NOT NULL CHECK (reason='STALE_UNRESOLVED'),
 resolved_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (tenant_id,auction_id,impression_id),
 UNIQUE (tenant_id,operation_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id) REFERENCES adtech_budget.auction_admission_claim(tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id) REFERENCES adtech_budget.auction_decision(tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,claim_generation) REFERENCES adtech_budget.auction_admission_epoch(tenant_id,generation),
 FOREIGN KEY (tenant_id,closed_generation) REFERENCES adtech_budget.auction_admission_epoch(tenant_id,generation)
);
ALTER TABLE adtech_budget.auction_admission_resolution OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.auction_admission_resolution FROM PUBLIC;
GRANT SELECT ON adtech_budget.auction_admission_resolution TO adtech_budget_auditor;
CREATE TRIGGER admission_resolution_immutable BEFORE UPDATE OR DELETE ON adtech_budget.auction_admission_resolution
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- Only an explicitly named, exact stale claim can be closed. Serialize with
-- projection, claim, and all first-decision writes under the SAME source
-- admission lock. The old token cannot commit after source epoch advances.
-- The canonical no-winner row is terminal non-delivery, NOT DSP evidence.
CREATE FUNCTION adtech_budget.resolve_stale_auction_claim(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_claim_generation bigint,p_expected_head bigint,p_operation text
) RETURNS text LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE c adtech_budget.auction_admission_claim%ROWTYPE;
 e adtech_budget.auction_admission_epoch%ROWTYPE;
 prior adtech_budget.auction_admission_resolution%ROWTYPE;
 head bigint;
BEGIN
 IF p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction
 OR p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression
 OR p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR p_claim_generation IS NULL OR p_claim_generation<=0 OR p_expected_head IS NULL OR p_expected_head<=p_claim_generation
 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid stale claim resolution identity' USING ERRCODE='23514';
 END IF;
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 SELECT * INTO c FROM adtech_budget.auction_admission_claim
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RAISE EXCEPTION 'no durable claim to resolve' USING ERRCODE='23514'; END IF;
 SELECT * INTO STRICT e FROM adtech_budget.auction_admission_epoch
  WHERE tenant_id=p_tenant AND generation=c.generation;
 IF c.generation IS DISTINCT FROM p_claim_generation OR c.currency IS DISTINCT FROM p_currency
 OR c.floor_micro_cpm IS DISTINCT FROM p_floor OR e.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'stale claim resolution identity conflict' USING ERRCODE='23505';
 END IF;

 -- Exact successful operation remains recoverable after a subsequent
 -- cutover; changed operation, identity, or expected head cannot replay it.
 SELECT * INTO prior FROM adtech_budget.auction_admission_resolution
  WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF FOUND THEN
  IF prior.auction_id IS DISTINCT FROM p_auction OR prior.impression_id IS DISTINCT FROM p_impression
   OR prior.claim_generation IS DISTINCT FROM p_claim_generation OR prior.closed_generation IS DISTINCT FROM p_expected_head THEN
   RAISE EXCEPTION 'resolution operation conflict' USING ERRCODE='23505';
  END IF;
  IF NOT EXISTS (SELECT 1 FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime) d WHERE d.bidder_id IS NULL) THEN
   RAISE EXCEPTION 'resolution canonical row mismatch' USING ERRCODE='23514';
  END IF;
  RETURN 'SEALED_NO_DELIVERY';
 END IF;
 IF EXISTS(SELECT 1 FROM adtech_budget.auction_admission_resolution
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression) THEN
  RAISE EXCEPTION 'claim already resolved by another operation' USING ERRCODE='23505';
 END IF;

 SELECT generation INTO head FROM adtech_budget.auction_admission_epoch
  WHERE tenant_id=p_tenant ORDER BY generation DESC LIMIT 1;
 IF head IS DISTINCT FROM p_expected_head OR head<=c.generation THEN
  RAISE EXCEPTION 'source epoch not advanced as expected' USING ERRCODE='40001';
 END IF;
 -- A canonical winner or no-fill already committed is authoritative. Do not
 -- change it or issue a resolution receipt claiming it was abandoned.
 IF EXISTS(SELECT 1 FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime)) THEN
  RETURN 'ALREADY_COMMITTED';
 END IF;
 -- Defensive check for legacy/manual financial artifacts. Legacy credentials
 -- are not authorized for the fenced path and their writes are not covered by
 -- this admission lock. Resolution never repairs or releases such artifacts.
 IF EXISTS(SELECT 1 FROM adtech_budget.reservation
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression) THEN
  RAISE EXCEPTION 'unexpected prior reservation' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_budget.auction_decision
  (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version)
  VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime);
 INSERT INTO adtech_budget.auction_admission_resolution
  (tenant_id,auction_id,impression_id,claim_generation,closed_generation,operation_id,reason)
  VALUES(p_tenant,p_auction,p_impression,p_claim_generation,p_expected_head,p_operation,'STALE_UNRESOLVED');
 RETURN 'SEALED_NO_DELIVERY';
END $$;
ALTER FUNCTION adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_admission_resolver;
GRANT EXECUTE ON FUNCTION adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text) TO adtech_budget_admission_resolver;

-- Preserve schema17 observer signature and ACL. The new receipt must not
-- be misclassified as an ordinary no-fill. No new observer capability.
CREATE OR REPLACE FUNCTION adtech_budget.observe_auction_admission(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint
) RETURNS TABLE(state text,source_generation bigint,claim_generation bigint,claimed_at timestamptz,claim_runtime text,decision_runtime text,closed_generation bigint)
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE
 head bigint;
 c adtech_budget.auction_admission_claim%ROWTYPE;
 d adtech_budget.auction_decision%ROWTYPE;
 r adtech_budget.auction_admission_resolution%ROWTYPE;
 runtime text;
BEGIN
 IF p_tenant IS NULL OR octet_length(p_tenant) NOT BETWEEN 1 AND 128 OR btrim(p_tenant)<>p_tenant
 OR p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction
 OR p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression
 OR p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0 THEN
  RAISE EXCEPTION 'invalid admission observation identity' USING ERRCODE='23514';
 END IF;
 SELECT COALESCE(max(e.generation),0) INTO head FROM adtech_budget.auction_admission_epoch e WHERE e.tenant_id=p_tenant;
 SELECT * INTO c FROM adtech_budget.auction_admission_claim WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 SELECT * INTO d FROM adtech_budget.auction_decision WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 SELECT * INTO r FROM adtech_budget.auction_admission_resolution WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF (c.auction_id IS NOT NULL AND (c.currency IS DISTINCT FROM p_currency OR c.floor_micro_cpm IS DISTINCT FROM p_floor))
 OR (d.auction_id IS NOT NULL AND (d.currency IS DISTINCT FROM p_currency OR d.floor_micro_cpm IS DISTINCT FROM p_floor)) THEN
  RAISE EXCEPTION 'admission observation request conflict' USING ERRCODE='23505';
 END IF;
 IF c.auction_id IS NOT NULL THEN
  SELECT e.runtime_version INTO runtime FROM adtech_budget.auction_admission_epoch e WHERE e.tenant_id=p_tenant AND e.generation=c.generation;
  IF runtime IS NULL OR c.generation>head OR (d.auction_id IS NOT NULL AND d.config_version IS DISTINCT FROM runtime) THEN
   RAISE EXCEPTION 'inconsistent admission evidence' USING ERRCODE='23514';
  END IF;
 END IF;
 IF r.auction_id IS NOT NULL AND (c.auction_id IS NULL OR d.auction_id IS NULL OR d.bidder_id IS NOT NULL
  OR r.claim_generation IS DISTINCT FROM c.generation OR r.closed_generation<=c.generation
  OR r.closed_generation>head OR r.reason IS DISTINCT FROM 'STALE_UNRESOLVED') THEN
  RAISE EXCEPTION 'inconsistent admission resolution evidence' USING ERRCODE='23514';
 END IF;
 RETURN QUERY SELECT
  CASE WHEN r.auction_id IS NOT NULL THEN 'SEALED_NO_DELIVERY'
       WHEN d.auction_id IS NOT NULL AND d.bidder_id IS NULL THEN 'COMMITTED_NO_FILL'
       WHEN d.auction_id IS NOT NULL THEN 'COMMITTED_WINNER'
       WHEN c.auction_id IS NULL THEN 'ABSENT'
       WHEN c.generation=head THEN 'UNRESOLVED_CURRENT'
       ELSE 'UNRESOLVED_STALE' END,
  head,COALESCE(c.generation,0),c.claimed_at,COALESCE(runtime,''),COALESCE(d.config_version,''),COALESCE(r.closed_generation,0);
END $$;

COMMIT;
