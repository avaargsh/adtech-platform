#!/usr/bin/env bash
# Disposable, quiescent control schema7 -> 8 upgrade. No online upgrade claim.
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
 WHERE n.nspname='adtech_config' AND c.relkind='r' AND c.relname<>'worker_incarnation_lease'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT to_regclass('adtech_config.worker_incarnation_lease') IS NULL")" == t ]]
# Require actual persisted activation evidence from the preceding fixture.
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_config.runtime_activation")" == t ]]
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_config.runtime_activation_worker")" == t ]]
[[ "$(sql -c "SELECT count(*)>0 FROM adtech_config.effective_runtime_head")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 11 ]]
sql -f migrations/config/0008_worker_incarnation_lease.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
[[ "$(sql -c "SELECT count(*) FROM adtech_config.worker_incarnation_lease")" == 0 ]]
sql -c "CREATE ROLE adtech_worker_lease_controller_test LOGIN PASSWORD 'test-only' IN ROLE adtech_config_worker_lease_controller"
sql -c "CREATE ROLE adtech_worker_lease_reader_test LOGIN PASSWORD 'test-only' IN ROLE adtech_config_worker_lease_reader"
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record; member_of text; allowed boolean;
 controller_fns oid[]:=ARRAY[
 'adtech_config.issue_worker_lease(text,bigint,text,text,integer)'::regprocedure,
 'adtech_config.renew_worker_lease(text,bigint,text,text,bigint,integer)'::regprocedure,
 'adtech_config.revoke_worker_lease(text,bigint,text,text,bigint)'::regprocedure];
 reader_fn oid:='adtech_config.worker_lease_live(text,bigint,text,text)'::regprocedure;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN
 ('adtech_config_worker_lease_controller','adtech_config_worker_lease_reader','adtech_worker_lease_controller_test','adtech_worker_lease_reader_test') LOOP
  member_of:=CASE r.rolname WHEN 'adtech_worker_lease_controller_test' THEN 'adtech_config_worker_lease_controller'
   WHEN 'adtech_worker_lease_reader_test' THEN 'adtech_config_worker_lease_reader' ELSE r.rolname END;
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname IN ('adtech_worker_lease_controller_test','adtech_worker_lease_reader_test'))
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls
   OR NOT has_schema_privilege(r.oid,'adtech_config','USAGE') OR has_schema_privilege(r.oid,'adtech_config','CREATE') OR
   has_schema_privilege(r.oid,'adtech_config','USAGE WITH GRANT OPTION') THEN
    RAISE EXCEPTION 'unsafe lease role %',r.rolname;
  END IF;
  IF NOT pg_has_role(r.oid,member_of::regrole,'MEMBER') THEN RAISE EXCEPTION 'missing lease membership %',r.rolname; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>member_of LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected lease membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_config'::regnamespace LOOP
   allowed:=CASE member_of WHEN 'adtech_config_worker_lease_controller' THEN f.oid=ANY(controller_fns) ELSE f.oid=reader_fn END;
   IF has_function_privilege(r.oid,f.oid,'EXECUTE WITH GRANT OPTION') OR has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM allowed THEN
    RAISE EXCEPTION 'unexpected lease EXECUTE % %',r.rolname,f.proname;
   END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_config'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access %',t.relname; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN RAISE EXCEPTION 'direct relation access %',t.relname; END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN
 ('adtech_config_worker_lease_controller','adtech_config_worker_lease_reader','adtech_worker_lease_controller_test','adtech_worker_lease_reader_test'))<>4 THEN
  RAISE EXCEPTION 'missing lease roles';
 END IF;
 -- Earlier configured service capabilities must not acquire lease authority.
 FOR r IN SELECT oid,rolname FROM pg_roles WHERE rolname LIKE 'adtech_config_%'
  AND rolname NOT IN ('adtech_config_owner','adtech_config_worker_lease_controller','adtech_config_worker_lease_reader') LOOP
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_config'::regnamespace AND (oid=ANY(controller_fns) OR oid=reader_fn) LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') THEN RAISE EXCEPTION 'old capability % got lease function %',r.rolname,f.proname; END IF;
  END LOOP;
 END LOOP;
END $$;
SQL
echo 'PASS: configuration schema7 -> 8 preserves 11 original fingerprints, empty lease table and exact split 3/1 role privileges'
