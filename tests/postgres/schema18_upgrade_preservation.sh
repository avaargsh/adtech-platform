#!/usr/bin/env bash
# Disposable quiescent schema17 -> 18 CI fixture only; no online upgrade claim.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }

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
 WHERE n.nspname='adtech_budget' AND c.relkind='r' AND c.relname<>'auction_first_attempt'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regclass('adtech_budget.auction_first_attempt') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 14 ]]
sql -f migrations/0018_auction_first_attempt.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.auction_first_attempt")" == 0 ]]
echo 'PASS: schema17 -> 18 preserved all 14 existing source tables'
