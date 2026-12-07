-- Read-only reconciliation, evaluated against one MVCC statement snapshot.
-- Internal consistency only; does not reconcile external invoices or event evidence.
BEGIN;
CREATE VIEW adtech_budget.reconciliation_violations AS
WITH totals AS (
 SELECT tenant_id,campaign_id,
   coalesce(sum(amount_nano::numeric) FILTER (WHERE state='reserved'),0) AS reserved_total,
   coalesce(sum(amount_nano::numeric) FILTER (WHERE state='consumed'),0) AS consumed_total
 FROM adtech_budget.reservation
 GROUP BY tenant_id,campaign_id
), posted AS (
 SELECT tenant_id,campaign_id,sum(amount_nano::numeric) AS posted_total
 FROM adtech_budget.journal GROUP BY tenant_id,campaign_id
)
SELECT 'ACCOUNT_RESERVED_MISMATCH'::text AS code,a.tenant_id,a.campaign_id,
 NULL::text AS auction_id,NULL::text AS impression_id,NULL::text AS event_id
 FROM adtech_budget.account a LEFT JOIN totals t USING(tenant_id,campaign_id)
 WHERE a.reserved_nano::numeric<>coalesce(t.reserved_total,0)
UNION ALL
SELECT 'ACCOUNT_CONSUMED_MISMATCH',a.tenant_id,a.campaign_id,NULL,NULL,NULL
 FROM adtech_budget.account a LEFT JOIN totals t USING(tenant_id,campaign_id)
 WHERE a.consumed_nano::numeric<>coalesce(t.consumed_total,0)
UNION ALL
SELECT 'ACCOUNT_POSTED_MISMATCH',a.tenant_id,a.campaign_id,NULL,NULL,NULL
 FROM adtech_budget.account a LEFT JOIN posted p USING(tenant_id,campaign_id)
 WHERE a.consumed_nano::numeric<>coalesce(p.posted_total,0)
UNION ALL
SELECT 'CONSUMED_WITHOUT_JOURNAL',r.tenant_id,r.campaign_id,r.auction_id,r.impression_id,NULL
 FROM adtech_budget.reservation r LEFT JOIN adtech_budget.journal j
 USING(tenant_id,auction_id,impression_id)
 WHERE r.state='consumed' AND j.event_id IS NULL
UNION ALL
SELECT 'JOURNAL_RESERVATION_MISMATCH',j.tenant_id,j.campaign_id,j.auction_id,j.impression_id,j.event_id
 FROM adtech_budget.journal j LEFT JOIN adtech_budget.reservation r
 USING(tenant_id,auction_id,impression_id)
 WHERE r.state IS DISTINCT FROM 'consumed'
 OR r.campaign_id IS DISTINCT FROM j.campaign_id
 OR r.currency IS DISTINCT FROM j.currency
 OR r.amount_nano IS DISTINCT FROM j.amount_nano
 OR r.contract_version IS DISTINCT FROM j.contract_version
UNION ALL
SELECT 'OUTBOX_MISSING',j.tenant_id,j.campaign_id,j.auction_id,j.impression_id,j.event_id
 FROM adtech_budget.journal j LEFT JOIN adtech_budget.billing_outbox o USING(tenant_id,event_id)
 WHERE o.event_id IS NULL
UNION ALL
SELECT 'LEDGER_UNBALANCED',e.tenant_id,NULL,NULL,NULL,e.event_id
 FROM adtech_budget.ledger_entries e
 GROUP BY e.tenant_id,e.event_id,e.currency
 HAVING sum(e.signed_nano::numeric)<>0 OR count(*)<>3;

ALTER VIEW adtech_budget.reconciliation_violations OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.reconciliation_violations FROM PUBLIC;
GRANT SELECT ON adtech_budget.reconciliation_violations TO adtech_budget_auditor;
COMMIT;
