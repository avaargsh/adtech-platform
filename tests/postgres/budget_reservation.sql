\set ON_ERROR_STOP on
INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
VALUES ('t','c','USD',100),('t','other','USD',100),('other','c','USD',100),('race','c','USD',100);
DO $$
BEGIN
  IF adtech_budget.reserve('t','c','a','i','USD',80,'v1') <> 'reserved' THEN RAISE EXCEPTION 'reserve failed'; END IF;
  IF adtech_budget.reserve('t','c','a','i','USD',80,'v1') <> 'reserved' THEN RAISE EXCEPTION 'retry failed'; END IF;
  IF adtech_budget.reserve('t','c','a2','i','USD',21,'v1') <> 'insufficient' THEN RAISE EXCEPTION 'over budget'; END IF;
  BEGIN
    PERFORM adtech_budget.reserve('t','c','a','i','USD',79,'v1');
    RAISE EXCEPTION 'conflict accepted';
  EXCEPTION WHEN unique_violation THEN NULL;
  END;
  BEGIN
    PERFORM adtech_budget.reserve('t','other','a','i','USD',80,'v1');
    RAISE EXCEPTION 'cross campaign conflict accepted';
  EXCEPTION WHEN unique_violation THEN NULL;
  END;
  BEGIN
    PERFORM adtech_budget.reserve('t','c','a3','i','EUR',1,'v1');
    RAISE EXCEPTION 'wrong currency accepted';
  EXCEPTION WHEN check_violation THEN NULL;
  END;
  IF (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='t' AND campaign_id='c') <> 80 THEN RAISE EXCEPTION 'duplicate debit'; END IF;
  IF adtech_budget.reserve('other','c','a','i','USD',100,'v1') <> 'reserved' THEN RAISE EXCEPTION 'tenant key collision'; END IF;
  IF adtech_budget.release('t','c','a','i') <> 'released' OR adtech_budget.release('t','c','a','i') <> 'released' THEN RAISE EXCEPTION 'release retry failed'; END IF;
  IF adtech_budget.reserve('t','c','a','i','USD',80,'v1') <> 'released' THEN RAISE EXCEPTION 'resurrection'; END IF;
  IF (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='t' AND campaign_id='c') <> 0 THEN RAISE EXCEPTION 'release mismatch'; END IF;
END $$;
BEGIN;
SELECT adtech_budget.reserve('t','c','rollback','i','USD',90,'v1');
ROLLBACK;
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM adtech_budget.reservation WHERE tenant_id='t' AND auction_id='rollback') OR
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='t' AND campaign_id='c') <> 0 THEN
    RAISE EXCEPTION 'rollback leaked';
  END IF;
END $$;
