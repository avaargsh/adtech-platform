\set ON_ERROR_STOP on
-- All prior fixtures must reconcile, including successful replay and role tests.
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations) THEN
   RAISE EXCEPTION 'unexpected reconciliation violations';
 END IF;
END $$;
RESET ROLE;

-- Privileged fault injection is isolated to a rollback-only transaction.
BEGIN;
UPDATE adtech_budget.account SET reserved_nano=reserved_nano+1
 WHERE tenant_id='roles' AND campaign_id='c';
DELETE FROM adtech_budget.billing_outbox WHERE tenant_id='roles' AND event_id='e';
UPDATE adtech_budget.reservation SET state='released'
 WHERE tenant_id='roles' AND auction_id='a' AND impression_id='i';
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations
   WHERE tenant_id='roles' AND code='ACCOUNT_RESERVED_MISMATCH') THEN
   RAISE EXCEPTION 'reserved drift not detected';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations
   WHERE tenant_id='roles' AND code='ACCOUNT_CONSUMED_MISMATCH') THEN
   RAISE EXCEPTION 'consumed drift not detected';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations
   WHERE tenant_id='roles' AND code='JOURNAL_RESERVATION_MISMATCH') THEN
   RAISE EXCEPTION 'journal drift not detected';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations
   WHERE tenant_id='roles' AND code='OUTBOX_MISSING') THEN
   RAISE EXCEPTION 'outbox drift not detected';
 END IF;
END $$;
RESET ROLE;
ROLLBACK;

BEGIN;
DELETE FROM adtech_budget.billing_outbox WHERE tenant_id='roles' AND event_id='e';
-- The previous migration forbids UPDATE/DELETE; use a new synthetic consumed
-- reservation without a journal to exercise the missing-journal detector.
INSERT INTO adtech_budget.reservation(tenant_id,campaign_id,auction_id,impression_id,currency,amount_nano,contract_version,state)
VALUES ('roles','c','missing','i','USD',1,'v1','consumed');
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations
 WHERE tenant_id='roles' AND auction_id='missing' AND code='CONSUMED_WITHOUT_JOURNAL') THEN
   RAISE EXCEPTION 'missing journal not detected';
 END IF;
END $$;
ROLLBACK;

SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM adtech_budget.reconciliation_violations) THEN
   RAISE EXCEPTION 'fault injection not rolled back';
 END IF;
END $$;
RESET ROLE;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 BEGIN
  PERFORM 1 FROM adtech_budget.reconciliation_violations;
  RAISE EXCEPTION 'trader can read audit view';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
