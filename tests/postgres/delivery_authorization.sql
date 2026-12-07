\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('delivery','c','USD',1000);
SET ROLE adtech_budget_trader;
DO $$
DECLARE a adtech_budget.delivery_authorization; replay adtech_budget.delivery_authorization; k text;
BEGIN
 FOREACH k IN ARRAY ARRAY['active','released','consumed','expires','mismatch','missing-reservation'] LOOP
   PERFORM adtech_budget.record_auction_decision('delivery',k,'i','USD',1,'cfg1','dsp','bid','c','v1',100);
   IF k <> 'missing-reservation' THEN
     IF adtech_budget.reserve_candidate('delivery','c',k,'i','USD',100,'v1','dsp',CASE WHEN k='mismatch' THEN 'wrong' ELSE 'bid' END) IS DISTINCT FROM 'reserved' THEN
       RAISE EXCEPTION 'fixture reservation failed';
     END IF;
   END IF;
 END LOOP;
 PERFORM adtech_budget.record_auction_decision('delivery','no-fill','i','USD',1,'cfg1',NULL,NULL,NULL,NULL,NULL);
 SELECT * INTO STRICT a FROM adtech_budget.issue_delivery_authorization('delivery','active','i','cfg1',60);
 SELECT * INTO STRICT replay FROM adtech_budget.issue_delivery_authorization('delivery','active','i','cfg1',60);
 IF a.authorization_id IS DISTINCT FROM replay.authorization_id OR a.expires_at IS DISTINCT FROM replay.expires_at OR a.expires_at-a.issued_at <> interval '60 seconds' THEN
   RAISE EXCEPTION 'authorization replay changed';
 END IF;
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','active','i','cfg1',120);
   RAISE EXCEPTION 'ttl extension accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','active','i','cfg2',60);
   RAISE EXCEPTION 'config mismatch accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 FOREACH k IN ARRAY ARRAY['mismatch','missing-reservation','no-fill','missing-decision'] LOOP
   BEGIN
     PERFORM adtech_budget.issue_delivery_authorization('delivery',k,'i','cfg1',60);
     RAISE EXCEPTION 'ineligible decision authorized: %',k;
   EXCEPTION WHEN check_violation THEN NULL; END;
 END LOOP;
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','active','i','cfg1',0);
   RAISE EXCEPTION 'invalid ttl accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 PERFORM adtech_budget.issue_delivery_authorization('delivery','released','i','cfg1',60);
 PERFORM adtech_budget.release('delivery','c','released','i');
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','released','i','cfg1',60);
   RAISE EXCEPTION 'released reservation authorized';
 EXCEPTION WHEN check_violation THEN NULL; END;
 PERFORM adtech_budget.issue_delivery_authorization('delivery','consumed','i','cfg1',60);
 PERFORM adtech_budget.issue_delivery_authorization('delivery','expires','i','cfg1',1);
 PERFORM pg_sleep(1.1);
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','expires','i','cfg1',1);
   RAISE EXCEPTION 'expired authorization reopened';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   UPDATE adtech_budget.delivery_authorization SET expires_at=clock_timestamp() WHERE tenant_id='delivery';
   RAISE EXCEPTION 'trader can mutate authorization';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_biller;
DO $$
BEGIN
 IF adtech_budget.accept_billable('delivery','c','consumed','i','delivery-event','pub','v1',1000) IS DISTINCT FROM 'posted' THEN
   RAISE EXCEPTION 'legacy billing fixture failed';
 END IF;
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','active','i','cfg1',60);
   RAISE EXCEPTION 'biller can issue authorization';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 BEGIN
   PERFORM adtech_budget.issue_delivery_authorization('delivery','consumed','i','cfg1',60);
   RAISE EXCEPTION 'consumed reservation authorized';
 EXCEPTION WHEN check_violation THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id='delivery') <> 4 OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='delivery') <> 300 OR
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='delivery') <> 100 OR
    (SELECT count(*) FROM adtech_budget.reconciliation_violations WHERE tenant_id='delivery') <> 0 THEN
   RAISE EXCEPTION 'authorization changed financial invariants';
 END IF;
END $$;
RESET ROLE;
