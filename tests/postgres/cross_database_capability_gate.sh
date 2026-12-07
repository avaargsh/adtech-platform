#!/usr/bin/env bash
# Disposable CI only, after the independent inbox and process recovery gates.
# Source and inbox DBs are distinct within the same PostgreSQL cluster.
set -euo pipefail
sql(){ psql -X -qAt -v ON_ERROR_STOP=1 "$@"; }
# Actual restricted inbox login has no source financial capability.
PGUSER=adtech_inbox_test sql <<'SQL'
DO $$
BEGIN
 IF session_user<>'adtech_inbox_test' OR has_schema_privilege(current_user,'adtech_budget','USAGE') THEN
  RAISE EXCEPTION 'inbox source schema access';
 END IF;
 BEGIN
  PERFORM 1 FROM adtech_budget.account LIMIT 1;
  RAISE EXCEPTION 'inbox can read source account';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.claim_billing_outbox('isolation-probe',1,30);
  RAISE EXCEPTION 'inbox can claim source outbox';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
SQL
# Source outbox login cannot act as a downstream receipt consumer.
PGDATABASE=adtech_consumer_test PGUSER=adtech_outbox_test sql <<'SQL'
DO $$
BEGIN
 IF session_user<>'adtech_outbox_test' OR has_schema_privilege(current_user,'adtech_inbox','USAGE') THEN
  RAISE EXCEPTION 'outbox downstream schema access';
 END IF;
 BEGIN
  PERFORM 1 FROM adtech_inbox.ledger_receipt LIMIT 1;
  RAISE EXCEPTION 'outbox can read downstream receipt';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_inbox.accept_ledger_posted('isolation-probe','event','{}'::jsonb);
  RAISE EXCEPTION 'outbox can accept downstream receipt';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
SQL
# The trusted consumer has exactly the intended read/accept capabilities.
PGDATABASE=adtech_consumer_test PGUSER=adtech_inbox_test sql <<'SQL'
DO $$
BEGIN
 IF session_user<>'adtech_inbox_test'
 OR NOT has_schema_privilege(current_user,'adtech_inbox','USAGE')
 OR has_schema_privilege(current_user,'adtech_inbox','CREATE')
 OR NOT has_function_privilege(current_user,'adtech_inbox.accept_ledger_posted(text,text,jsonb)','EXECUTE')
 OR has_function_privilege(current_user,'adtech_inbox.reject_receipt_mutation()','EXECUTE')
 OR NOT has_table_privilege(current_user,'adtech_inbox.ledger_receipt','SELECT')
 OR has_table_privilege(current_user,'adtech_inbox.ledger_receipt','INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
 OR has_any_column_privilege(current_user,'adtech_inbox.ledger_receipt','INSERT,UPDATE,REFERENCES') THEN
  RAISE EXCEPTION 'inbox capability mismatch';
 END IF;
 IF NOT EXISTS(SELECT 1 FROM adtech_inbox.ledger_receipt) THEN
  RAISE EXCEPTION 'missing prior durable receipt fixture';
 END IF;
END $$;
SQL
# No privileged attributes or cross-capability memberships on the login or
# its group. CONNECT permission itself is deliberately not tested.
PGDATABASE=adtech_consumer_test sql <<'SQL'
DO $$
DECLARE r record; g record;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_inbox_consumer','adtech_inbox_test','adtech_inbox_owner') LOOP
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname='adtech_inbox_test')
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls THEN
   RAISE EXCEPTION 'unsafe inbox role %',r.rolname;
  END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE rolname LIKE 'adtech_budget_%' LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'cross-database role membership % %',r.rolname,g.rolname; END IF;
  END LOOP;
 END LOOP;
 IF NOT pg_has_role('adtech_inbox_test','adtech_inbox_consumer','MEMBER')
 OR pg_has_role('adtech_inbox_test','adtech_inbox_owner','MEMBER')
 OR pg_has_role('adtech_inbox_consumer','adtech_inbox_owner','MEMBER')
 OR pg_has_role('adtech_outbox_test','adtech_inbox_consumer','MEMBER')
 OR pg_has_role('adtech_outbox_test','adtech_inbox_owner','MEMBER') THEN
  RAISE EXCEPTION 'inbox membership mismatch';
 END IF;
END $$;
SQL
echo 'PASS: actual source outbox and downstream inbox logins enforce distinct capabilities'
