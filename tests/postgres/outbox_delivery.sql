\set ON_ERROR_STOP on
-- Existing policy-billing fixture has exactly one committed LedgerPosted.
SET ROLE adtech_budget_outbox;
DO $$
DECLARE a uuid; b uuid; c uuid; n integer; j jsonb;
BEGIN
 SELECT count(*) INTO n FROM adtech_budget.claim_billing_outbox('policy-billing',1,1);
 IF n<>1 THEN RAISE EXCEPTION 'first claim missing'; END IF;
 -- Existing lease cannot be claimed again while live.
 SELECT count(*) INTO n FROM adtech_budget.claim_billing_outbox('policy-billing',1,1);
 IF n<>0 THEN RAISE EXCEPTION 'duplicate active claim'; END IF;
END $$;
RESET ROLE;
SELECT set_config('test.old_token',claim_token::text,false) FROM adtech_budget.billing_outbox WHERE tenant_id='policy-billing' AND event_id='event';
SELECT pg_sleep(1.1);
SET ROLE adtech_budget_outbox;
DO $$
DECLARE old_token uuid:=current_setting('test.old_token')::uuid;
 new_token uuid; next_token uuid; payload jsonb; n integer;
BEGIN
 SELECT token,event_payload INTO STRICT new_token,payload FROM adtech_budget.claim_billing_outbox('policy-billing',1,30);
 IF new_token=old_token OR payload->>'event_id' IS DISTINCT FROM 'event' OR payload->>'tenant_id' IS DISTINCT FROM 'policy-billing'
 OR payload->>'amount_nano' IS DISTINCT FROM '101' THEN RAISE EXCEPTION 'claim payload or fencing invalid'; END IF;
 IF adtech_budget.ack_billing_outbox('policy-billing','event',old_token) IS DISTINCT FROM false THEN RAISE EXCEPTION 'stale ACK accepted'; END IF;
 IF adtech_budget.retry_billing_outbox('policy-billing','event',old_token,0) IS DISTINCT FROM false THEN RAISE EXCEPTION 'stale retry accepted'; END IF;
 IF adtech_budget.retry_billing_outbox('policy-billing','event',new_token,0) IS DISTINCT FROM true THEN RAISE EXCEPTION 'retry rejected'; END IF;
 SELECT token INTO STRICT next_token FROM adtech_budget.claim_billing_outbox('policy-billing',1,30);
 IF next_token IN (old_token,new_token) THEN RAISE EXCEPTION 'token reused'; END IF;
 IF adtech_budget.ack_billing_outbox('policy-billing','event',new_token) IS DISTINCT FROM false THEN RAISE EXCEPTION 'superseded ACK accepted'; END IF;
 IF adtech_budget.ack_billing_outbox('policy-billing','event',next_token) IS DISTINCT FROM true THEN RAISE EXCEPTION 'ACK rejected'; END IF;
 IF adtech_budget.ack_billing_outbox('policy-billing','event',next_token) IS DISTINCT FROM true THEN RAISE EXCEPTION 'ACK replay rejected'; END IF;
 IF adtech_budget.retry_billing_outbox('policy-billing','event',next_token,0) IS DISTINCT FROM false THEN RAISE EXCEPTION 'acked event reopened'; END IF;
 SELECT count(*) INTO n FROM adtech_budget.claim_billing_outbox('policy-billing',1,30);
 IF n<>0 THEN RAISE EXCEPTION 'acked event claimed'; END IF;
 BEGIN
  UPDATE adtech_budget.billing_outbox SET acked_at=NULL WHERE tenant_id='policy-billing';
  RAISE EXCEPTION 'direct mutation allowed';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 BEGIN
  PERFORM adtech_budget.accept_policy_impression('policy-billing','good','i',gen_random_uuid(),'bad','creative',clock_timestamp(),repeat('a',64));
  RAISE EXCEPTION 'outbox role billed';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
SET ROLE adtech_budget_trader;
DO $$
BEGIN
 BEGIN
  PERFORM adtech_budget.claim_billing_outbox('policy-billing',1,30);
  RAISE EXCEPTION 'trader claimed outbox';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
END $$;
RESET ROLE;
DO $$
BEGIN
 IF (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='policy-billing' AND event_id='event' AND acked_at IS NOT NULL AND attempts=3)<>1
 OR (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='policy-billing')<>1
 OR (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='policy-billing')<>101
 OR (SELECT count(*) FROM adtech_budget.reconciliation_violations)<>0 THEN RAISE EXCEPTION 'outbox financial invariant'; END IF;
END $$;
