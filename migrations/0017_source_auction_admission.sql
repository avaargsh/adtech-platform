-- V0.3 only. Source-local generation fence and one-shot first-auction claim.
-- Control and source are distinct databases: a trusted projector supplies the
-- independently read effective tuple. This is not an atomic cross-DB cutover.
BEGIN;
CREATE ROLE adtech_budget_admission_projector NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_fenced_trader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_admission_observer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
ALTER TABLE adtech_budget.policy_projection_installation
 ADD CONSTRAINT policy_projection_admission_identity UNIQUE(tenant_id,runtime_version,snapshot_version);

CREATE TABLE adtech_budget.auction_admission_epoch (
 tenant_id text NOT NULL,
 generation bigint NOT NULL CHECK (generation>0),
 previous_generation bigint NOT NULL CHECK (previous_generation>=0 AND previous_generation<generation),
 operation_id text NOT NULL CHECK (operation_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 runtime_version text NOT NULL,
 snapshot_version text NOT NULL,
 worker_ids text[] NOT NULL CHECK (cardinality(worker_ids) BETWEEN 1 AND 32),
 PRIMARY KEY(tenant_id,generation),
 UNIQUE(tenant_id,operation_id),
 FOREIGN KEY(tenant_id,runtime_version,snapshot_version) REFERENCES adtech_budget.policy_projection_installation(tenant_id,runtime_version,snapshot_version)
);
CREATE TABLE adtech_budget.auction_admission_claim (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 currency text NOT NULL CHECK (currency COLLATE "C" ~ '^[A-Z]{3}$'),
 floor_micro_cpm bigint NOT NULL CHECK (floor_micro_cpm>=0),
 generation bigint NOT NULL,
 worker_id text NOT NULL,
 token_digest bytea NOT NULL CHECK (octet_length(token_digest)=32),
 -- Insertion time, not DSP execution/commit evidence or a reclaim deadline.
 claimed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,auction_id,impression_id),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_budget.auction_admission_epoch(tenant_id,generation)
);
CREATE INDEX auction_admission_claim_age_idx ON adtech_budget.auction_admission_claim(tenant_id,claimed_at,auction_id COLLATE "C",impression_id COLLATE "C");
ALTER TABLE adtech_budget.auction_admission_epoch OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.auction_admission_claim OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.auction_admission_epoch,adtech_budget.auction_admission_claim FROM PUBLIC;
GRANT SELECT ON adtech_budget.auction_admission_epoch,adtech_budget.auction_admission_claim TO adtech_budget_auditor;
CREATE TRIGGER admission_epoch_immutable BEFORE UPDATE OR DELETE ON adtech_budget.auction_admission_epoch
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();
CREATE TRIGGER admission_claim_immutable BEFORE UPDATE OR DELETE ON adtech_budget.auction_admission_claim
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- All source epoch changes and first-decision writes share a short
-- transaction lock, including the absent-head/legacy bootstrap race.
-- Hash collisions only conservatively serialize independent tenants.
CREATE FUNCTION adtech_budget.lock_auction_admission(p_tenant text) RETURNS void
 LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 -- A transaction-level advisory lock does not refresh repeatable-read
 -- snapshots. Reject those callers rather than allowing a stale head.
 IF current_setting('transaction_isolation') <> 'read committed' THEN
  RAISE EXCEPTION 'auction admission requires read committed' USING ERRCODE='25001';
 END IF;
 IF p_tenant IS NULL OR octet_length(p_tenant) NOT BETWEEN 1 AND 128 OR btrim(p_tenant)<>p_tenant THEN
  RAISE EXCEPTION 'invalid auction tenant' USING ERRCODE='23514';
 END IF;
 PERFORM pg_advisory_xact_lock(hashtextextended(p_tenant,417032::bigint));
END $$;
ALTER FUNCTION adtech_budget.lock_auction_admission(text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.lock_auction_admission(text) FROM PUBLIC;

CREATE FUNCTION adtech_budget.project_auction_admission_epoch(
 p_tenant text,p_generation bigint,p_expected bigint,p_operation text,p_runtime text,p_snapshot text,p_raw bytea,p_workers text[]
) RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE; installed adtech_budget.policy_projection_installation%ROWTYPE;
 workers text[];
BEGIN
 IF p_generation IS NULL OR p_expected IS NULL OR p_expected<0 OR p_generation<=p_expected
 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_raw IS NULL OR octet_length(p_raw) NOT BETWEEN 1 AND 65536
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_workers IS NULL OR array_ndims(p_workers) IS DISTINCT FROM 1 OR cardinality(p_workers) NOT BETWEEN 1 AND 32
 OR EXISTS(SELECT 1 FROM unnest(p_workers) w WHERE w IS NULL OR w COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$') THEN
  RAISE EXCEPTION 'invalid source admission epoch' USING ERRCODE='23514';
 END IF;
 SELECT array_agg(DISTINCT w COLLATE "C" ORDER BY w COLLATE "C") INTO workers FROM unnest(p_workers) w;
 IF cardinality(workers)<>cardinality(p_workers) THEN RAISE EXCEPTION 'duplicate admission worker' USING ERRCODE='23514'; END IF;
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 SELECT * INTO e FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant ORDER BY generation DESC LIMIT 1;
 IF e.generation=p_generation THEN
  IF e.previous_generation=p_expected AND e.operation_id=p_operation AND e.runtime_version=p_runtime AND e.snapshot_version=p_snapshot AND e.worker_ids=workers THEN
   PERFORM adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,p_raw);
   RETURN e.generation;
  END IF;
  RAISE EXCEPTION 'source admission epoch conflict' USING ERRCODE='23505';
 END IF;
 IF COALESCE(e.generation,0)<>p_expected THEN RAISE EXCEPTION 'source admission epoch CAS failed' USING ERRCODE='40001'; END IF;
 SELECT * INTO installed FROM adtech_budget.policy_projection_installation WHERE tenant_id=p_tenant AND runtime_version=p_runtime;
 IF NOT FOUND OR installed.snapshot_version IS DISTINCT FROM p_snapshot OR installed.canonical_bytes IS DISTINCT FROM p_raw THEN RAISE EXCEPTION 'source projection absent or mismatched' USING ERRCODE='23514'; END IF;
 PERFORM adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,p_raw);
 INSERT INTO adtech_budget.auction_admission_epoch VALUES(p_tenant,p_generation,p_expected,p_operation,p_runtime,p_snapshot,workers);
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text,bytea,text[]) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text,bytea,text[]) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_admission_projector;
GRANT EXECUTE ON FUNCTION adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text,bytea,text[]) TO adtech_budget_admission_projector;

CREATE FUNCTION adtech_budget.require_auction_admission_epoch(p_tenant text,p_generation bigint,p_runtime text,p_worker text)
 RETURNS void LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE;
BEGIN
 SELECT * INTO e FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant ORDER BY generation DESC LIMIT 1;
 IF NOT FOUND OR e.generation IS DISTINCT FROM p_generation OR e.runtime_version IS DISTINCT FROM p_runtime
 OR NOT COALESCE(p_worker=ANY(e.worker_ids),false) THEN
  RAISE EXCEPTION 'auction source epoch unavailable or stale' USING ERRCODE='40001';
 END IF;
END $$;
ALTER FUNCTION adtech_budget.require_auction_admission_epoch(text,bigint,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.require_auction_admission_epoch(text,bigint,text,text) FROM PUBLIC;

-- True only for a newly inserted claim. A duplicate, even with the same
-- token, never grants another DSP invocation. Lost response remains unknown.
CREATE FUNCTION adtech_budget.claim_first_auction(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text
) RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE c adtech_budget.auction_admission_claim%ROWTYPE; inserted integer;
BEGIN
 IF p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction
 OR p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression
 OR p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0
 OR p_token IS NULL OR p_token COLLATE "C" !~ '^[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid auction admission identity' USING ERRCODE='23514';
 END IF;
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 PERFORM adtech_budget.require_auction_admission_epoch(p_tenant,p_generation,p_runtime,p_worker);
 IF EXISTS(SELECT 1 FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime)) THEN RETURN false; END IF;
 SELECT * INTO c FROM adtech_budget.auction_admission_claim WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF FOUND THEN
  IF c.currency IS DISTINCT FROM p_currency OR c.floor_micro_cpm IS DISTINCT FROM p_floor THEN RAISE EXCEPTION 'auction admission request conflict' USING ERRCODE='23505'; END IF;
  RETURN false;
 END IF;
 INSERT INTO adtech_budget.auction_admission_claim
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,generation,worker_id,token_digest) VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_generation,p_worker,sha256(convert_to(p_token,'UTF8')))
 ON CONFLICT DO NOTHING;
 GET DIAGNOSTICS inserted=ROW_COUNT;
 RETURN inserted=1;
END $$;
ALTER FUNCTION adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text) TO adtech_budget_fenced_trader;

-- No transaction is held during demand fan-out. Revalidate the source
-- epoch and private claim in the decision transaction before any write.
CREATE FUNCTION adtech_budget.record_claimed_auction(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text,p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE c adtech_budget.auction_admission_claim%ROWTYPE;
BEGIN
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 PERFORM adtech_budget.require_auction_admission_epoch(p_tenant,p_generation,p_runtime,p_worker);
 SELECT * INTO c FROM adtech_budget.auction_admission_claim WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR c.currency IS DISTINCT FROM p_currency OR c.floor_micro_cpm IS DISTINCT FROM p_floor
 OR c.generation IS DISTINCT FROM p_generation OR c.worker_id IS DISTINCT FROM p_worker OR p_token IS NULL OR p_token COLLATE "C" !~ '^[0-9a-f]{64}$'
 OR c.token_digest IS DISTINCT FROM sha256(convert_to(p_token,'UTF8')) THEN
  RAISE EXCEPTION 'auction claim mismatch' USING ERRCODE='23514';
 END IF;
 -- A restricted worker may propose an exact installed policy route only.
 IF p_bidder IS NOT NULL AND NOT EXISTS (
  SELECT 1 FROM adtech_budget.delivery_policy p
  JOIN adtech_budget.account a ON a.tenant_id=p.tenant_id AND a.campaign_id=p.campaign_id
  WHERE p.tenant_id=p_tenant AND p.config_version=p_runtime AND p.bidder_id=p_bidder
   AND p.campaign_id=p_campaign AND p.contract_version=p_contract AND a.currency=p_currency
 ) THEN RAISE EXCEPTION 'proposal has no installed route' USING ERRCODE='23514'; END IF;
 INSERT INTO adtech_budget.auction_decision
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_bidder,p_bid,p_campaign,p_contract,p_price)
 ON CONFLICT (tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN QUERY SELECT * FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime);
 IF NOT FOUND THEN RAISE EXCEPTION 'canonical decision unavailable' USING ERRCODE='40001'; END IF;
END $$;
ALTER FUNCTION adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint) TO adtech_budget_fenced_trader;

-- Existing unprojected tenants retain their original legacy record path.
-- After the first source epoch, old direct record calls cannot bypass claims.
CREATE OR REPLACE FUNCTION adtech_budget.record_auction_decision(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_config text,
 p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 IF EXISTS(SELECT 1 FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant) THEN
  RAISE EXCEPTION 'source epoch requires auction claim' USING ERRCODE='40001';
 END IF;
 INSERT INTO adtech_budget.auction_decision
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_config,p_bidder,p_bid,p_campaign,p_contract,p_price)
 ON CONFLICT (tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN QUERY SELECT * FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_config);
 IF NOT FOUND THEN RAISE EXCEPTION 'canonical decision unavailable' USING ERRCODE='40001'; END IF;
END $$;
-- Historical completion is distinct from first decision creation. Never
-- give the fenced identity the unrestricted reserve_candidate capability.
CREATE FUNCTION adtech_budget.reserve_canonical_candidate(
 p_tenant text,p_campaign text,p_auction text,p_impression text,p_currency text,p_amount bigint,p_contract text,p_bidder text,p_bid text
) RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE d adtech_budget.auction_decision%ROWTYPE;
BEGIN
 SELECT * INTO d FROM adtech_budget.auction_decision WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR d.bidder_id IS NULL OR d.bidder_id IS DISTINCT FROM p_bidder OR d.bid_id IS DISTINCT FROM p_bid
 OR d.campaign_id IS DISTINCT FROM p_campaign OR d.contract_version IS DISTINCT FROM p_contract
 OR d.currency IS DISTINCT FROM p_currency OR d.price_micro_cpm IS DISTINCT FROM p_amount
 OR d.config_version COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR NOT EXISTS (SELECT 1 FROM adtech_budget.policy_projection_installation i WHERE i.tenant_id=d.tenant_id AND i.runtime_version=d.config_version)
 OR NOT EXISTS (SELECT 1 FROM adtech_budget.delivery_policy p WHERE p.tenant_id=d.tenant_id AND p.config_version=d.config_version
   AND p.bidder_id=d.bidder_id AND p.campaign_id=d.campaign_id AND p.contract_version=d.contract_version)
 THEN RAISE EXCEPTION 'missing exact canonical registered winner' USING ERRCODE='23514'; END IF;
 RETURN adtech_budget.reserve_candidate(p_tenant,p_campaign,p_auction,p_impression,p_currency,p_amount,p_contract,p_bidder,p_bid);
END $$;
ALTER FUNCTION adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text) FROM PUBLIC;

GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_fenced_trader;
GRANT EXECUTE ON FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text),
 adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text) TO adtech_budget_fenced_trader;
-- Independent operational evidence only. STABLE functions use the caller's
-- statement snapshot; no locks on the admission path, no claim token/digest,
-- no delivery/budget writes, and no state that authorizes a new demand call.
-- Historical decision versions are returned, not rebound to today's runtime.
CREATE FUNCTION adtech_budget.observe_auction_admission(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint
) RETURNS TABLE(state text,source_generation bigint,claim_generation bigint,claimed_at timestamptz,claim_runtime text,decision_runtime text,closed_generation bigint)
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE
 head bigint;
 c adtech_budget.auction_admission_claim%ROWTYPE;
 d adtech_budget.auction_decision%ROWTYPE;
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
 RETURN QUERY SELECT
  CASE WHEN d.auction_id IS NOT NULL AND d.bidder_id IS NULL THEN 'COMMITTED_NO_FILL'
       WHEN d.auction_id IS NOT NULL THEN 'COMMITTED_WINNER'
       WHEN c.auction_id IS NULL THEN 'ABSENT'
       WHEN c.generation=head THEN 'UNRESOLVED_CURRENT'
       ELSE 'UNRESOLVED_STALE' END,
  head,COALESCE(c.generation,0),c.claimed_at,COALESCE(runtime,''),COALESCE(d.config_version,''),0::bigint;
END $$;
ALTER FUNCTION adtech_budget.observe_auction_admission(text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.observe_auction_admission(text,text,text,text,bigint) FROM PUBLIC;

-- Bounded oldest-first backlog sample, not a full sweep or a proof of
-- abandonment. Cutoff is inclusive. The output limit does not bound the
-- number of database rows examined; use a caller deadline. No token data.
CREATE FUNCTION adtech_budget.list_unresolved_auction_admissions(
 p_tenant text,p_before timestamptz,p_limit integer
) RETURNS TABLE(auction_id text,impression_id text,currency text,floor_micro_cpm bigint,
 state text,source_generation bigint,claim_generation bigint,claimed_at timestamptz,claim_runtime text,decision_runtime text,closed_generation bigint)
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint;
BEGIN
 IF p_tenant IS NULL OR octet_length(p_tenant) NOT BETWEEN 1 AND 128 OR btrim(p_tenant)<>p_tenant
 OR p_before IS NULL OR NOT isfinite(p_before) OR p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100 THEN
  RAISE EXCEPTION 'invalid admission backlog query' USING ERRCODE='23514';
 END IF;
 SELECT COALESCE(max(e.generation),0) INTO head FROM adtech_budget.auction_admission_epoch e WHERE e.tenant_id=p_tenant;
 RETURN QUERY SELECT c.auction_id,c.impression_id,c.currency,c.floor_micro_cpm,
  CASE WHEN c.generation=head THEN 'UNRESOLVED_CURRENT' ELSE 'UNRESOLVED_STALE' END,
  head,c.generation,c.claimed_at,e.runtime_version,''::text,0::bigint
 FROM adtech_budget.auction_admission_claim c
 JOIN adtech_budget.auction_admission_epoch e ON e.tenant_id=c.tenant_id AND e.generation=c.generation
 WHERE c.tenant_id=p_tenant AND c.claimed_at<=p_before
 AND NOT EXISTS(SELECT 1 FROM adtech_budget.auction_decision d WHERE d.tenant_id=c.tenant_id AND d.auction_id=c.auction_id AND d.impression_id=c.impression_id)
 ORDER BY c.claimed_at,c.auction_id COLLATE "C",c.impression_id COLLATE "C" LIMIT p_limit;
END $$;
ALTER FUNCTION adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_admission_observer;
GRANT EXECUTE ON FUNCTION adtech_budget.observe_auction_admission(text,text,text,text,bigint),
 adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer) TO adtech_budget_admission_observer;

COMMIT;
