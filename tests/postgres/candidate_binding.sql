\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('candidate','c','USD',1000),('candidate','other','USD',1000);

SET ROLE adtech_budget_trader;
DO $$
BEGIN
 IF adtech_budget.reserve_candidate('candidate','c','a','i','USD',100,'v1','dsp','bid') <> 'reserved' THEN
   RAISE EXCEPTION 'candidate not reserved';
 END IF;
 IF adtech_budget.reserve_candidate('candidate','c','a','i','USD',100,'v1','dsp','bid') <> 'reserved' THEN
   RAISE EXCEPTION 'exact replay failed';
 END IF;
 BEGIN
   PERFORM adtech_budget.reserve_candidate('candidate','c','a','i','USD',100,'v1','dsp','different');
   RAISE EXCEPTION 'different bid replay accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.reserve_candidate('candidate','c','a','i','USD',100,'v1','different','bid');
   RAISE EXCEPTION 'different bidder replay accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN
   PERFORM adtech_budget.reserve_candidate('candidate','other','a','i','USD',100,'v1','dsp','bid');
   RAISE EXCEPTION 'cross campaign replay accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 IF adtech_budget.reserve_candidate('candidate','c','over','i','USD',901,'v1','dsp','bid') <> 'insufficient' THEN
   RAISE EXCEPTION 'over-budget accepted';
 END IF;
 IF adtech_budget.reserve('candidate','c','legacy','i','USD',10,'v1') <> 'reserved' THEN
   RAISE EXCEPTION 'legacy fixture failed';
 END IF;
 BEGIN
   PERFORM adtech_budget.reserve_candidate('candidate','c','legacy','i','USD',10,'v1','dsp','bid');
   RAISE EXCEPTION 'unbound legacy reservation claimed';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 IF adtech_budget.release('candidate','c','a','i') <> 'released' THEN
   RAISE EXCEPTION 'release failed';
 END IF;
 IF adtech_budget.reserve_candidate('candidate','c','a','i','USD',100,'v1','dsp','bid') <> 'released' THEN
   RAISE EXCEPTION 'released replay reopened';
 END IF;
 IF adtech_budget.reserve_candidate('candidate','c','bill','i','USD',123,'v1','dsp','bid') <> 'reserved' THEN
   RAISE EXCEPTION 'bill fixture failed';
 END IF;
 BEGIN
   DELETE FROM adtech_budget.candidate_binding WHERE tenant_id='candidate';
   RAISE EXCEPTION 'trader can mutate binding';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_biller;
DO $$
BEGIN
 IF adtech_budget.accept_billable('candidate','c','bill','i','candidate-event','pub','v1',1000) <> 'posted' THEN
   RAISE EXCEPTION 'billing fixture failed';
 END IF;
 BEGIN
   PERFORM adtech_budget.reserve_candidate('candidate','c','forbidden','i','USD',1,'v1','dsp','bid');
   RAISE EXCEPTION 'biller can reserve candidate';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 IF adtech_budget.reserve_candidate('candidate','c','bill','i','USD',123,'v1','dsp','bid') <> 'consumed' THEN
   RAISE EXCEPTION 'consumed replay reopened';
 END IF;
END $$;
RESET ROLE;
SET ROLE adtech_budget_auditor;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id='candidate') <> 2 OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='candidate' AND campaign_id='c') <> 10 OR
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='candidate' AND campaign_id='c') <> 123 OR
    (SELECT count(*) FROM adtech_budget.reconciliation_violations WHERE tenant_id='candidate') <> 0 THEN
   RAISE EXCEPTION 'candidate invariant violation';
 END IF;
END $$;
RESET ROLE;
