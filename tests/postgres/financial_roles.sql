\set ON_ERROR_STOP on
-- Fixtures created by the migration/admin role, not the runtime roles.
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('roles','c','USD',1000);

SET ROLE adtech_budget_trader;
DO $$
BEGIN
 IF adtech_budget.reserve('roles','c','a','i','USD',100,'v1') <> 'reserved' THEN
   RAISE EXCEPTION 'trader cannot reserve';
 END IF;
 IF adtech_budget.reserve('roles','c','release','i','USD',20,'v1') <> 'reserved' THEN
   RAISE EXCEPTION 'trader cannot reserve releasable amount';
 END IF;
 IF adtech_budget.release('roles','c','release','i') <> 'released' THEN
   RAISE EXCEPTION 'trader cannot release';
 END IF;
 BEGIN
   UPDATE adtech_budget.account SET consumed_nano=1 WHERE tenant_id='roles';
   RAISE EXCEPTION 'direct update allowed';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_billable('roles','c','a','i','e','pub','v1',1000);
   RAISE EXCEPTION 'trader can bill';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;

SET ROLE adtech_budget_biller;
DO $$
BEGIN
 IF adtech_budget.accept_billable('roles','c','a','i','e','pub','v1',1000) <> 'posted' THEN
   RAISE EXCEPTION 'biller cannot post';
 END IF;
 IF adtech_budget.accept_billable('roles','c','a','i','e','pub','v1',1000) <> 'posted' THEN
   RAISE EXCEPTION 'biller cannot replay';
 END IF;
 BEGIN
   PERFORM adtech_budget.reserve('roles','c','b','i','USD',1,'v1');
   RAISE EXCEPTION 'biller can reserve';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
   TRUNCATE adtech_budget.journal CASCADE;
   RAISE EXCEPTION 'biller can truncate journal';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
   DELETE FROM adtech_budget.billing_outbox WHERE tenant_id='roles';
   RAISE EXCEPTION 'biller can delete outbox';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;

SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='roles') <> 1 OR
    (SELECT sum(signed_nano::numeric) FROM adtech_budget.ledger_entries WHERE tenant_id='roles') <> 0 THEN
   RAISE EXCEPTION 'auditor cannot reconcile';
 END IF;
 BEGIN
   PERFORM adtech_budget.release('roles','c','a','i');
   RAISE EXCEPTION 'auditor can release';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
   UPDATE adtech_budget.journal SET publisher_id='changed' WHERE tenant_id='roles';
   RAISE EXCEPTION 'auditor can mutate journal';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;

DO $$
DECLARE role_name text; relation_name text;
BEGIN
 FOREACH role_name IN ARRAY ARRAY['adtech_budget_trader','adtech_budget_biller','adtech_budget_auditor'] LOOP
   IF has_schema_privilege(role_name,'adtech_budget','CREATE') OR
      pg_has_role(role_name,'adtech_budget_owner','MEMBER') THEN
      RAISE EXCEPTION 'unsafe role membership or schema create: %',role_name;
   END IF;
   FOREACH relation_name IN ARRAY ARRAY['account','reservation','journal','billing_outbox'] LOOP
     IF has_table_privilege(role_name,'adtech_budget.'||relation_name,'INSERT,UPDATE,DELETE,TRUNCATE,TRIGGER,REFERENCES') THEN
       RAISE EXCEPTION 'unsafe table grants: % %',role_name,relation_name;
     END IF;
   END LOOP;
 END LOOP;
 IF (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='roles' AND campaign_id='c') <> 100 OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='roles' AND campaign_id='c') <> 0 OR
    (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='roles') <> 1 THEN
   RAISE EXCEPTION 'role operations did not preserve budget';
 END IF;
END $$;
