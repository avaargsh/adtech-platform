-- V0.3 opt-in synthetic first-attempt exclusion. This is a one-shot
-- durable authorization to try, NOT a time lease, decision or budget grant.
-- A stranded claim is deliberately held; no reclaim/reset service API.
BEGIN;
CREATE ROLE adtech_budget_first_attempt_claimer
 NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

CREATE TABLE adtech_budget.auction_first_attempt (
 tenant_id text NOT NULL CHECK (octet_length(tenant_id) BETWEEN 1 AND 128 AND btrim(tenant_id)=tenant_id),
 auction_id text NOT NULL CHECK (octet_length(auction_id) BETWEEN 1 AND 128 AND btrim(auction_id)=auction_id),
 impression_id text NOT NULL CHECK (octet_length(impression_id) BETWEEN 1 AND 128 AND btrim(impression_id)=impression_id),
 currency text NOT NULL CHECK (currency COLLATE "C" ~ '^[A-Z]{3}$'),
 floor_micro_cpm bigint NOT NULL CHECK (floor_micro_cpm>=0),
 -- NULL triple denotes the earlier cooperative-only claim.
 generation bigint,
 runtime_version text,
 token_digest bytea,
 CHECK ((generation IS NULL AND runtime_version IS NULL AND token_digest IS NULL)
     OR (generation IS NOT NULL AND generation>0 AND runtime_version IS NOT NULL
       AND runtime_version COLLATE "C" ~ '^runtime-sha256:[0-9a-f]{64}$'
       AND token_digest IS NOT NULL AND octet_length(token_digest)=32)),
 FOREIGN KEY (tenant_id,generation) REFERENCES adtech_budget.decision_fence_receipt(tenant_id,generation),
 claimed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (tenant_id,auction_id,impression_id)
);
ALTER TABLE adtech_budget.auction_first_attempt OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.auction_first_attempt FROM PUBLIC;
GRANT SELECT ON adtech_budget.auction_first_attempt TO adtech_budget_auditor;
CREATE TRIGGER auction_first_attempt_immutable BEFORE UPDATE OR DELETE ON adtech_budget.auction_first_attempt
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

CREATE FUNCTION adtech_budget.claim_first_attempt(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint
) RETURNS boolean
 LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF p_tenant IS NULL OR octet_length(p_tenant) NOT BETWEEN 1 AND 128 OR btrim(p_tenant)<>p_tenant OR
    p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction OR
    p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression OR
    p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0 THEN
   RAISE EXCEPTION 'invalid first attempt identity' USING ERRCODE='23514';
 END IF;
 -- The already committed canonical decision is always authoritative.
 -- Do not disclose its contents or turn a conflict into new permission.
 IF EXISTS(SELECT 1 FROM adtech_budget.auction_decision
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression) THEN
  RETURN false;
 END IF;
 INSERT INTO adtech_budget.auction_first_attempt(tenant_id,auction_id,impression_id,currency,floor_micro_cpm)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor)
 ON CONFLICT(tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN FOUND;
END $$;
ALTER FUNCTION adtech_budget.claim_first_attempt(text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_first_attempt(text,text,text,text,bigint) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_first_attempt_claimer;
GRANT EXECUTE ON FUNCTION adtech_budget.claim_first_attempt(text,text,text,text,bigint) TO adtech_budget_first_attempt_claimer;
-- Claim-bound source path: a separate capability, never membership in the
-- older trader or cooperative claim role. Store only a digest of a private
-- random token; neither an auditor nor a competing caller can recover it.
CREATE ROLE adtech_budget_claimed_trader
 NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

CREATE FUNCTION adtech_budget.claim_fenced_first_attempt(
 p_generation bigint,p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,p_token bytea
) RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF current_setting('transaction_isolation')<>'read committed' THEN
  RAISE EXCEPTION 'claim requires read committed' USING ERRCODE='25001';
 END IF;
 IF p_token IS NULL OR octet_length(p_token)<>32 OR
    p_tenant IS NULL OR octet_length(p_tenant) NOT BETWEEN 1 AND 128 OR btrim(p_tenant)<>p_tenant OR
    p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction OR
    p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression OR
    p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0 THEN
  RAISE EXCEPTION 'invalid claim-bound request' USING ERRCODE='23514';
 END IF;
 PERFORM adtech_budget.require_decision_fence(p_generation,p_tenant,p_runtime);
 IF EXISTS(SELECT 1 FROM adtech_budget.auction_decision
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression) THEN RETURN false; END IF;
 INSERT INTO adtech_budget.auction_first_attempt(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,generation,runtime_version,token_digest)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_generation,p_runtime,sha256(p_token))
 ON CONFLICT(tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN FOUND;
END $$;
ALTER FUNCTION adtech_budget.claim_fenced_first_attempt(bigint,text,text,text,text,bigint,text,bytea) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_fenced_first_attempt(bigint,text,text,text,text,bigint,text,bytea) FROM PUBLIC;

CREATE FUNCTION adtech_budget.record_claimed_auction_decision(
 p_generation bigint,p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,p_token bytea,
 p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF current_setting('transaction_isolation')<>'read committed' THEN
  RAISE EXCEPTION 'claim-bound record requires read committed' USING ERRCODE='25001';
 END IF;
 -- Both claim and record participate in the same source head lock as
 -- cutover; no transaction/lock is held across external demand.
 PERFORM adtech_budget.require_decision_fence(p_generation,p_tenant,p_runtime);
 IF p_token IS NULL OR octet_length(p_token)<>32 OR NOT EXISTS (
  SELECT 1 FROM adtech_budget.auction_first_attempt c
  WHERE c.tenant_id=p_tenant AND c.auction_id=p_auction AND c.impression_id=p_impression
    AND c.currency=p_currency AND c.floor_micro_cpm=p_floor
    AND c.generation=p_generation AND c.runtime_version=p_runtime AND c.token_digest=sha256(p_token)
 ) THEN RAISE EXCEPTION 'missing exact durable attempt claim' USING ERRCODE='23514'; END IF;
 RETURN QUERY SELECT * FROM adtech_budget.record_fenced_auction_decision(
  p_generation,p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_bidder,p_bid,p_campaign,p_contract,p_price);
END $$;
ALTER FUNCTION adtech_budget.record_claimed_auction_decision(bigint,text,text,text,text,bigint,text,bytea,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_claimed_auction_decision(bigint,text,text,text,text,bigint,text,bytea,text,text,text,text,bigint) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_claimed_trader;
GRANT EXECUTE ON FUNCTION adtech_budget.claim_fenced_first_attempt(bigint,text,text,text,text,bigint,text,bytea),
 adtech_budget.record_claimed_auction_decision(bigint,text,text,text,text,bigint,text,bytea,text,text,text,text,bigint),
 adtech_budget.read_auction_decision(text,text,text,text,bigint,text),
 adtech_budget.read_fenced_auction_decision(bigint,text,text,text,text,bigint,text),
 adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)
 TO adtech_budget_claimed_trader;
COMMIT;
