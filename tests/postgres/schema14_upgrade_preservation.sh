#!/usr/bin/env bash
# Run on disposable CI database at source schema 13, with existing fixtures.
# No runtime processes may write concurrently during this upgrade test.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }

# A deterministic mixed issued/unissued backlog, already overdue under 0013.
# Test-only privileged clock changes preserve the original TTL invariants.
sql <<'SQL'
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('schema14-upgrade','c','USD',1000);
INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 VALUES ('schema14-upgrade','cfg','dsp','c','v1','pub','creative',1500,300);
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['issued','unissued'] LOOP
  PERFORM adtech_budget.record_auction_decision('schema14-upgrade',k,'i','USD',1,'cfg','dsp','bid','c','v1',100);
  IF adtech_budget.reserve_candidate('schema14-upgrade','c',k,'i','USD',100,'v1','dsp','bid') IS DISTINCT FROM 'reserved' THEN
   RAISE EXCEPTION 'upgrade fixture reservation failed';
  END IF;
 END LOOP;
 PERFORM adtech_budget.authorize_policy_delivery('schema14-upgrade','issued','i');
END $$;
ALTER TABLE adtech_budget.reservation_lease DISABLE TRIGGER reservation_lease_immutable;
WITH stamp AS (SELECT clock_timestamp() AS t)
UPDATE adtech_budget.reservation_lease
 SET created_at=stamp.t-interval '60 seconds',deadline=stamp.t-interval '30 seconds'
 FROM stamp WHERE tenant_id='schema14-upgrade' AND auction_id='unissued';
ALTER TABLE adtech_budget.reservation_lease ENABLE TRIGGER reservation_lease_immutable;
ALTER TABLE adtech_budget.delivery_authorization DISABLE TRIGGER delivery_authorization_immutable;
WITH stamp AS (SELECT clock_timestamp() AS t)
UPDATE adtech_budget.delivery_authorization
 SET issued_at=stamp.t-interval '360 seconds',expires_at=stamp.t-interval '60 seconds'
 FROM stamp WHERE tenant_id='schema14-upgrade' AND auction_id='issued';
ALTER TABLE adtech_budget.delivery_authorization ENABLE TRIGGER delivery_authorization_immutable;
SQL

snapshot(){
  # One read-only MVCC snapshot. Hash canonical JSONB row representations
  # ordered by bytewise collation; count and hash every ordinary source table.
  # Intended for small CI fixtures, not a production-scale audit algorithm.
  sql <<'SQL'
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'UTC';
SELECT format(
 'SELECT %L, count(*), encode(sha256(convert_to(coalesce(string_agg(to_jsonb(t)::text, chr(10) ORDER BY to_jsonb(t)::text COLLATE "C"),''''),''UTF8'')),''hex'') FROM %I.%I t',
 c.relname,n.nspname,c.relname)
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='adtech_budget' AND c.relkind='r'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
old_api(){
  PGUSER=adtech_reclaimer_test sql -c "SELECT auction_id,impression_id,kind FROM adtech_budget.list_reclaim_candidates('schema14-upgrade',2)"
}
[[ "$(sql -c "SELECT to_regprocedure('adtech_budget.list_reclaim_candidates_rotated(text,integer,timestamptz,text,text,text)') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ -s "$tmp/before" ]]
for table in account reservation candidate_binding reservation_lease auction_decision delivery_authorization delivery_policy delivery_policy_binding impression_evidence journal billing_outbox; do
  grep -Eq "^$table\|" "$tmp/before"
done
old_api > "$tmp/old-before"
printf 'issued|i|issued\nunissued|i|unissued\n' > "$tmp/expected"
diff -u "$tmp/expected" "$tmp/old-before"
# Apply the exact existing production migration, not a rewritten test copy.
sql -f migrations/0014_reclaim_rotation.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
old_api > "$tmp/old-after"
diff -u "$tmp/old-before" "$tmp/old-after"
PGUSER=adtech_reclaimer_test sql -c "SELECT auction_id,impression_id,kind FROM adtech_budget.list_reclaim_candidates_rotated('schema14-upgrade',2,NULL,NULL,NULL,NULL)" > "$tmp/new"
diff -u "$tmp/expected" "$tmp/new"
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
printf 'PASS: schema 13->14 preserves %s source table fingerprints and legacy mixed backlog discovery\n' "$(wc -l < "$tmp/before")"
