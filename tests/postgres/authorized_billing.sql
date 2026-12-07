\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('evidence','c','USD',1000);
SET ROLE adtech_budget_trader;
DO $$
DECLARE k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['valid','expired','unissued','released','other'] LOOP
   PERFORM adtech_budget.record_auction_decision('evidence',k,'i','USD',1,'cfg1','dsp','bid','c','v1',100);
   IF adtech_budget.reserve_candidate('evidence','c',k,'i','USD',100,'v1','dsp','bid') IS DISTINCT FROM 'reserved' THEN
     RAISE EXCEPTION 'fixture reserve failed';
   END IF;
   IF k <> 'unissued' THEN
     PERFORM adtech_budget.issue_delivery_authorization('evidence',k,'i','cfg1',CASE WHEN k IN ('expired','valid') THEN 5 ELSE 300 END);
   END IF;
 END LOOP;
 PERFORM adtech_budget.release('evidence','c','released','i');
END $$;
RESET ROLE;
SELECT set_config('test.valid_id',authorization_id::text,false),set_config('test.valid_time',issued_at::text,false)
 FROM adtech_budget.delivery_authorization WHERE tenant_id='evidence' AND auction_id='valid';
SELECT set_config('test.other_id',authorization_id::text,false)
 FROM adtech_budget.delivery_authorization WHERE tenant_id='evidence' AND auction_id='other';
SELECT set_config('test.expired_id',authorization_id::text,false),set_config('test.expired_time',issued_at::text,false)
 FROM adtech_budget.delivery_authorization WHERE tenant_id='evidence' AND auction_id='expired';
SELECT set_config('test.released_id',authorization_id::text,false),set_config('test.released_time',issued_at::text,false)
 FROM adtech_budget.delivery_authorization WHERE tenant_id='evidence' AND auction_id='released';
SET ROLE adtech_budget_evidence_biller;
DO $$
DECLARE id uuid:=current_setting('test.valid_id')::uuid; t timestamptz:=current_setting('test.valid_time')::timestamptz; h text:=repeat('a',64);
BEGIN
 IF adtech_budget.accept_verified_impression('evidence','valid','i',id,'ev','pub',1000,t,h) IS DISTINCT FROM 'posted' THEN RAISE EXCEPTION 'valid evidence not posted'; END IF;
 IF adtech_budget.accept_verified_impression('evidence','valid','i',id,'ev','pub',1000,t,h) IS DISTINCT FROM 'posted' THEN RAISE EXCEPTION 'exact replay failed'; END IF;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','valid','i',id,'ev','pub',1000,t,repeat('b',64));
   RAISE EXCEPTION 'changed digest accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','other','i',current_setting('test.other_id')::uuid,'ev','pub',1000,t,h);
   RAISE EXCEPTION 'cross grant event reused';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','valid','i',id,'ev2','pub',1000,t,h);
   RAISE EXCEPTION 'second event accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','unissued','i',gen_random_uuid(),'missing','pub',1000,t,h);
   RAISE EXCEPTION 'missing authorization accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','released','i',current_setting('test.released_id')::uuid,'released','pub',1000,current_setting('test.released_time')::timestamptz,h);
   RAISE EXCEPTION 'released funds billed';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','other','i',id,'wrong','pub',1000,t,h);
   RAISE EXCEPTION 'wrong grant accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','other','i',current_setting('test.other_id')::uuid,'bad','pub',1000,clock_timestamp()+interval '1 hour',h);
   RAISE EXCEPTION 'future event accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','other','i',current_setting('test.other_id')::uuid,'bad','pub',1000,clock_timestamp(),'not-a-digest');
   RAISE EXCEPTION 'invalid digest accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.accept_billable('evidence','c','other','i','bypass','pub','v1',1000);
   RAISE EXCEPTION 'legacy bypass accepted';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
   DELETE FROM adtech_budget.impression_evidence WHERE tenant_id='evidence';
   RAISE EXCEPTION 'evidence mutation accepted';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SELECT pg_sleep(5.1);
SET ROLE adtech_budget_evidence_biller;
DO $$
BEGIN
 IF adtech_budget.accept_verified_impression('evidence','valid','i',current_setting('test.valid_id')::uuid,'ev','pub',1000,current_setting('test.valid_time')::timestamptz,repeat('a',64)) IS DISTINCT FROM 'posted' THEN RAISE EXCEPTION 'posted replay after expiry failed'; END IF;
 BEGIN
   PERFORM adtech_budget.accept_verified_impression('evidence','expired','i',current_setting('test.expired_id')::uuid,'expired','pub',1000,current_setting('test.expired_time')::timestamptz,repeat('a',64));
   RAISE EXCEPTION 'expired authorization billed';
 EXCEPTION WHEN check_violation THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_biller;
DO $$
BEGIN
 BEGIN
   PERFORM adtech_budget.accept_billable('evidence','c','other','i','bypass','pub','v1',1000);
   RAISE EXCEPTION 'old biller bypass accepted';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.impression_evidence WHERE tenant_id='evidence')<>1 OR
    (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='evidence')<>1 OR
    (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='evidence')<>1 OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='evidence')<>300 OR
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='evidence')<>100 OR
    (SELECT count(*) FROM adtech_budget.reconciliation_violations WHERE tenant_id='evidence')<>0 THEN
   RAISE EXCEPTION 'evidence financial invariant violation';
 END IF;
END $$;
RESET ROLE;
