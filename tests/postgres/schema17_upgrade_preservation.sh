#!/usr/bin/env bash
# Disposable, quiescent schema 16 -> 17 validation; not online upgrade proof.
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
 AND c.relname IN ('account','reservation','candidate_binding','reservation_lease','auction_decision','delivery_authorization','delivery_policy','delivery_policy_binding','impression_evidence','journal','billing_outbox','policy_projection_installation')
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regclass('adtech_budget.decision_fence_head') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 12 ]]
sql -f tests/postgres/schema14_privilege_contract.sql
sql -f migrations/0017_decision_admission_fence.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
sql -f tests/postgres/schema14_privilege_contract.sql
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.decision_fence_receipt")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.decision_fence_head")" == 0 ]]
sql -c "CREATE ROLE adtech_source_cutover_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_source_cutover"
sql -c "CREATE ROLE adtech_fenced_trader_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_fenced_trader"
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record; member_of text; allowed boolean;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN
 ('adtech_budget_source_cutover','adtech_budget_fenced_trader','adtech_source_cutover_test','adtech_fenced_trader_test') LOOP
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname IN ('adtech_source_cutover_test','adtech_fenced_trader_test'))
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls THEN
   RAISE EXCEPTION 'unsafe fence role %',r.rolname;
  END IF;
  IF NOT has_schema_privilege(r.oid,'adtech_budget','USAGE') OR has_schema_privilege(r.oid,'adtech_budget','CREATE') THEN RAISE EXCEPTION 'schema privilege mismatch %',r.rolname; END IF;
  member_of:=CASE r.rolname WHEN 'adtech_source_cutover_test' THEN 'adtech_budget_source_cutover'
   WHEN 'adtech_fenced_trader_test' THEN 'adtech_budget_fenced_trader' ELSE r.rolname END;
  IF NOT pg_has_role(r.oid,member_of::regrole,'MEMBER') THEN RAISE EXCEPTION 'missing membership %',r.rolname; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>member_of LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   allowed:=CASE member_of WHEN 'adtech_budget_source_cutover' THEN f.oid='adtech_budget.advance_decision_fence(text,bigint,bigint,text,text,text,bytea)'::regprocedure
    ELSE f.oid IN ('adtech_budget.read_auction_decision(text,text,text,text,bigint,text)'::regprocedure,
    'adtech_budget.read_fenced_auction_decision(bigint,text,text,text,text,bigint,text)'::regprocedure,
    'adtech_budget.record_fenced_auction_decision(bigint,text,text,text,text,bigint,text,text,text,text,text,bigint)'::regprocedure,
    'adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)'::regprocedure) END;
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM allowed THEN RAISE EXCEPTION 'unexpected EXECUTE % %',r.rolname,f.proname; END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_budget'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access % %',r.rolname,t.relname; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN
    RAISE EXCEPTION 'direct table access % %',r.rolname,t.relname;
   END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN
 ('adtech_budget_source_cutover','adtech_budget_fenced_trader','adtech_source_cutover_test','adtech_fenced_trader_test'))<>4 THEN RAISE EXCEPTION 'missing fence roles'; END IF;
END $$;
SQL
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo 'PASS: schema 16->17 preserves all 12 existing source table fingerprints, fresh fence tables empty, exact cutover/trader capabilities, legacy contract unchanged and zero financial drift'
