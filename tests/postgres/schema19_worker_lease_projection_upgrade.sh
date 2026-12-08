#!/usr/bin/env bash
# Quiescent populated source18 -> 19, no online upgrade or serving rollout.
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
 WHERE n.nspname='adtech_budget' AND c.relkind='r' AND c.relname NOT IN ('source_worker_lease','source_worker_lease_receipt')
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regclass('adtech_budget.source_worker_lease') IS NULL")" == t ]]
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_budget.auction_admission_resolution")" == t ]]
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_budget.auction_admission_claim")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 15 ]]
sql -f migrations/0019_source_worker_lease_projection.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.source_worker_lease")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.source_worker_lease_receipt")" == 0 ]]
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
sql -c "CREATE ROLE adtech_source_lease_projector_test LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_lease_projector"
for suffix in one two three four; do
  sql -c "CREATE ROLE adtech_lease_pending_$suffix LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_leased_trader"
done
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record; group_name text; is_projector boolean;
 allowed oid[]:=ARRAY[
 'adtech_budget.begin_source_worker_lease_observation(text,bigint,text,text,text,bigint)'::regprocedure,
 'adtech_budget.project_source_worker_lease(text,bigint,text,text,text,bigint,uuid,text,bigint,text,text,text,integer)'::regprocedure,
 'adtech_budget.revoke_source_worker_lease(text,bigint,text,text,bigint,text)'::regprocedure,
 'adtech_budget.read_source_worker_lease_receipt(text,bigint,text,text,text)'::regprocedure];
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_budget_lease_projector','adtech_budget_leased_trader','adtech_source_lease_projector_test',
 'adtech_lease_pending_one','adtech_lease_pending_two','adtech_lease_pending_three','adtech_lease_pending_four') LOOP
  is_projector:=r.rolname IN ('adtech_budget_lease_projector','adtech_source_lease_projector_test');
  group_name:=CASE WHEN is_projector THEN 'adtech_budget_lease_projector' ELSE 'adtech_budget_leased_trader' END;
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname<>group_name)
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls
   OR has_schema_privilege(r.oid,'adtech_budget','USAGE') IS DISTINCT FROM is_projector
   OR has_schema_privilege(r.oid,'adtech_budget','CREATE')
   OR has_schema_privilege(r.oid,'adtech_budget','USAGE WITH GRANT OPTION') THEN RAISE EXCEPTION 'unsafe source lease role %',r.rolname; END IF;
  IF EXISTS(SELECT 1 FROM pg_auth_members am WHERE am.member=r.oid AND am.admin_option) THEN RAISE EXCEPTION 'lease role can delegate membership'; END IF;
  IF NOT pg_has_role(r.oid,group_name::regrole,'MEMBER') THEN RAISE EXCEPTION 'missing role membership'; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>group_name LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected source lease membership %',g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE WITH GRANT OPTION') OR has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (is_projector AND f.oid=ANY(allowed))
   THEN RAISE EXCEPTION 'unexpected source lease function % %',r.rolname,f.proname; END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_budget'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access'; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN RAISE EXCEPTION 'direct relation access'; END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_budget_lease_projector','adtech_budget_leased_trader','adtech_source_lease_projector_test',
 'adtech_lease_pending_one','adtech_lease_pending_two','adtech_lease_pending_three','adtech_lease_pending_four'))<>7 THEN RAISE EXCEPTION 'missing lease roles'; END IF;
 FOR r IN SELECT oid,rolname FROM pg_roles WHERE rolname LIKE 'adtech_budget_%' AND rolname NOT IN ('adtech_budget_owner','adtech_budget_lease_projector') LOOP
  FOR f IN SELECT oid FROM pg_proc WHERE oid=ANY(allowed) LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') THEN RAISE EXCEPTION 'old capability % got lease projector',r.rolname; END IF;
  END LOOP;
 END LOOP;
END $$;
SQL
echo 'PASS: source18 -> 19 preserves all 15 source fingerprints, empty projection/receipt, exact projector and inert pending identity ACLs, zero drift'
