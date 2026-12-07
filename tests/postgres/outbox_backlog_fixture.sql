\set ON_ERROR_STOP on
-- Disposable rollback-only fixtures; real billing produces each source event.
BEGIN;
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('outbox-audit-fixture','c','USD',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 VALUES ('outbox-audit-fixture','cfg','dsp','c','v1','pub','creative',1500,300);
DO $$
DECLARE k text; grant_id uuid; occurred timestamptz;
BEGIN
 FOREACH k IN ARRAY ARRAY['ready','delayed','leased','expired','acked'] LOOP
  PERFORM adtech_budget.record_auction_decision('outbox-audit-fixture',k,'i','USD',1,'cfg','dsp','bid','c','v1',101);
  PERFORM adtech_budget.reserve_candidate('outbox-audit-fixture','c',k,'i','USD',101,'v1','dsp','bid');
  grant_id:=adtech_budget.authorize_policy_delivery('outbox-audit-fixture',k,'i');
  SELECT issued_at INTO STRICT occurred FROM adtech_budget.delivery_authorization
   WHERE tenant_id='outbox-audit-fixture' AND auction_id=k AND impression_id='i';
  PERFORM adtech_budget.accept_policy_impression('outbox-audit-fixture',k,'i',grant_id,k,'creative',occurred,repeat('a',64));
 END LOOP;
END $$;
-- Only delivery metadata changes; no invented journal or money.
WITH stamp AS MATERIALIZED (SELECT clock_timestamp() AS at)
UPDATE adtech_budget.billing_outbox o SET
 available_at=CASE WHEN event_id='delayed' THEN stamp.at+interval '60 seconds' ELSE stamp.at-interval '60 seconds' END,
 attempts=CASE event_id WHEN 'ready' THEN 0 WHEN 'delayed' THEN 1 WHEN 'leased' THEN 2 WHEN 'expired' THEN 3 ELSE 4 END,
 claim_token=CASE WHEN event_id IN ('leased','expired','acked') THEN gen_random_uuid() ELSE NULL END,
 lease_until=CASE event_id WHEN 'leased' THEN stamp.at+interval '60 seconds' WHEN 'expired' THEN stamp.at-interval '30 seconds' END,
 acked_at=CASE WHEN event_id='acked' THEN stamp.at-interval '10 seconds' END
 FROM stamp WHERE tenant_id='outbox-audit-fixture';
SET LOCAL ROLE adtech_budget_auditor;
\ir ../../ops/sql/outbox_backlog.sql
RESET ROLE;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='outbox-audit-fixture')<>5
 OR (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='outbox-audit-fixture')<>5
 OR (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='outbox-audit-fixture')<>0
 OR (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='outbox-audit-fixture')<>505
 OR (SELECT count(*) FROM adtech_budget.reconciliation_violations)<>0 THEN
  RAISE EXCEPTION 'audit changed financial invariants';
 END IF;
END $$;
ROLLBACK;
