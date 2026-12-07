\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('reclaim','c','USD',1000);
SET ROLE adtech_budget_trader;
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['active','expired','consumed','released','unissued'] LOOP
   PERFORM adtech_budget.record_auction_decision('reclaim',k,'i','USD',1,'cfg1','dsp','bid','c','v1',100);
   IF adtech_budget.reserve_candidate('reclaim','c',k,'i','USD',100,'v1','dsp','bid') IS DISTINCT FROM 'reserved' THEN
     RAISE EXCEPTION 'fixture reserve failed';
   END IF;
   IF k<>'unissued' THEN
     PERFORM adtech_budget.issue_delivery_authorization('reclaim',k,'i','cfg1',CASE WHEN k='active' THEN 300 ELSE 1 END);
   END IF;
 END LOOP;
 PERFORM adtech_budget.release('reclaim','c','released','i');
END $$;
RESET ROLE;
SET ROLE adtech_budget_biller;
SELECT adtech_budget.accept_billable('reclaim','c','consumed','i','reclaim-event','pub','v1',1000);
RESET ROLE;
SELECT authorization_id AS active_id FROM adtech_budget.delivery_authorization WHERE tenant_id='reclaim' AND auction_id='active' \gset
SELECT authorization_id AS expired_id FROM adtech_budget.delivery_authorization WHERE tenant_id='reclaim' AND auction_id='expired' \gset
SELECT authorization_id AS consumed_id FROM adtech_budget.delivery_authorization WHERE tenant_id='reclaim' AND auction_id='consumed' \gset
SELECT authorization_id AS released_id FROM adtech_budget.delivery_authorization WHERE tenant_id='reclaim' AND auction_id='released' \gset
SELECT pg_sleep(1.1);
SET ROLE adtech_budget_reclaimer;
SELECT set_config('test.active_id', :'active_id', false);
SELECT set_config('test.expired_id', :'expired_id', false);
SELECT set_config('test.consumed_id', :'consumed_id', false);
SELECT set_config('test.released_id', :'released_id', false);
DO $$
BEGIN
 IF adtech_budget.reclaim_expired_authorization('reclaim','active','i',current_setting('test.active_id')::uuid) IS DISTINCT FROM 'active' THEN RAISE EXCEPTION 'active grant released'; END IF;
 IF adtech_budget.reclaim_expired_authorization('reclaim','expired','i',current_setting('test.expired_id')::uuid) IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'expired grant not released'; END IF;
 IF adtech_budget.reclaim_expired_authorization('reclaim','expired','i',current_setting('test.expired_id')::uuid) IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'release replay failed'; END IF;
 IF adtech_budget.reclaim_expired_authorization('reclaim','consumed','i',current_setting('test.consumed_id')::uuid) IS DISTINCT FROM 'consumed' THEN RAISE EXCEPTION 'consumed funds altered'; END IF;
 IF adtech_budget.reclaim_expired_authorization('reclaim','released','i',current_setting('test.released_id')::uuid) IS DISTINCT FROM 'released' THEN RAISE EXCEPTION 'released replay failed'; END IF;
 BEGIN
   PERFORM adtech_budget.reclaim_expired_authorization('reclaim','unissued','i',gen_random_uuid());
   RAISE EXCEPTION 'unissued reservation reclaimed';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.reclaim_expired_authorization('reclaim','active','i',current_setting('test.expired_id')::uuid);
   RAISE EXCEPTION 'wrong grant identity accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.release('reclaim','c','active','i');
   RAISE EXCEPTION 'reclaimer has unrestricted release';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
   UPDATE adtech_budget.account SET reserved_nano=0 WHERE tenant_id='reclaim';
   RAISE EXCEPTION 'reclaimer has table writes';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_biller;
DO $$
BEGIN
 BEGIN
   PERFORM adtech_budget.accept_billable('reclaim','c','expired','i','late-event','pub','v1',1000);
   RAISE EXCEPTION 'released funds consumed';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.reclaim_expired_authorization('reclaim','active','i',current_setting('test.active_id')::uuid);
   RAISE EXCEPTION 'biller can reclaim';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='reclaim')<>200 OR
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='reclaim')<>100 OR
    (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='reclaim')<>1 OR
    (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='reclaim')<>1 OR
    (SELECT count(*) FROM adtech_budget.reconciliation_violations WHERE tenant_id='reclaim')<>0 THEN
   RAISE EXCEPTION 'reclaim financial invariant violation';
 END IF;
END $$;
RESET ROLE;
