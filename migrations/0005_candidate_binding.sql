-- Bind a trusted normalized auction candidate to its reservation, atomically.
-- A reserved result is NOT a delivery token or proof of billable evidence.
BEGIN;
CREATE TABLE adtech_budget.candidate_binding (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 bidder_id text NOT NULL CHECK (bidder_id<>'' AND length(bidder_id)<=128),
 bid_id text NOT NULL CHECK (bid_id<>'' AND length(bid_id)<=128),
 PRIMARY KEY (tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.reservation(tenant_id,auction_id,impression_id)
);
ALTER TABLE adtech_budget.candidate_binding OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.candidate_binding FROM PUBLIC;
GRANT SELECT ON adtech_budget.candidate_binding TO adtech_budget_auditor;
CREATE TRIGGER candidate_binding_immutable
 BEFORE UPDATE OR DELETE ON adtech_budget.candidate_binding
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- The caller must resolve tenant, campaign, contract and trusted bidder mapping
-- before calling. A micro-currency CPM equals nano-currency per impression.
-- Legacy reserve calls remain supported, but cannot be retroactively bound.
CREATE FUNCTION adtech_budget.reserve_candidate(
 p_tenant text,p_campaign text,p_auction text,p_impression text,
 p_currency text,p_amount bigint,p_contract text,p_bidder text,p_bid text
) RETURNS text LANGUAGE plpgsql SECURITY DEFINER
 SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 existing adtech_budget.reservation%ROWTYPE;
 binding adtech_budget.candidate_binding%ROWTYPE;
 outcome text;
BEGIN
 IF p_bidder IS NULL OR p_bidder='' OR length(p_bidder)>128 OR
    p_bid IS NULL OR p_bid='' OR length(p_bid)>128 THEN
   RAISE EXCEPTION 'invalid candidate identity' USING ERRCODE='23514';
 END IF;
 -- Match the existing reservation lock order. A different campaign's racing
 -- insertion of the same identity is rejected by the reservation unique key.
 PERFORM 1 FROM adtech_budget.account
  WHERE tenant_id=p_tenant AND campaign_id=p_campaign FOR UPDATE;
 IF NOT FOUND THEN
   RAISE EXCEPTION 'unknown budget account' USING ERRCODE='23514';
 END IF;
 SELECT * INTO existing FROM adtech_budget.reservation
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF FOUND THEN
   SELECT * INTO binding FROM adtech_budget.candidate_binding
    WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
   IF NOT FOUND OR binding.bidder_id IS DISTINCT FROM p_bidder
     OR binding.bid_id IS DISTINCT FROM p_bid
     OR existing.campaign_id IS DISTINCT FROM p_campaign
     OR existing.currency IS DISTINCT FROM p_currency
     OR existing.amount_nano IS DISTINCT FROM p_amount
     OR existing.contract_version IS DISTINCT FROM p_contract THEN
     RAISE EXCEPTION 'candidate identity conflict' USING ERRCODE='23505';
   END IF;
   RETURN existing.state;
 END IF;
 outcome:=adtech_budget.reserve(p_tenant,p_campaign,p_auction,p_impression,p_currency,p_amount,p_contract);
 IF outcome='insufficient' THEN RETURN outcome; END IF;
 IF outcome<>'reserved' THEN
   RAISE EXCEPTION 'unexpected reservation state' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_budget.candidate_binding(tenant_id,auction_id,impression_id,bidder_id,bid_id)
 VALUES(p_tenant,p_auction,p_impression,p_bidder,p_bid);
 RETURN outcome;
END $$;
ALTER FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) TO adtech_budget_trader;
COMMIT;
