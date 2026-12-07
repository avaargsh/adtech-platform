#!/usr/bin/env bash
# Disposable quiescent schema15 -> 16 CI fixture only; no online upgrade claim.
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
 WHERE n.nspname='adtech_budget' AND c.relkind='r'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regprocedure('adtech_budget.read_decision_runtime(text,text,text,text,bigint)') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 12 ]]
for table in account reservation candidate_binding reservation_lease auction_decision delivery_authorization delivery_policy delivery_policy_binding impression_evidence journal billing_outbox policy_projection_installation; do
  grep -Eq "^$table\|" "$tmp/before"
done
sql -f tests/postgres/schema14_privilege_contract.sql
sql -f migrations/0016_historical_decision_runtime.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
sql -f tests/postgres/schema14_privilege_contract.sql
sql -c "CREATE ROLE adtech_decision_runtime_reader_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_decision_runtime_reader"
# Audit exact effective function, schema and relation permissions for all
# V0.3 capability groups and the actual new restricted login.
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record; allowed text; member_of text;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN
 ('adtech_budget_policy_installer','adtech_budget_policy_verifier',
  'adtech_budget_decision_runtime_reader','adtech_decision_runtime_reader_test') LOOP
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname='adtech_decision_runtime_reader_test')
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls THEN
   RAISE EXCEPTION 'unsafe V0.3 capability role %',r.rolname;
  END IF;
  IF NOT has_schema_privilege(r.oid,'adtech_budget','USAGE') OR has_schema_privilege(r.oid,'adtech_budget','CREATE') THEN
   RAISE EXCEPTION 'schema privilege mismatch %',r.rolname;
  END IF;
  member_of:=CASE WHEN r.rolname='adtech_decision_runtime_reader_test' THEN 'adtech_budget_decision_runtime_reader' ELSE r.rolname END;
  IF NOT pg_has_role(r.oid,member_of::regrole,'MEMBER') THEN RAISE EXCEPTION 'missing role membership %',r.rolname; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>member_of LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected role membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  allowed:=CASE r.rolname
   WHEN 'adtech_budget_policy_installer' THEN 'adtech_budget.install_policy_projection(text,text,text,bytea)'
   WHEN 'adtech_budget_policy_verifier' THEN 'adtech_budget.verify_policy_projection(text,text,text,bytea)'
   ELSE 'adtech_budget.read_decision_runtime(text,text,text,text,bigint)' END;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (f.oid=allowed::regprocedure) THEN
    RAISE EXCEPTION 'unexpected EXECUTE % %',r.rolname,f.proname;
   END IF;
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
 ('adtech_budget_policy_installer','adtech_budget_policy_verifier',
  'adtech_budget_decision_runtime_reader','adtech_decision_runtime_reader_test'))<>4 THEN
  RAISE EXCEPTION 'missing V0.3 capability roles';
 END IF;
END $$;
SQL
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo 'PASS: schema 15->16 preserves all 12 source table fingerprints, exact historical reader and policy-role capabilities, legacy privilege contract and zero financial drift'
