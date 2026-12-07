-- V0.3 source-side decision admission fence. Independent of control DB;
-- the restricted cutover controller asserts an exact effective receipt.
-- No live deployment/old legacy credential revocation in this candidate.
BEGIN;
CREATE ROLE adtech_budget_source_cutover NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_fenced_trader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
ALTER TABLE adtech_budget.policy_projection_installation
 ADD CONSTRAINT policy_projection_fence_identity UNIQUE(tenant_id,runtime_version,snapshot_version);
CREATE TABLE adtech_budget.decision_fence_receipt (
 tenant_id text NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 expected_generation bigint NOT NULL CHECK(expected_generation>=0 AND expected_generation<generation),
 operation_id text NOT NULL CHECK(operation_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 snapshot_version text NOT NULL,
 runtime_version text NOT NULL,
 advanced_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation),
 UNIQUE(tenant_id,operation_id),
 FOREIGN KEY(tenant_id,runtime_version,snapshot_version)
  REFERENCES adtech_budget.policy_projection_installation(tenant_id,runtime_version,snapshot_version)
);
CREATE TABLE adtech_budget.decision_fence_head (
 tenant_id text PRIMARY KEY,
 generation bigint,
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_budget.decision_fence_receipt(tenant_id,generation)
);
ALTER TABLE adtech_budget.decision_fence_receipt OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.decision_fence_head OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.decision_fence_receipt,adtech_budget.decision_fence_head FROM PUBLIC;
GRANT SELECT ON adtech_budget.decision_fence_receipt,adtech_budget.decision_fence_head TO adtech_budget_auditor;
CREATE TRIGGER decision_fence_receipt_immutable BEFORE UPDATE OR DELETE ON adtech_budget.decision_fence_receipt
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

CREATE FUNCTION adtech_budget.advance_decision_fence(p_tenant text,p_generation bigint,p_expected bigint,p_operation text,p_snapshot text,p_runtime text,p_raw bytea)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint; prior adtech_budget.decision_fence_receipt%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0 OR p_expected IS NULL OR p_expected<0 OR p_expected>=p_generation
 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid source fence identity' USING ERRCODE='23514';
 END IF;
 -- First writers serialize through the same unique tenant head. A NULL
 -- head exists only inside the successful initial cutover transaction.
 INSERT INTO adtech_budget.decision_fence_head(tenant_id,generation)
 VALUES(p_tenant,NULL) ON CONFLICT(tenant_id) DO NOTHING;
 SELECT coalesce(generation,0) INTO head FROM adtech_budget.decision_fence_head
 WHERE tenant_id=p_tenant FOR UPDATE;
 SELECT * INTO prior FROM adtech_budget.decision_fence_receipt WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF FOUND THEN
  IF prior.generation IS DISTINCT FROM p_generation OR prior.expected_generation IS DISTINCT FROM p_expected
   OR prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
   RAISE EXCEPTION 'source cutover operation conflict' USING ERRCODE='23505';
  END IF;
  IF head IS DISTINCT FROM p_generation THEN
   RAISE EXCEPTION 'stale source cutover retry' USING ERRCODE='40001';
  END IF;
  PERFORM adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,p_raw);
  RETURN p_generation;
 END IF;
 IF head IS DISTINCT FROM p_expected THEN RAISE EXCEPTION 'source fence CAS conflict' USING ERRCODE='40001'; END IF;
 PERFORM adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,p_raw);
 INSERT INTO adtech_budget.decision_fence_receipt(tenant_id,generation,expected_generation,operation_id,snapshot_version,runtime_version)
 VALUES(p_tenant,p_generation,p_expected,p_operation,p_snapshot,p_runtime);
 UPDATE adtech_budget.decision_fence_head SET generation=p_generation WHERE tenant_id=p_tenant;
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_budget.advance_decision_fence(text,bigint,bigint,text,text,text,bytea) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.advance_decision_fence(text,bigint,bigint,text,text,text,bytea) FROM PUBLIC;

-- FOR SHARE conflicts with cutover's FOR UPDATE but permits concurrent
-- first decisions for distinct requests. Hold to the decision commit.
CREATE FUNCTION adtech_budget.require_decision_fence(p_generation bigint,p_tenant text,p_runtime text)
 RETURNS void LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint; runtime text;
BEGIN
 IF p_generation IS NULL OR p_generation<=0 OR p_tenant IS NULL
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid source admission identity' USING ERRCODE='23514';
 END IF;
 -- Lock head FIRST, then read its receipt in a fresh statement. At READ
 -- COMMITTED a waiter must observe the newly committed head and receipt.
 SELECT generation INTO head FROM adtech_budget.decision_fence_head WHERE tenant_id=p_tenant FOR SHARE;
 IF head IS DISTINCT FROM p_generation THEN RAISE EXCEPTION 'stale or uninstalled source fence' USING ERRCODE='40001'; END IF;
 SELECT runtime_version INTO runtime FROM adtech_budget.decision_fence_receipt WHERE tenant_id=p_tenant AND generation=head;
 IF runtime IS DISTINCT FROM p_runtime THEN RAISE EXCEPTION 'source runtime fence mismatch' USING ERRCODE='40001'; END IF;
END $$;
ALTER FUNCTION adtech_budget.require_decision_fence(bigint,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.require_decision_fence(bigint,text,text) FROM PUBLIC;

-- Existing canonical decisions can continue after cutover. Absence is
-- advisory only and cannot authorize the later first-decision commit.
CREATE FUNCTION adtech_budget.read_fenced_auction_decision(
 p_generation bigint,p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF p_generation IS NULL OR p_generation<=0 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid fenced decision request' USING ERRCODE='23514';
 END IF;
 RETURN QUERY SELECT * FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime);
 IF FOUND THEN RETURN; END IF;
 PERFORM adtech_budget.require_decision_fence(p_generation,p_tenant,p_runtime);
END $$;
ALTER FUNCTION adtech_budget.read_fenced_auction_decision(bigint,text,text,text,text,bigint,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.read_fenced_auction_decision(bigint,text,text,text,text,bigint,text) FROM PUBLIC;

CREATE FUNCTION adtech_budget.record_fenced_auction_decision(
 p_generation bigint,p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 PERFORM adtech_budget.require_decision_fence(p_generation,p_tenant,p_runtime);
 -- Fenced role may propose only an exact installed policy route, or no-fill.
 IF p_bidder IS NOT NULL AND NOT EXISTS (
  SELECT 1 FROM adtech_budget.delivery_policy p
  JOIN adtech_budget.account a ON a.tenant_id=p.tenant_id AND a.campaign_id=p.campaign_id
  WHERE p.tenant_id=p_tenant AND p.config_version=p_runtime AND p.bidder_id=p_bidder
   AND p.campaign_id=p_campaign AND p.contract_version=p_contract AND a.currency=p_currency
 ) THEN RAISE EXCEPTION 'proposal has no installed route' USING ERRCODE='23514'; END IF;
 RETURN QUERY SELECT * FROM adtech_budget.record_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_bidder,p_bid,p_campaign,p_contract,p_price);
END $$;
ALTER FUNCTION adtech_budget.record_fenced_auction_decision(bigint,text,text,text,text,bigint,text,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_fenced_auction_decision(bigint,text,text,text,text,bigint,text,text,text,text,text,bigint) FROM PUBLIC;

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

GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_source_cutover,adtech_budget_fenced_trader;
GRANT EXECUTE ON FUNCTION adtech_budget.advance_decision_fence(text,bigint,bigint,text,text,text,bytea) TO adtech_budget_source_cutover;
GRANT EXECUTE ON FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text),
 adtech_budget.read_fenced_auction_decision(bigint,text,text,text,text,bigint,text),
 adtech_budget.record_fenced_auction_decision(bigint,text,text,text,text,bigint,text,text,text,text,text,bigint),
 adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text) TO adtech_budget_fenced_trader;
COMMIT;
