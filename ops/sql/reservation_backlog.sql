-- Read-only audit after 0011; execute as adtech_budget_auditor.
-- One statement snapshot and one DB-clock cutoff. Currency units never mix.
-- Only reserved money; issued grants use grant expiry, not issuance lease.
-- Missing historical clocks are NOT due dates and must be reviewed manually.
WITH cutoff AS MATERIALIZED (SELECT clock_timestamp() AS at),
exposure AS (
 SELECT r.tenant_id,r.campaign_id,r.currency,r.amount_nano,
 CASE
  WHEN g.authorization_id IS NOT NULL AND g.expires_at<=cutoff.at THEN 'ISSUED_OVERDUE'
  WHEN g.authorization_id IS NOT NULL THEN 'ISSUED_ACTIVE'
  WHEN b.tenant_id IS NULL THEN 'LEGACY_UNBOUND'
  WHEN l.tenant_id IS NULL THEN 'HISTORICAL_UNLEASED'
  WHEN l.deadline<=cutoff.at THEN 'UNISSUED_OVERDUE'
  ELSE 'UNISSUED_ACTIVE'
 END AS bucket,
 CASE WHEN g.authorization_id IS NOT NULL THEN g.expires_at ELSE l.deadline END AS due_at,
 cutoff.at AS as_of
 FROM adtech_budget.reservation r
 LEFT JOIN adtech_budget.candidate_binding b USING(tenant_id,auction_id,impression_id)
 LEFT JOIN adtech_budget.reservation_lease l USING(tenant_id,auction_id,impression_id)
 LEFT JOIN adtech_budget.delivery_authorization g USING(tenant_id,auction_id,impression_id)
 CROSS JOIN cutoff
 WHERE r.state='reserved'
)
SELECT tenant_id,campaign_id,currency,bucket,count(*) AS reservations,
 sum(amount_nano::numeric) AS reserved_nano,
 min(due_at) AS earliest_due_at,
 CASE WHEN bucket IN ('ISSUED_OVERDUE','UNISSUED_OVERDUE')
 THEN floor(extract(epoch FROM (as_of-min(due_at)))) END AS oldest_overdue_seconds,
 as_of
 FROM exposure
 GROUP BY tenant_id,campaign_id,currency,bucket,as_of
 ORDER BY tenant_id,campaign_id,currency,bucket;
