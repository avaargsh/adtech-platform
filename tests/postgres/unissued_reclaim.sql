\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('unissued-new','c','USD',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 VALUES ('unissued-new','cfg','dsp','c','v1','pub','creative',1500,300);
DO $$
DECLARE k text; original timestamptz;
BEGIN
 FOREACH k IN ARRAY ARRAY['fresh','aged','authorized','released'] LOOP
  PERFORM adtech_budget.record_auction_decision('unissued-new',k,'i','USD',1,'cfg','dsp','bid','c','v1',100);
  IF adtech_budget.reserve_candidate('unissued-new','c',k,'i','USD',100,'v1','dsp','bid') IS DISTINCT FROM 'reserved' THEN
   RAISE EXCEPTION 'fixture reserve failed';
  END IF;
 END LOOP;
 SELECT recorded_at INTO STRICT original FROM adtech_budget.candidate_reservation_clock
 WHERE tenant_id='unissued-new' AND auction_id='fresh' AND impression_id='i';
 PERFORM adtech_budget.reserve_candidate('unissued-new','c','fresh','i','USD',100,'v1','dsp','bid');
 IF original IS DISTINCT FROM (SELECT recorded_at FROM adtech_budget.candidate_reservation_clock
   WHERE tenant_id='unissued-new' AND auction_id='fresh' AND impression_id='i') THEN
  RAISE EXCEPTION 'replay renewed reservation clock';
 END IF;
 PERFORM adtech_budget.authorize_policy_delivery('unissued-new','authorized','i');
 PERFORM adtech_budget.release('unissued-new','c','released','i');
END $$;
-- Backdate two fixture clocks with privileged DDL in this disposable database;
-- no waiting 300 seconds, and no production timestamp repair/backfill.
ALTER TABLE adtech_budget.candidate_reservation_clock DISABLE TRIGGER candidate_reservation_clock_immutable;
UPDATE adtech_budget.candidate_reservation_clock SET recorded_at=clock_timestamp()-interval '301 seconds'
 WHERE tenant_id='unissued-new' AND auction_id IN ('aged','authorized');
ALTER TABLE adtech_budget.candidate_reservation_clock ENABLE TRIGGER candidate_reservation_clock_immutable;
BEGIN;
SELECT adtech_budget.record_auction_decision('unissued-new','rollback','i','USD',1,'cfg','dsp','bid','c','v1',100);
SELECT adtech_budget.reserve_candidate('unissued-new','c','rollback','i','USD',100,'v1','dsp','bid');
ROLLBACK;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.candidate_reservation_clock WHERE tenant_id='unissued-new')<>4 OR
 EXISTS(SELECT 1 FROM adtech_budget.candidate_reservation_clock WHERE tenant_id='unissued-old') THEN
  RAISE EXCEPTION 'clock atomicity or historical boundary violation';
 END IF;
END $$;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 BEGIN
  PERFORM adtech_budget.reclaim_unissued_reservation('unissued-new','aged','i');
  RAISE EXCEPTION 'trader can reclaim';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
