\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('policy-test','c','USD',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
VALUES ('policy-test','cfg','dsp','c','v1','pub','creative',1500,60);
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['good','legacy','missing-policy'] LOOP
   PERFORM adtech_budget.record_auction_decision('policy-test',k,'i','USD',1,
     CASE WHEN k='missing-policy' THEN 'unknown' ELSE 'cfg' END,'dsp','bid','c','v1',100);
   IF adtech_budget.reserve_candidate('policy-test','c',k,'i','USD',100,'v1','dsp','bid') <> 'reserved' THEN
     RAISE EXCEPTION 'fixture reserve failed';
   END IF;
 END LOOP;
 -- Simulate an existing historical grant from before privilege cutover.
 PERFORM adtech_budget.issue_delivery_authorization('policy-test','legacy','i','cfg',60);
END $$;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 BEGIN
  PERFORM adtech_budget.issue_delivery_authorization('policy-test','good','i','cfg',60);
  RAISE EXCEPTION 'legacy grant bypass still allowed';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.authorize_policy_delivery('policy-test','good','i');
  RAISE EXCEPTION 'trader can authorize delivery';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
