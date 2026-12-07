\set ON_ERROR_STOP on
-- Schema 14 service capability contract, run as trusted CI administrator.
-- Catalog-only: no application data writes or tenant RLS claim.
DO $$
DECLARE
 s oid := 'adtech_budget'::regnamespace;
 owner_id oid := 'adtech_budget_owner'::regrole;
 r record; f record; t record; g record;
 expected text[]; signature text; permitted boolean;
BEGIN
 IF EXISTS(SELECT 1 FROM pg_roles WHERE oid=owner_id AND
   (rolcanlogin OR rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls))
 OR EXISTS(SELECT 1 FROM pg_namespace WHERE oid=s AND nspowner<>owner_id) THEN
   RAISE EXCEPTION 'unsafe schema owner';
 END IF;
 IF EXISTS(SELECT 1 FROM pg_namespace n CROSS JOIN LATERAL
   aclexplode(COALESCE(n.nspacl,acldefault('n',n.nspowner))) a WHERE n.oid=s AND a.grantee=0) THEN
   RAISE EXCEPTION 'public schema grant';
 END IF;
 FOR r IN SELECT v.name,v.cap,v.login_expected,p.* FROM (VALUES
   ('adtech_budget_trader','trader',false),('adtech_go_trader','trader',true),
   ('adtech_budget_delivery','delivery',false),('adtech_policy_delivery_test','delivery',true),
   ('adtech_budget_evidence_biller','evidence_biller',false),('adtech_policy_evidence_test','evidence_biller',true),
   ('adtech_budget_biller','biller',false),('adtech_budget_auditor','auditor',false),
   ('adtech_budget_reclaimer','reclaimer',false),('adtech_reclaimer_test','reclaimer',true),
   ('adtech_lease_reclaimer_test','reclaimer',true),
   ('adtech_budget_outbox','outbox',false),('adtech_outbox_test','outbox',true)
 ) v(name,cap,login_expected) LEFT JOIN pg_roles p ON p.rolname=v.name
 ORDER BY v.login_expected,v.name
 LOOP
   IF r.oid IS NULL OR r.rolcanlogin IS DISTINCT FROM r.login_expected
   OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls THEN
     RAISE EXCEPTION 'missing or unsafe service role %',r.name;
   END IF;
   IF NOT pg_has_role(r.oid,('adtech_budget_'||r.cap)::regrole,'MEMBER') THEN
     RAISE EXCEPTION 'missing service membership %',r.name;
   END IF;
   FOR g IN SELECT oid,rolname FROM pg_roles WHERE rolname IN
     ('adtech_budget_owner','adtech_budget_trader','adtech_budget_delivery','adtech_budget_evidence_biller',
      'adtech_budget_biller','adtech_budget_auditor','adtech_budget_reclaimer','adtech_budget_outbox')
     AND rolname<>('adtech_budget_'||r.cap)
   LOOP
     IF pg_has_role(r.oid,g.oid,'MEMBER') THEN RAISE EXCEPTION 'cross-role membership % -> %',r.name,g.rolname; END IF;
   END LOOP;
   IF NOT has_schema_privilege(r.oid,s,'USAGE') OR has_schema_privilege(r.oid,s,'CREATE') THEN
     RAISE EXCEPTION 'schema privilege mismatch %',r.name;
   END IF;
   expected:=CASE r.cap
     WHEN 'trader' THEN ARRAY[
       'reserve(text,text,text,text,text,bigint,text)','release(text,text,text,text)',
       'reserve_candidate(text,text,text,text,text,bigint,text,text,text)',
       'read_auction_decision(text,text,text,text,bigint,text)',
       'record_auction_decision(text,text,text,text,bigint,text,text,text,text,text,bigint)']
     WHEN 'delivery' THEN ARRAY['authorize_policy_delivery(text,text,text)']
     WHEN 'evidence_biller' THEN ARRAY['accept_policy_impression(text,text,text,uuid,text,text,timestamptz,text)']
     WHEN 'reclaimer' THEN ARRAY['reclaim_expired_authorization(text,text,text,uuid)',
       'reclaim_unissued_reservation(text,text,text)','list_reclaim_candidates(text,integer)',
       'list_reclaim_candidates_rotated(text,integer,timestamptz,text,text,text)']
     WHEN 'outbox' THEN ARRAY['claim_billing_outbox(text,integer,integer)',
       'ack_billing_outbox(text,text,uuid)','retry_billing_outbox(text,text,uuid,integer)']
     ELSE ARRAY[]::text[] END;
   FOREACH signature IN ARRAY expected LOOP
     IF NOT has_function_privilege(r.oid,('adtech_budget.'||signature)::regprocedure,'EXECUTE') THEN
       RAISE EXCEPTION 'missing EXECUTE % %',r.name,signature;
     END IF;
   END LOOP;
   FOR f IN SELECT * FROM pg_proc WHERE pronamespace=s LOOP
     permitted:=EXISTS(SELECT 1 FROM unnest(expected) AS e(sig)
       WHERE ('adtech_budget.'||e.sig)::regprocedure=f.oid);
     IF has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM permitted THEN
       RAISE EXCEPTION 'unexpected EXECUTE % %',r.name,f.proname;
     END IF;
     IF f.proowner<>owner_id OR (permitted AND NOT f.prosecdef)
       OR (f.prosecdef AND NOT EXISTS(SELECT 1 FROM unnest(f.proconfig) AS c(setting)
         WHERE replace(c.setting,' ','')='search_path=pg_catalog,pg_temp'))
       OR EXISTS(SELECT 1 FROM aclexplode(COALESCE(f.proacl,acldefault('f',f.proowner))) a WHERE a.grantee=0) THEN
       RAISE EXCEPTION 'unsafe function boundary %',f.proname;
     END IF;
   END LOOP;
   FOR t IN SELECT * FROM pg_class WHERE relnamespace=s AND relkind IN ('r','p','v','m','f','S') LOOP
     IF t.relowner<>owner_id OR EXISTS(SELECT 1 FROM aclexplode(COALESCE(t.relacl,
       acldefault(CASE WHEN t.relkind='S' THEN 's'::"char" ELSE 'r'::"char" END,t.relowner))) a WHERE a.grantee=0) THEN
       RAISE EXCEPTION 'unsafe relation boundary %',t.relname;
     END IF;
     IF EXISTS(SELECT 1 FROM pg_attribute c CROSS JOIN LATERAL aclexplode(c.attacl) a
       WHERE c.attrelid=t.oid AND c.attnum>0 AND NOT c.attisdropped AND a.grantee=0) THEN
       RAISE EXCEPTION 'public column grant %',t.relname;
     END IF;
     IF t.relkind='S' THEN
       IF has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE') THEN
         RAISE EXCEPTION 'unexpected sequence privilege % %',r.name,t.relname;
       END IF;
       CONTINUE;
     END IF;
     IF has_table_privilege(r.oid,t.oid,'INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
       OR has_any_column_privilege(r.oid,t.oid,'INSERT,UPDATE,REFERENCES') THEN
       RAISE EXCEPTION 'direct mutation % %',r.name,t.relname;
     END IF;
     IF (r.cap='auditor' AND NOT has_table_privilege(r.oid,t.oid,'SELECT'))
       OR (r.cap<>'auditor' AND (has_table_privilege(r.oid,t.oid,'SELECT') OR has_any_column_privilege(r.oid,t.oid,'SELECT'))) THEN
       RAISE EXCEPTION 'SELECT privilege mismatch % %',r.name,t.relname;
     END IF;
   END LOOP;
 END LOOP;
 RAISE NOTICE 'PASS: schema14 effective privilege contract';
END $$;
