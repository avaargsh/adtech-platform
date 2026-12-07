#!/usr/bin/env bash
# Disposable, quiescent schema14 CI fixture only. No online upgrade claim.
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
[[ "$(sql -c "SELECT to_regclass('adtech_budget.policy_projection_installation') IS NULL")" == t ]]
snapshot > "$tmp/before"
[[ "$(wc -l < "$tmp/before")" == 11 ]]
for table in account reservation candidate_binding reservation_lease auction_decision delivery_authorization delivery_policy delivery_policy_binding impression_evidence journal billing_outbox; do
  grep -Eq "^$table\|" "$tmp/before"
done
sql -f tests/postgres/schema14_privilege_contract.sql
sql -f migrations/0015_policy_projection_installation.sql
snapshot > "$tmp/after-all"
[[ "$(wc -l < "$tmp/after-all")" == 12 ]]
grep -v '^policy_projection_installation|' "$tmp/after-all" > "$tmp/after"
diff -u "$tmp/before" "$tmp/after"
[[ "$(sql -c 'SELECT count(*) FROM adtech_budget.policy_projection_installation')" == 0 ]]
# Re-run the complete legacy role allowlist against the expanded schema.
sql -f tests/postgres/schema14_privilege_contract.sql
# New group capabilities are exact, not inherited financial permissions.
sql <<'SQL'
DO $$
DECLARE r record; f record; t record; g record; allowed text;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_budget_policy_installer','adtech_budget_policy_verifier') LOOP
  IF r.rolcanlogin OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls THEN
   RAISE EXCEPTION 'unsafe policy role %',r.rolname;
  END IF;
  IF NOT has_schema_privilege(r.oid,'adtech_budget','USAGE') OR has_schema_privilege(r.oid,'adtech_budget','CREATE') THEN
   RAISE EXCEPTION 'policy schema privilege mismatch %',r.rolname;
  END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE rolname LIKE 'adtech_budget_%' AND oid<>r.oid LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'cross-capability membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  allowed:=CASE r.rolname WHEN 'adtech_budget_policy_installer' THEN 'adtech_budget.install_policy_projection(text,text,text,bytea)' ELSE 'adtech_budget.verify_policy_projection(text,text,text,bytea)' END;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (f.oid=allowed::regprocedure) THEN
    RAISE EXCEPTION 'unexpected policy EXECUTE % %',r.rolname,f.proname;
   END IF;
  END LOOP;
  FOR t IN SELECT oid,relname FROM pg_class WHERE relnamespace='adtech_budget'::regnamespace AND relkind IN ('r','p','v','m','f') LOOP
   IF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN
    RAISE EXCEPTION 'direct policy table access % %',r.rolname,t.relname;
   END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_budget_policy_installer','adtech_budget_policy_verifier'))<>2 THEN
  RAISE EXCEPTION 'missing policy service roles';
 END IF;
END $$;
SQL
[[ "$(sql -c "SELECT count(*) FROM adtech_budget.reconciliation_violations")" == 0 ]]
echo 'PASS: schema 14->15 preserves 11 existing table fingerprints, legacy privilege contract, exact new policy group capabilities and zero financial drift'
