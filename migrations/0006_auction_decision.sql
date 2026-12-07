-- First committed decision is canonical for one trusted tenant and request.
-- Persist before any budget mutation. No delivery authorization or billing.
BEGIN;
CREATE TABLE adtech_budget.auction_decision (
 tenant_id text NOT NULL CHECK (length(tenant_id) BETWEEN 1 AND 128),
 auction_id text NOT NULL CHECK (length(auction_id) BETWEEN 1 AND 128),
 impression_id text NOT NULL CHECK (length(impression_id) BETWEEN 1 AND 128),
 currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
 floor_micro_cpm bigint NOT NULL CHECK (floor_micro_cpm>=0),
 config_version text NOT NULL CHECK (length(config_version) BETWEEN 1 AND 128),
 bidder_id text,
 bid_id text,
 campaign_id text,
 contract_version text,
 price_micro_cpm bigint,
 PRIMARY KEY (tenant_id,auction_id,impression_id),
 CHECK (
   (bidder_id IS NULL AND bid_id IS NULL AND campaign_id IS NULL AND contract_version IS NULL AND price_micro_cpm IS NULL)
   OR
   (bidder_id IS NOT NULL AND bid_id IS NOT NULL AND campaign_id IS NOT NULL AND contract_version IS NOT NULL AND price_micro_cpm IS NOT NULL
    AND length(bidder_id) BETWEEN 1 AND 128 AND length(bid_id) BETWEEN 1 AND 128
    AND length(campaign_id) BETWEEN 1 AND 128 AND length(contract_version) BETWEEN 1 AND 128
    AND price_micro_cpm>0 AND price_micro_cpm>=floor_micro_cpm)
 )
);
ALTER TABLE adtech_budget.auction_decision OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.auction_decision FROM PUBLIC;
GRANT SELECT ON adtech_budget.auction_decision TO adtech_budget_auditor;
CREATE TRIGGER auction_decision_immutable BEFORE UPDATE OR DELETE ON adtech_budget.auction_decision
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

CREATE FUNCTION adtech_budget.read_auction_decision(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_config text
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE d adtech_budget.auction_decision%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR length(p_tenant) NOT BETWEEN 1 AND 128 OR
    p_auction IS NULL OR length(p_auction) NOT BETWEEN 1 AND 128 OR
    p_impression IS NULL OR length(p_impression) NOT BETWEEN 1 AND 128 OR
    p_currency IS NULL OR p_currency !~ '^[A-Z]{3}$' OR
    p_floor IS NULL OR p_floor<0 OR p_config IS NULL OR length(p_config) NOT BETWEEN 1 AND 128 THEN
   RAISE EXCEPTION 'invalid decision request' USING ERRCODE='23514';
 END IF;
 SELECT * INTO d FROM adtech_budget.auction_decision
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RETURN; END IF;
 IF d.currency IS DISTINCT FROM p_currency OR d.floor_micro_cpm IS DISTINCT FROM p_floor OR d.config_version IS DISTINCT FROM p_config THEN
   RAISE EXCEPTION 'auction request identity conflict' USING ERRCODE='23505';
 END IF;
 RETURN NEXT d;
END $$;
ALTER FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text) TO adtech_budget_trader;

-- At READ COMMITTED concurrent insertions serialize at the unique key.
-- Read the committed canonical row, never the losing caller's candidate.
-- Higher isolation may raise serialization errors; caller must fail closed.
CREATE FUNCTION adtech_budget.record_auction_decision(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_config text,
 p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
BEGIN
 INSERT INTO adtech_budget.auction_decision
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_config,p_bidder,p_bid,p_campaign,p_contract,p_price)
 ON CONFLICT (tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN QUERY SELECT * FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_config);
 IF NOT FOUND THEN RAISE EXCEPTION 'canonical decision unavailable' USING ERRCODE='40001'; END IF;
END $$;
ALTER FUNCTION adtech_budget.record_auction_decision(text,text,text,text,bigint,text,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_auction_decision(text,text,text,text,bigint,text,text,text,text,text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.record_auction_decision(text,text,text,text,bigint,text,text,text,text,text,bigint) TO adtech_budget_trader;
COMMIT;
