-- V0.3 only. Source-local generation fence and one-shot first-auction claim.
-- Control and source are distinct databases: a trusted projector supplies the
-- independently read effective tuple. This is not an atomic cross-DB cutover.
BEGIN;
CREATE ROLE adtech_budget_admission_projector NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

CREATE TABLE adtech_budget.auction_admission_epoch (
 tenant_id text NOT NULL,
 generation bigint NOT NULL CHECK (generation>0),
 previous_generation bigint NOT NULL CHECK (previous_generation>=0 AND previous_generation<generation),
 runtime_version text NOT NULL,
 snapshot_version text NOT NULL,
 worker_ids text[] NOT NULL CHECK (cardinality(worker_ids) BETWEEN 1 AND 32),
 PRIMARY KEY(tenant_id,generation),
 FOREIGN KEY(tenant_id,runtime_version) REFERENCES adtech_budget.policy_projection_installation(tenant_id,runtime_version)
);
CREATE TABLE adtech_budget.auction_admission_claim (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 currency text NOT NULL CHECK (currency COLLATE "C" ~ '^[A-Z]{3}$'),
 floor_micro_cpm bigint NOT NULL CHECK (floor_micro_cpm>=0),
 generation bigint NOT NULL,
 worker_id text NOT NULL,
 token text NOT NULL CHECK (token COLLATE "C" ~ '^[0-9a-f]{64}$'),
 PRIMARY KEY(tenant_id,auction_id,impression_id),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_budget.auction_admission_epoch(tenant_id,generation)
);
ALTER TABLE adtech_budget.auction_admission_epoch OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.auction_admission_claim OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.auction_admission_epoch,adtech_budget.auction_admission_claim FROM PUBLIC;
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
 p_tenant text,p_generation bigint,p_expected bigint,p_runtime text,p_snapshot text,p_workers text[]
) RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE; installed adtech_budget.policy_projection_installation%ROWTYPE;
 workers text[];
BEGIN
 IF p_generation IS NULL OR p_expected IS NULL OR p_expected<0 OR p_generation<=p_expected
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
  IF e.previous_generation=p_expected AND e.runtime_version=p_runtime AND e.snapshot_version=p_snapshot AND e.worker_ids=workers THEN RETURN e.generation; END IF;
  RAISE EXCEPTION 'source admission epoch conflict' USING ERRCODE='23505';
 END IF;
 IF COALESCE(e.generation,0)<>p_expected THEN RAISE EXCEPTION 'source admission epoch CAS failed' USING ERRCODE='40001'; END IF;
 SELECT * INTO installed FROM adtech_budget.policy_projection_installation WHERE tenant_id=p_tenant AND runtime_version=p_runtime;
 IF NOT FOUND OR installed.snapshot_version IS DISTINCT FROM p_snapshot THEN RAISE EXCEPTION 'source projection absent or mismatched' USING ERRCODE='23514'; END IF;
 PERFORM adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,installed.canonical_bytes);
 INSERT INTO adtech_budget.auction_admission_epoch VALUES(p_tenant,p_generation,p_expected,p_runtime,p_snapshot,workers);
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text[]) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text[]) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_admission_projector;
GRANT EXECUTE ON FUNCTION adtech_budget.project_auction_admission_epoch(text,bigint,bigint,text,text,text[]) TO adtech_budget_admission_projector;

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
 INSERT INTO adtech_budget.auction_admission_claim VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_generation,p_worker,p_token)
 ON CONFLICT DO NOTHING;
 GET DIAGNOSTICS inserted=ROW_COUNT;
 RETURN inserted=1;
END $$;
ALTER FUNCTION adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text) TO adtech_budget_trader;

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
 OR c.generation IS DISTINCT FROM p_generation OR c.worker_id IS DISTINCT FROM p_worker OR c.token IS DISTINCT FROM p_token THEN
  RAISE EXCEPTION 'auction claim mismatch' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_budget.auction_decision
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_bidder,p_bid,p_campaign,p_contract,p_price)
 ON CONFLICT (tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN QUERY SELECT * FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime);
 IF NOT FOUND THEN RAISE EXCEPTION 'canonical decision unavailable' USING ERRCODE='40001'; END IF;
END $$;
ALTER FUNCTION adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint) TO adtech_budget_trader;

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
COMMIT;
