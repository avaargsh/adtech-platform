\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('policy-billing','c','USD',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
VALUES ('policy-billing','cfg','dsp','c','v1','policy-publisher','creative',1500,300);
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['good','unbound','released'] LOOP
  PERFORM adtech_budget.record_auction_decision('policy-billing',k,'i','USD',1,'cfg','dsp','bid','c','v1',101);
  IF adtech_budget.reserve_candidate('policy-billing','c',k,'i','USD',101,'v1','dsp','bid') IS DISTINCT FROM 'reserved' THEN
   RAISE EXCEPTION 'fixture reserve failed';
  END IF;
 END LOOP;
 -- Historical raw grant is deliberately unbound; privileged fixture only.
 PERFORM adtech_budget.issue_delivery_authorization('policy-billing','unbound','i','cfg',300);
END $$;
SET ROLE adtech_budget_delivery;
SELECT adtech_budget.authorize_policy_delivery('policy-billing','good','i');
SELECT adtech_budget.authorize_policy_delivery('policy-billing','released','i');
RESET ROLE;
SELECT adtech_budget.release('policy-billing','c','released','i');
