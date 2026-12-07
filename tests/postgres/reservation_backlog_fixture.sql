\set ON_ERROR_STOP on
-- Disposable fixtures, including legacy/untracked and live/expired leases.
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('backlog-audit','c','USD',1000),('backlog-audit','eur','EUR',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 VALUES ('backlog-audit','cfg','dsp','c','v1','pub','creative',1500,300);
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['fresh','expired','issued','issued-expired','terminal','untracked'] LOOP
  PERFORM adtech_budget.record_auction_decision('backlog-audit',k,'i','USD',1,'cfg','dsp','bid','c','v1',100);
  PERFORM adtech_budget.reserve_candidate('backlog-audit','c',k,'i','USD',100,'v1','dsp','bid');
 END LOOP;
 PERFORM adtech_budget.authorize_policy_delivery('backlog-audit','issued','i');
 PERFORM adtech_budget.authorize_policy_delivery('backlog-audit','issued-expired','i');
 PERFORM adtech_budget.release('backlog-audit','c','terminal','i');
 PERFORM adtech_budget.reserve('backlog-audit','eur','legacy','i','EUR',200,'v1');
END $$;
-- Privileged fixture mutation only: simulate a pre-lease candidate and overdue
-- rows without sleeping. Keep each timestamp duration invariant.
ALTER TABLE adtech_budget.reservation_lease DISABLE TRIGGER reservation_lease_immutable;
DELETE FROM adtech_budget.reservation_lease WHERE tenant_id='backlog-audit' AND auction_id='untracked';
WITH stamp AS (SELECT clock_timestamp() AS t)
UPDATE adtech_budget.reservation_lease SET created_at=stamp.t-interval '60 seconds',deadline=stamp.t-interval '30 seconds'
 FROM stamp WHERE tenant_id='backlog-audit' AND auction_id='expired';
ALTER TABLE adtech_budget.reservation_lease ENABLE TRIGGER reservation_lease_immutable;
ALTER TABLE adtech_budget.delivery_authorization DISABLE TRIGGER delivery_authorization_immutable;
WITH stamp AS (SELECT clock_timestamp() AS t)
UPDATE adtech_budget.delivery_authorization SET issued_at=stamp.t-interval '330 seconds',expires_at=stamp.t-interval '30 seconds'
 FROM stamp WHERE tenant_id='backlog-audit' AND auction_id='issued-expired';
ALTER TABLE adtech_budget.delivery_authorization ENABLE TRIGGER delivery_authorization_immutable;
