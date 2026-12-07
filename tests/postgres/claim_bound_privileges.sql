\set ON_ERROR_STOP on
-- Exact capability allowlist for both the role and a real restricted login.
DO $$
DECLARE r record; f record; t record; g record;
 allowed oid[] := ARRAY[
 'adtech_budget.claim_fenced_first_attempt(bigint,text,text,text,text,bigint,text,bytea)'::regprocedure::oid,
 'adtech_budget.record_claimed_auction_decision(bigint,text,text,text,text,bigint,text,bytea,text,text,text,text,bigint)'::regprocedure::oid,
 'adtech_budget.read_auction_decision(text,text,text,text,bigint,text)'::regprocedure::oid,
 'adtech_budget.read_fenced_auction_decision(bigint,text,text,text,text,bigint,text)'::regprocedure::oid,
 'adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)'::regprocedure::oid];
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_budget_claimed_trader','adtech_claimed_trader_test') LOOP
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname='adtech_claimed_trader_test')
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls
   OR NOT has_schema_privilege(r.oid,'adtech_budget','USAGE') OR has_schema_privilege(r.oid,'adtech_budget','CREATE')
  THEN RAISE EXCEPTION 'unsafe claim-bound trader %',r.rolname; END IF;
  IF NOT pg_has_role(r.oid,'adtech_budget_claimed_trader'::regrole,'MEMBER') THEN RAISE EXCEPTION 'missing role membership'; END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>'adtech_budget_claimed_trader' LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (f.oid=ANY(allowed)) THEN
    RAISE EXCEPTION 'unexpected claim-bound EXECUTE % %',r.rolname,f.proname;
   END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_budget'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access %',t.relname; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN RAISE EXCEPTION 'direct relation access %',t.relname;
   END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_budget_claimed_trader','adtech_claimed_trader_test'))<>2 THEN RAISE EXCEPTION 'missing claim-bound role'; END IF;
 FOR g IN SELECT oid,rolname FROM pg_roles WHERE rolname IN ('adtech_budget_trader','adtech_budget_fenced_trader','adtech_budget_first_attempt_claimer','adtech_budget_source_cutover','adtech_budget_decision_runtime_reader','adtech_budget_auditor') LOOP
  IF has_function_privilege(g.oid,allowed[1],'EXECUTE') OR has_function_privilege(g.oid,allowed[2],'EXECUTE') THEN
   RAISE EXCEPTION 'claim-bound cross capability %',g.rolname;
  END IF;
 END LOOP;
 RAISE NOTICE 'PASS: claim-bound trader exact five functions, no raw write or other role';
END $$;
