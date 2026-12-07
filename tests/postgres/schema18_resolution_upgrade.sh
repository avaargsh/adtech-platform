#!/usr/bin/env bash
# Disposable quiescent schema 17 -> 18 check; no online migration claim.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }
snapshot(){
  sql <<'SQL'
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL TIME ZONE 'UTC';
SELECT format(
 'SELECT %L, count(*), encode(sha256(convert_to(coalesce(string_agg((%s)::text, chr(10) ORDER BY (%s)::text COLLATE "C"),''''),''UTF8'')),''hex'') FROM %I.%I t',
 c.relname,
 CASE WHEN c.relname='auction_admission_claim' THEN 'to_jsonb(t)-''claimed_at''' ELSE 'to_jsonb(t)' END,
 CASE WHEN c.relname='auction_admission_claim' THEN 'to_jsonb(t)-''claimed_at''' ELSE 'to_jsonb(t)' END,
 n.nspname,c.relname)
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='adtech_budget' AND c.relkind='r' AND c.relname<>'auction_admission_resolution'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regclass('adtech_budget.auction_admission_resolution') IS NULL")" == t ]]
# Require the independent seed fixture to have run under exact canonical 0017.
[[ "$(sql -c "SELECT NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema='adtech_budget' AND table_name='auction_admission_claim' AND column_name='claimed_at')")" == t ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id='admission-upgrade-go'")" == 4 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id='admission-upgrade-go'")" == 2 ]]
# Compare all original columns: only the newly added claim timestamp is excluded.
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 14 ]]
sql -f migrations/0018_auction_admission_resolution.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.auction_admission_resolution")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE claimed_at IS NOT NULL")" == 0 ]]
sql -c "CREATE ROLE adtech_admission_observer_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_admission_observer"
sql -c "CREATE ROLE adtech_admission_resolver_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_admission_resolver"
sql -f tests/postgres/schema14_privilege_contract.sql
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record;
 member_of text; allowed boolean; resolver_fn oid:='adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text)'::regprocedure;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_budget_admission_resolver','adtech_admission_resolver_test','adtech_budget_admission_observer','adtech_admission_observer_test') LOOP
  member_of:=CASE r.rolname WHEN 'adtech_admission_resolver_test' THEN 'adtech_budget_admission_resolver'
   WHEN 'adtech_admission_observer_test' THEN 'adtech_budget_admission_observer' ELSE r.rolname END;
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname IN ('adtech_admission_resolver_test','adtech_admission_observer_test'))
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls
   OR NOT has_schema_privilege(r.oid,'adtech_budget','USAGE') OR has_schema_privilege(r.oid,'adtech_budget','CREATE') OR has_schema_privilege(r.oid,'adtech_budget','USAGE WITH GRANT OPTION')
  THEN RAISE EXCEPTION 'unsafe resolution role %',r.rolname; END IF;
  IF NOT pg_has_role(r.oid,member_of::regrole,'MEMBER') THEN RAISE EXCEPTION 'missing role membership'; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>member_of LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   allowed:=CASE member_of WHEN 'adtech_budget_admission_observer' THEN f.oid IN (
    'adtech_budget.observe_auction_admission(text,text,text,text,bigint)'::regprocedure,
    'adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer)'::regprocedure)
    ELSE f.oid=resolver_fn END;
   IF has_function_privilege(r.oid,f.oid,'EXECUTE WITH GRANT OPTION') OR has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM allowed THEN RAISE EXCEPTION 'resolution EXECUTE % %',r.rolname,f.proname; END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_budget'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access %',t.relname; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN RAISE EXCEPTION 'direct relation access %',t.relname; END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_budget_admission_resolver','adtech_admission_resolver_test','adtech_budget_admission_observer','adtech_admission_observer_test'))<>4 THEN RAISE EXCEPTION 'missing resolution roles'; END IF;
 -- Existing service roles including new source fences must not resolve.
 FOR g IN SELECT oid,rolname FROM pg_roles WHERE rolname IN
 ('adtech_budget_admission_projector','adtech_budget_fenced_trader','adtech_budget_admission_observer','adtech_admission_observer_test','adtech_budget_trader','adtech_budget_auditor','adtech_budget_decision_runtime_reader','adtech_budget_policy_installer','adtech_budget_policy_verifier') LOOP
  IF has_function_privilege(g.oid,resolver_fn,'EXECUTE') THEN RAISE EXCEPTION 'cross capability resolution %',g.rolname; END IF;
 END LOOP;
END $$;
SQL
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo 'PASS: schema17 -> 18 preserves 14 source fingerprints, empty resolution table, all old timestamps NULL, exact separate observer/resolver roles and zero drift'
