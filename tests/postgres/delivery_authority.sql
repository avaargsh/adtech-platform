\set ON_ERROR_STOP on
-- Admin-provisioned immutable trusted policy, not request-controlled fields.
INSERT INTO adtech_budget.delivery_policy
 (tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 VALUES ('delivery-test','cfg1','dsp','c','v1','pub','creative',1000,60),
        ('delivery-test','cfg-short','dsp','c','v1','pub','creative',1000,1);
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('delivery-test','c','USD',1000);
SET ROLE adtech_budget_trader;
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','a','i','USD',1,'cfg1','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('delivery-test','c','a','i','USD',100,'v1','dsp','bid');
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','wrong','i','USD',1,'cfg1','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('delivery-test','c','wrong','i','USD',99,'v1','dsp','bid');
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','wrong-bid','i','USD',1,'cfg1','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('delivery-test','c','wrong-bid','i','USD',100,'v1','dsp','other');
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','unbound','i','USD',1,'cfg1','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve('delivery-test','c','unbound','i','USD',100,'v1');
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','no-fill','i','USD',1,'cfg1',NULL,NULL,NULL,NULL,NULL);
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','no-policy','i','USD',1,'cfg-missing','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('delivery-test','c','no-policy','i','USD',100,'v1','dsp','bid');
SELECT * FROM adtech_budget.record_auction_decision('delivery-test','short','i','USD',1,'cfg-short','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('delivery-test','c','short','i','USD',100,'v1','dsp','bid');
DO $$
BEGIN
 BEGIN
  PERFORM adtech_budget.authorize_delivery('delivery-test','a','i');
  RAISE EXCEPTION 'trader can authorize delivery';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
