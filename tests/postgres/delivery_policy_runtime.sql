\set ON_ERROR_STOP on
DO $$
DECLARE first_id uuid; replay_id uuid; k text;
BEGIN
 first_id:=adtech_budget.authorize_policy_delivery('policy-test','good','i');
 replay_id:=adtech_budget.authorize_policy_delivery('policy-test','good','i');
 IF first_id IS NULL OR first_id IS DISTINCT FROM replay_id THEN
  RAISE EXCEPTION 'policy grant replay changed';
 END IF;
 FOREACH k IN ARRAY ARRAY['legacy','missing-policy','missing'] LOOP
  BEGIN
   PERFORM adtech_budget.authorize_policy_delivery('policy-test',k,'i');
   RAISE EXCEPTION 'unbound or invalid grant authorized: %',k;
  EXCEPTION WHEN check_violation THEN NULL; END;
 END LOOP;
 BEGIN
  PERFORM adtech_budget.issue_delivery_authorization('policy-test','good','i','cfg',60);
  RAISE EXCEPTION 'delivery can invoke raw grant function';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_billable('policy-test','c','good','i','e','pub','v1',1500);
  RAISE EXCEPTION 'delivery can bill';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  UPDATE adtech_budget.delivery_policy SET fee_bps=0 WHERE tenant_id='policy-test';
  RAISE EXCEPTION 'delivery can mutate policy';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  DELETE FROM adtech_budget.delivery_policy_binding WHERE tenant_id='policy-test';
  RAISE EXCEPTION 'delivery can delete policy binding';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
