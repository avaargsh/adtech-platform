#!/usr/bin/env bash
# Populated source19 -> 20. No default enable, grant, or trading rewrite.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }
snapshot(){
 sql <<'SQL'
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'UTC';
SELECT format(
 'SELECT %L, count(*), encode(sha256(convert_to(coalesce(string_agg((%s)::text,chr(10) ORDER BY (%s)::text COLLATE "C"),''''),''UTF8'')),''hex'') FROM %I.%I t',
 c.relname,x.expr,x.expr,n.nspname,c.relname)
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 CROSS JOIN LATERAL (SELECT CASE WHEN c.relname='auction_admission_claim' THEN 'to_jsonb(t)-''lease_id''-''lease_login_name''-''lease_login_oid''' ELSE 'to_jsonb(t)' END AS expr) x
 WHERE n.nspname='adtech_budget' AND c.relkind='r' AND c.relname<>'source_lease_enforcement'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_budget.source_worker_lease_receipt")" == t ]]
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_budget.auction_admission_claim")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 17 ]]
sql -f migrations/0020_source_worker_lease_enforcement.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.source_lease_enforcement")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE lease_id IS NOT NULL OR lease_login_name IS NOT NULL OR lease_login_oid IS NOT NULL")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
sql -c "CREATE ROLE adtech_source_lease_enabler_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_lease_enabler"
for suffix in one two three four; do
 sql -c "CREATE ROLE adtech_leased_trader_$suffix LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_leased_trader"
done
echo 'PASS: source19 -> 20 preserves all 17 source fingerprints, existing NULL claim identities, empty enforcement and zero drift'
