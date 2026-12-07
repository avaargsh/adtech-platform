\set ON_ERROR_STOP on
DO $$
DECLARE
 first_id uuid;
 retry_id uuid;
 short_id uuid;
 bad text;
BEGIN
 first_id:=adtech_budget.authorize_delivery('delivery-test','a','i');
 retry_id:=adtech_budget.authorize_delivery('delivery-test','a','i');
 IF first_id IS NULL OR first_id IS DISTINCT FROM retry_id THEN RAISE EXCEPTION 'authorization replay mismatch'; END IF;
 FOREACH bad IN ARRAY ARRAY['wrong','wrong-bid','unbound','no-fill','no-policy','missing'] LOOP
  BEGIN
   PERFORM adtech_budget.authorize_delivery('delivery-test',bad,'i');
   RAISE EXCEPTION 'invalid delivery accepted: %',bad;
  EXCEPTION WHEN check_violation THEN NULL;
  END;
 END LOOP;
 short_id:=adtech_budget.authorize_delivery('delivery-test','short','i');
 IF short_id IS NULL THEN RAISE EXCEPTION 'short authorization missing'; END IF;
 PERFORM pg_sleep(1.1);
 BEGIN
  PERFORM adtech_budget.authorize_delivery('delivery-test','short','i');
  RAISE EXCEPTION 'expired authorization renewed';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_billable('delivery-test','c','a','i','event','pub','v1',1000);
  RAISE EXCEPTION 'delivery role can bill';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.reserve('delivery-test','c','other','i','USD',1,'v1');
  RAISE EXCEPTION 'delivery role can reserve';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  DELETE FROM adtech_budget.delivery_authorization WHERE tenant_id='delivery-test';
  RAISE EXCEPTION 'delivery role can delete authorization';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  UPDATE adtech_budget.delivery_policy SET fee_bps=0 WHERE tenant_id='delivery-test';
  RAISE EXCEPTION 'delivery role can change policy';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
