\set ON_ERROR_STOP on
-- Catalog checks in disposable PG15/16 CI. Schema14 contract continues
-- to cover original trading/billing/audit roles; this checks the new role.
DO $$
DECLARE
 r record; f record; t record; g record;
 allowed oid := 'adtech_budget.claim_first_attempt(text,text,text,text,bigint)'::regprocedure;
BEGIN
 FOR r IN SELECT * FROM pg_roles WHERE rolname IN ('adtech_budget_first_attempt_claimer','adtech_first_attempt_test') LOOP
  IF r.rolcanlogin IS DISTINCT FROM (r.rolname='adtech_first_attempt_test')
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls THEN
   RAISE EXCEPTION 'unsafe first attempt role %',r.rolname;
  END IF;
  IF NOT has_schema_privilege(r.oid,'adtech_budget','USAGE') OR has_schema_privilege(r.oid,'adtech_budget','CREATE') THEN
   RAISE EXCEPTION 'claim schema privilege mismatch %',r.rolname;
  END IF;
  IF NOT pg_has_role(r.oid,'adtech_budget_first_attempt_claimer'::regrole,'MEMBER') THEN
   RAISE EXCEPTION 'missing claim membership %',r.rolname;
  END IF;
  FOR g IN SELECT oid,rolname FROM pg_roles WHERE oid<>r.oid AND rolname<>'adtech_budget_first_attempt_claimer' LOOP
   IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'unexpected claim membership % -> %',r.rolname,g.rolname; END IF;
  END LOOP;
  FOR f IN SELECT oid,proname FROM pg_proc WHERE pronamespace='adtech_budget'::regnamespace LOOP
   IF has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (f.oid=allowed) THEN
    RAISE EXCEPTION 'unexpected claim EXECUTE % %',r.rolname,f.proname;
   END IF;
  END LOOP;
  FOR t IN SELECT oid,relname,relkind FROM pg_class WHERE relnamespace='adtech_budget'::regnamespace AND relkind IN ('r','p','v','m','f','S') LOOP
   IF t.relkind='S' THEN
    IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN RAISE EXCEPTION 'direct sequence access %',t.relname; END IF;
   ELSIF has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
    OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') THEN
    RAISE EXCEPTION 'direct relation access %',t.relname;
   END IF;
  END LOOP;
 END LOOP;
 IF (SELECT count(*) FROM pg_roles WHERE rolname IN ('adtech_budget_first_attempt_claimer','adtech_first_attempt_test'))<>2 THEN RAISE EXCEPTION 'missing claim role'; END IF;
 FOR g IN SELECT oid,rolname FROM pg_roles WHERE rolname IN ('adtech_budget_decision_runtime_reader','adtech_budget_policy_installer','adtech_budget_policy_verifier','adtech_budget_source_cutover','adtech_budget_fenced_trader') LOOP
  IF has_function_privilege(g.oid,allowed,'EXECUTE') OR has_table_privilege(g.oid,'adtech_budget.auction_first_attempt','SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER') THEN
   RAISE EXCEPTION 'cross capability claim access %',g.rolname;
  END IF;
 END LOOP;
 RAISE NOTICE 'PASS: exact first-attempt function-only role and capability isolation';
END $$;

-- Existing legacy or registered decision prevents claim for that key;
-- neither changing the floor nor the currency returns permission.
INSERT INTO adtech_budget.auction_decision(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version)
 VALUES('first-attempt-sql','old','i','USD',1,'legacy');
SET ROLE adtech_budget_first_attempt_claimer;
DO $$
BEGIN
 IF adtech_budget.claim_first_attempt('first-attempt-sql','old','i','USD',1)
 OR adtech_budget.claim_first_attempt('first-attempt-sql','old','i','EUR',2) THEN RAISE EXCEPTION 'canonical row permitted new claim'; END IF;
 IF NOT adtech_budget.claim_first_attempt('first-attempt-sql','a','i','USD',1) THEN RAISE EXCEPTION 'fresh claim denied'; END IF;
 IF adtech_budget.claim_first_attempt('first-attempt-sql','a','i','EUR',2) THEN RAISE EXCEPTION 'different request bypassed claim'; END IF;
 IF NOT adtech_budget.claim_first_attempt('first-attempt-other-tenant','a','i','USD',1) THEN RAISE EXCEPTION 'tenant key collision'; END IF;
 BEGIN
  PERFORM adtech_budget.claim_first_attempt('','a','i','USD',1);
  RAISE EXCEPTION 'invalid claim accepted';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
END $$;
RESET ROLE;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id='first-attempt-sql')<>1 THEN RAISE EXCEPTION 'incorrect claim cardinality'; END IF;
 IF (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id='first-attempt-sql')<>1 THEN RAISE EXCEPTION 'claim wrote decision'; END IF;
 IF EXISTS(SELECT 1 FROM adtech_budget.reservation WHERE tenant_id='first-attempt-sql') THEN RAISE EXCEPTION 'claim wrote reservation'; END IF;
 IF EXISTS(SELECT 1 FROM adtech_budget.journal WHERE tenant_id='first-attempt-sql') THEN RAISE EXCEPTION 'claim wrote journal'; END IF;
 BEGIN
  UPDATE adtech_budget.auction_first_attempt SET floor_micro_cpm=2 WHERE tenant_id='first-attempt-sql';
  RAISE EXCEPTION 'claim mutable';
 EXCEPTION WHEN check_violation THEN NULL;
 END;
END $$;
