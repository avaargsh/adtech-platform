\set ON_ERROR_STOP on
-- Decision creation is independent of funds; the persisted record is canonical.
SET ROLE adtech_budget_trader;
DO $$
DECLARE d adtech_budget.auction_decision;
BEGIN
 SELECT * INTO d FROM adtech_budget.read_auction_decision('decision','a','i','USD',100,'cfg1');
 IF FOUND THEN RAISE EXCEPTION 'missing decision returned'; END IF;
 SELECT * INTO STRICT d FROM adtech_budget.record_auction_decision('decision','a','i','USD',100,'cfg1','dsp-a','bid-a','campaign-a','v1',1234567);
 IF d.bidder_id IS DISTINCT FROM 'dsp-a' OR d.price_micro_cpm IS DISTINCT FROM 1234567::bigint THEN RAISE EXCEPTION 'wrong first decision'; END IF;
 SELECT * INTO STRICT d FROM adtech_budget.record_auction_decision('decision','a','i','USD',100,'cfg1','dsp-b','bid-b','campaign-b','v2',2345678);
 IF d.bidder_id IS DISTINCT FROM 'dsp-a' OR d.bid_id IS DISTINCT FROM 'bid-a' OR d.campaign_id IS DISTINCT FROM 'campaign-a' OR d.contract_version IS DISTINCT FROM 'v1' OR d.price_micro_cpm IS DISTINCT FROM 1234567::bigint THEN
   RAISE EXCEPTION 'canonical candidate overwritten';
 END IF;
 SELECT * INTO STRICT d FROM adtech_budget.read_auction_decision('decision','a','i','USD',100,'cfg1');
 IF d.bid_id IS DISTINCT FROM 'bid-a' THEN RAISE EXCEPTION 'wrong recovered decision'; END IF;
 BEGIN
   PERFORM adtech_budget.read_auction_decision('decision','a','i','USD',101,'cfg1');
   RAISE EXCEPTION 'changed request accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.record_auction_decision('decision','a','i','USD',100,'cfg2','dsp-a','bid-a','campaign-a','v1',1234567);
   RAISE EXCEPTION 'changed config accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.record_auction_decision('decision','a','i','EUR',100,'cfg1','dsp-a','bid-a','campaign-a','v1',1234567);
   RAISE EXCEPTION 'changed currency accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 SELECT * INTO STRICT d FROM adtech_budget.record_auction_decision('decision','no-fill','i','USD',100,'cfg1',NULL,NULL,NULL,NULL,NULL);
 IF d.bid_id IS NOT NULL THEN RAISE EXCEPTION 'no-fill contains bid'; END IF;
 SELECT * INTO STRICT d FROM adtech_budget.record_auction_decision('decision','no-fill','i','USD',100,'cfg1','dsp-a','bid-a','campaign-a','v1',1234567);
 IF d.bid_id IS NOT NULL THEN RAISE EXCEPTION 'no-fill reopened'; END IF;
 BEGIN
   PERFORM adtech_budget.record_auction_decision('decision','invalid','i','USD',100,'cfg1','dsp-a',NULL,'campaign-a','v1',1234567);
   RAISE EXCEPTION 'partial candidate accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.record_auction_decision('decision','below','i','USD',100,'cfg1','dsp-a','bid-a','campaign-a','v1',99);
   RAISE EXCEPTION 'below-floor accepted';
 EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN
   UPDATE adtech_budget.auction_decision SET bid_id='forged' WHERE tenant_id='decision';
   RAISE EXCEPTION 'trader can mutate decision';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_biller;
DO $$
BEGIN
 BEGIN
   PERFORM adtech_budget.read_auction_decision('decision','a','i','USD',100,'cfg1');
   RAISE EXCEPTION 'biller can read decision';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id='decision') <> 2 THEN RAISE EXCEPTION 'unexpected decision count'; END IF;
 IF (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='decision') <> 0 THEN RAISE EXCEPTION 'decision reserved funds'; END IF;
END $$;
RESET ROLE;
