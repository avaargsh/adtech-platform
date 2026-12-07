\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('billing','c','USD',1000);
SELECT adtech_budget.reserve('billing','c','a','i','USD',101,'v1');
SELECT adtech_budget.reserve('billing','c','b','i','USD',100,'v1');
DO $$
BEGIN
 IF adtech_budget.accept_billable('billing','c','a','i','event1','pub','v1',1500) <> 'posted' THEN RAISE EXCEPTION 'post failed'; END IF;
 IF adtech_budget.accept_billable('billing','c','a','i','event1','pub','v1',1500) <> 'posted' THEN RAISE EXCEPTION 'replay failed'; END IF;
 IF (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='billing') <> 1 OR
    (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='billing') <> 1 THEN RAISE EXCEPTION 'duplicate posting'; END IF;
 IF (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='billing' AND campaign_id='c') <> 101 OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='billing' AND campaign_id='c') <> 100 THEN RAISE EXCEPTION 'budget mismatch'; END IF;
 IF NOT EXISTS (SELECT 1 FROM adtech_budget.journal WHERE tenant_id='billing' AND amount_nano=101 AND fee_nano=15 AND publisher_nano=86) THEN RAISE EXCEPTION 'split mismatch'; END IF;
 IF (SELECT sum(signed_nano::numeric) FROM adtech_budget.ledger_entries WHERE tenant_id='billing') <> 0 THEN RAISE EXCEPTION 'unbalanced journal'; END IF;
 BEGIN
   PERFORM adtech_budget.accept_billable('billing','c','a','i','event1','pub','v1',1501);
   RAISE EXCEPTION 'conflicting replay accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_billable('billing','c','a','i','event2','pub','v1',1500);
   RAISE EXCEPTION 'duplicate impression accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.release('billing','c','a','i');
   RAISE EXCEPTION 'consumed released';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   UPDATE adtech_budget.journal SET publisher_id='changed' WHERE tenant_id='billing';
   RAISE EXCEPTION 'journal mutated';
 EXCEPTION WHEN check_violation THEN NULL; END;
END $$;
BEGIN;
SELECT adtech_budget.accept_billable('billing','c','b','i','event2','pub','v1',0);
ROLLBACK;
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM adtech_budget.journal WHERE tenant_id='billing' AND event_id='event2') OR
    EXISTS (SELECT 1 FROM adtech_budget.billing_outbox WHERE tenant_id='billing' AND event_id='event2') OR
    (SELECT state FROM adtech_budget.reservation WHERE tenant_id='billing' AND auction_id='b') <> 'reserved' OR
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='billing' AND campaign_id='c') <> 101 THEN RAISE EXCEPTION 'rollback leaked'; END IF;
END $$;
SELECT adtech_budget.release('billing','c','b','i');
DO $$
BEGIN
 BEGIN
   PERFORM adtech_budget.accept_billable('billing','c','b','i','event2','pub','v1',0);
   RAISE EXCEPTION 'late bill resurrected reservation';
 EXCEPTION WHEN check_violation THEN NULL; END;
END $$;
SELECT adtech_budget.reserve('billing','c','race','i','USD',100,'v1');
