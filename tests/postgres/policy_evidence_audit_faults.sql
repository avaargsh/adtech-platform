\set ON_ERROR_STOP on
-- Run only in a disposable CI database with policy-billing fixture posted.
-- Privileged drift is injected transactionally, never committed.
BEGIN;
ALTER TABLE adtech_budget.impression_evidence DISABLE TRIGGER impression_evidence_immutable;
UPDATE adtech_budget.impression_evidence SET publisher_id='fault-publisher'
 WHERE tenant_id='policy-billing' AND event_id='event';
SET LOCAL ROLE adtech_budget_auditor;
\ir ../../ops/sql/policy_evidence_reconciliation.sql
ROLLBACK;
BEGIN;
ALTER TABLE adtech_budget.impression_evidence DISABLE TRIGGER impression_evidence_immutable;
DELETE FROM adtech_budget.impression_evidence WHERE tenant_id='policy-billing' AND event_id='event';
SET LOCAL ROLE adtech_budget_auditor;
\ir ../../ops/sql/policy_evidence_reconciliation.sql
ROLLBACK;
