#!/usr/bin/env bash
# Disposable quiescent schema16 -> 17 fixture; not an online upgrade claim.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }

snapshot(){
  sql <<'SQL'
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'UTC';
SELECT format(
 'SELECT %L, count(*), encode(sha256(convert_to(coalesce(string_agg(to_jsonb(t)::text, chr(10) ORDER BY to_jsonb(t)::text COLLATE "C"),''''),''UTF8'')),''hex'') FROM %I.%I t',
 c.relname,n.nspname,c.relname)
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='adtech_budget' AND c.relkind='r'
 AND c.relname NOT IN ('auction_admission_epoch','auction_admission_claim')
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regclass('adtech_budget.auction_admission_epoch') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 12 ]]
sql -f migrations/0017_source_auction_admission.sql
snapshot > "$tmp/after"
cmp "$tmp/before" "$tmp/after"
[[ "$(sql -c 'SELECT count(*)=0 FROM adtech_budget.auction_admission_epoch')" == t ]]
[[ "$(sql -c 'SELECT count(*)=0 FROM adtech_budget.auction_admission_claim')" == t ]]
echo "schema17_upgrade_preservation=PASS existing_tables=12 new_tables_empty=2"
