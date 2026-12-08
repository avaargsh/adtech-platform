#!/usr/bin/env bash
# Disposable populated schema8 -> 9; no online upgrade claim.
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
 WHERE n.nspname='adtech_config' AND c.relkind='r'
 ORDER BY c.relname COLLATE "C"
\gexec
COMMIT;
SQL
}
[[ "$(sql -c "SELECT count(*)>=3 FROM adtech_config.worker_incarnation_lease")" == t ]]
[[ "$(sql -c "SELECT to_regprocedure('adtech_config.read_worker_lease_evidence(text,bigint,text,text)') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 12 ]]
sql -f migrations/config/0009_worker_lease_evidence.sql
snapshot > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
sql -c "CREATE ROLE adtech_worker_lease_evidence_test LOGIN PASSWORD 'test-only' IN ROLE adtech_config_worker_lease_evidence_reader"
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record;
 evidence_fn oid:='adtech_config.read_worker_lease_evidence(text,bigint,text,text)'::regprocedure;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_config_worker_lease_evidence_reader','adtech_worker_lease_evidence_test') LOOP
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname='adtech_worker_lease_evidence_test')
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls
   OR NOT has_schema_privilege(r.oid,'adtech_config','USAGE') OR has_schema_privilege(r.oid,'adtech_config','CREATE')
   OR has_schema_privilege(r.oid,'adtech_config','USAGE WITH GRANT OPTION') THEN RAISE EXCEPTION 'unsafe evidence role %',r.rolname; END IF;
  IF NOT pg_has_role(r.oid,'adtech_config_worker_lease_evidence_reader','MEMBER') THEN RAISE EXCEPTION 'missing evidence membership'; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>'adtech_config_worker_lease_evidence_reader' LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected evidence membership %',g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_config'::regnamespace LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE WITH GRANT OPTION') OR has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (f.oid=evidence_fn)
    THEN RAISE EXCEPTION 'unexpected evidence EXECUTE % %',r.rolname,f.proname; END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_config'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access'; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN RAISE EXCEPTION 'direct relation access'; END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_config_worker_lease_evidence_reader','adtech_worker_lease_evidence_test'))<>2 THEN RAISE EXCEPTION 'missing evidence roles'; END IF;
 FOR r IN SELECT oid,rolname FROM pg_roles WHERE (rolname LIKE 'adtech_config_%' OR rolname LIKE 'adtech_worker_lease_%') AND rolname NOT IN ('adtech_config_owner','adtech_config_worker_lease_evidence_reader','adtech_worker_lease_evidence_test') LOOP
  IF has_function_privilege(r.oid,evidence_fn,'EXECUTE') THEN RAISE EXCEPTION 'old capability % got evidence function',r.rolname; END IF;
 END LOOP;
END $$;
SQL
echo 'PASS: schema8 -> 9 preserves all 12 original control table fingerprints including leases; exact evidence-only role'
