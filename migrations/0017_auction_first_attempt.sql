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
COMMIT;
