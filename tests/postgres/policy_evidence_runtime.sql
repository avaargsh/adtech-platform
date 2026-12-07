\set ON_ERROR_STOP on
SELECT set_config('test.good_id',:'good_id',false),set_config('test.good_time',:'good_time',false),
 set_config('test.unbound_id',:'unbound_id',false),set_config('test.unbound_time',:'unbound_time',false),
 set_config('test.released_id',:'released_id',false),set_config('test.released_time',:'released_time',false);
DO $$
DECLARE id uuid:=current_setting('test.good_id')::uuid;
 ts timestamptz:=current_setting('test.good_time')::timestamptz;
 h text:=repeat('c',64);
BEGIN
 BEGIN
  PERFORM adtech_budget.accept_verified_impression('policy-billing','good','i',id,'bypass','forged-publisher',9999,ts,h);
  RAISE EXCEPTION 'raw evidence bypass accepted';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_billable('policy-billing','c','good','i','bypass','forged-publisher','v1',9999);
  RAISE EXCEPTION 'raw billing bypass accepted';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','unbound','i',current_setting('test.unbound_id')::uuid,'unbound','creative',current_setting('test.unbound_time')::timestamptz,h);
  RAISE EXCEPTION 'unbound evidence accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','released','i',current_setting('test.released_id')::uuid,'released','creative',current_setting('test.released_time')::timestamptz,h);
  RAISE EXCEPTION 'released evidence accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','good','i',current_setting('test.unbound_id')::uuid,'wrong','creative',ts,h);
  RAISE EXCEPTION 'cross authorization accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','good','i',id,'wrong-creative','forged-creative',ts,h);
  RAISE EXCEPTION 'wrong creative accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 IF adtech_budget.accept_policy_impression('policy-billing','good','i',id,'event','creative',ts,h) IS DISTINCT FROM 'posted' THEN RAISE EXCEPTION 'policy billing failed'; END IF;
 IF adtech_budget.accept_policy_impression('policy-billing','good','i',id,'event','creative',ts,h) IS DISTINCT FROM 'posted' THEN RAISE EXCEPTION 'policy billing replay failed'; END IF;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','good','i',id,'event','creative',ts,repeat('d',64));
  RAISE EXCEPTION 'digest conflict accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','good','i',id,'second','creative',ts,h);
  RAISE EXCEPTION 'second event accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
END $$;
