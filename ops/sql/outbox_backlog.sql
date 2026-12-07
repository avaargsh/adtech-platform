-- Source-side read-only delivery backlog audit, run as adtech_budget_auditor.
-- One MVCC statement and one DB-clock cutoff. No payloads or claim tokens.
-- available_at is eligibility, not original event creation or publish time.
WITH cutoff AS MATERIALIZED (SELECT clock_timestamp() AS at),
classified AS (
 SELECT o.tenant_id,o.attempts,o.acked_at,cutoff.at AS as_of,
 CASE
  WHEN o.acked_at IS NOT NULL THEN 'ACKED'
  WHEN o.lease_until>cutoff.at THEN 'LEASED'
  WHEN o.available_at>cutoff.at THEN 'DELAYED'
  WHEN o.lease_until IS NOT NULL THEN 'LEASE_EXPIRED'
  ELSE 'READY'
 END AS bucket,
 CASE WHEN o.acked_at IS NULL THEN greatest(o.available_at,o.lease_until) END AS eligible_at
 FROM adtech_budget.billing_outbox o CROSS JOIN cutoff
)
SELECT tenant_id,bucket,count(*) AS events,
 sum(attempts::numeric) AS attempts_total,max(attempts) AS max_attempts,
 CASE WHEN bucket IN ('READY','LEASE_EXPIRED')
 THEN floor(extract(epoch FROM (as_of-min(eligible_at)))) END AS oldest_eligible_seconds,
 min(eligible_at) AS earliest_eligible_at,
 max(acked_at) AS latest_ack_at,
 as_of
 FROM classified
 GROUP BY tenant_id,bucket,as_of
 ORDER BY tenant_id,bucket;
