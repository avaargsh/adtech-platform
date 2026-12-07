\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('lease-test','c','USD',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
VALUES ('lease-test','cfg','dsp','c','v1','pub','creative',1500,300);
SET ROLE adtech_budget_trader;
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['unissued','issued','released'] LOOP
  PERFORM adtech_budget.record_auction_decision('lease-test',k,'i','USD',1,'cfg','dsp','bid','c','v1',100);
  IF adtech_budget.reserve_candidate('lease-test','c',k,'i','USD',100,'v1','dsp','bid') IS DISTINCT FROM 'reserved' THEN RAISE EXCEPTION 'fixture reserve failed'; END IF;
 END LOOP;
 PERFORM adtech_budget.release('lease-test','c','released','i');
END $$;
RESET ROLE;
SELECT deadline AS original_deadline FROM adtech_budget.reservation_lease WHERE tenant_id='lease-test' AND auction_id='unissued' \gset
SET ROLE adtech_budget_delivery;
SELECT adtech_budget.authorize_policy_delivery('lease-test','issued','i') AS grant_id \gset
RESET ROLE;
SET ROLE adtech_budget_reclaimer;
DO $$
BEGIN
 IF adtech_budget.reclaim_unissued_reservation('lease-test','unissued','i') IS DISTINCT FROM 'active' THEN RAISE EXCEPTION 'premature release'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('lease-test','issued','i') IS DISTINCT FROM 'authorized' THEN RAISE EXCEPTION 'issued grant reclaimed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('lease-test','released','i') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'terminal replay failed'; END IF;
 BEGIN
  PERFORM adtech_budget.reclaim_unissued_reservation('lease-test','missing','i');
  RAISE EXCEPTION 'missing lease accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
  UPDATE adtech_budget.reservation_lease SET deadline=clock_timestamp() WHERE tenant_id='lease-test';
  RAISE EXCEPTION 'reclaimer can mutate deadline';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_trader;
SELECT adtech_budget.reserve_candidate('lease-test','c','unissued','i','USD',100,'v1','dsp','bid');
RESET ROLE;
SELECT set_config('test.original_deadline',:'original_deadline',false);
DO $$
BEGIN
 IF (SELECT deadline FROM adtech_budget.reservation_lease WHERE tenant_id='lease-test' AND auction_id='unissued') IS DISTINCT FROM current_setting('test.original_deadline')::timestamptz THEN RAISE EXCEPTION 'lease extended'; END IF;
END $$;
-- Wait using the database's own deadline, not a guessed sleep duration.
SELECT pg_sleep(greatest(0,extract(epoch FROM (deadline-clock_timestamp())))+0.1) FROM adtech_budget.reservation_lease WHERE tenant_id='lease-test' AND auction_id='unissued';
SET ROLE adtech_budget_delivery;
DO $$
BEGIN
 BEGIN
  PERFORM adtech_budget.authorize_policy_delivery('lease-test','unissued','i');
  RAISE EXCEPTION 'expired lease authorized';
 EXCEPTION WHEN check_violation THEN
  IF SQLERRM <> 'reservation lease expired' THEN RAISE; END IF;
 END;
 IF adtech_budget.authorize_policy_delivery('lease-test','issued','i') IS NULL THEN RAISE EXCEPTION 'issued grant replay failed'; END IF;
END $$;
RESET ROLE;
SET ROLE adtech_budget_reclaimer;
DO $$
BEGIN
 IF adtech_budget.reclaim_unissued_reservation('lease-test','unissued','i') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'expired lease not reclaimed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('lease-test','unissued','i') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'release replay failed'; END IF;
 IF adtech_budget.reclaim_unissued_reservation('lease-test','issued','i') IS DISTINCT FROM 'authorized' THEN RAISE EXCEPTION 'issued grant reclaimed'; END IF;
END $$;
RESET ROLE;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 IF adtech_budget.reserve_candidate('lease-test','c','unissued','i','USD',100,'v1','dsp','bid') IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'released lease reopened'; END IF;
 BEGIN
  PERFORM adtech_budget.reclaim_unissued_reservation('lease-test','issued','i');
  RAISE EXCEPTION 'trader can call reclaimer';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.reservation_lease WHERE tenant_id='lease-test')<>3 OR
    (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id='lease-test')<>1 OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='lease-test')<>100 OR
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='lease-test')<>0 OR
    (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='lease-test')<>0 OR
    (SELECT count(*) FROM adtech_budget.reconciliation_violations)<>0 THEN RAISE EXCEPTION 'lease accounting invariant failed'; END IF;
END $$;
RESET ROLE;
