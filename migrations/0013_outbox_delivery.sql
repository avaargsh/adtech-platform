-- Delivery state is mutable; journal and event identity remain authoritative.
-- Existing rows become eligible at migration time, not a fabricated creation time.
-- A claim is a lease, not a proof of external delivery.
BEGIN;
CREATE ROLE adtech_budget_outbox NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
ALTER TABLE adtech_budget.billing_outbox
 ADD COLUMN available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 ADD COLUMN claim_token uuid,
 ADD COLUMN lease_until timestamptz,
 ADD COLUMN attempts bigint NOT NULL DEFAULT 0 CHECK(attempts>=0),
 ADD COLUMN acked_at timestamptz,
 ADD CONSTRAINT outbox_delivery_state CHECK (
   (acked_at IS NULL AND ((claim_token IS NULL AND lease_until IS NULL)
      OR (claim_token IS NOT NULL AND lease_until IS NOT NULL)))
   OR (acked_at IS NOT NULL AND claim_token IS NOT NULL AND lease_until IS NULL)
 );
CREATE INDEX billing_outbox_ready_idx ON adtech_budget.billing_outbox(tenant_id,available_at,event_id) WHERE acked_at IS NULL;

CREATE FUNCTION adtech_budget.claim_billing_outbox(p_tenant text,p_limit integer,p_lease_seconds integer)
 RETURNS TABLE(tenant_id text,event_id text,token uuid,deadline timestamptz,attempt bigint,event_payload jsonb)
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF p_tenant IS NULL OR length(p_tenant) NOT BETWEEN 1 AND 128
 OR p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100
 OR p_lease_seconds IS NULL OR p_lease_seconds NOT BETWEEN 1 AND 300 THEN
  RAISE EXCEPTION 'invalid outbox claim' USING ERRCODE='23514';
 END IF;
 RETURN QUERY
 WITH picked AS (
  SELECT o.tenant_id,o.event_id FROM adtech_budget.billing_outbox o
  WHERE o.tenant_id=p_tenant AND o.acked_at IS NULL
  AND o.available_at<=clock_timestamp() AND (o.lease_until IS NULL OR o.lease_until<=clock_timestamp())
  ORDER BY o.available_at,o.event_id LIMIT p_limit FOR UPDATE SKIP LOCKED
 ), claimed AS (
  UPDATE adtech_budget.billing_outbox o
  SET claim_token=gen_random_uuid(),lease_until=clock_timestamp()+make_interval(secs=>p_lease_seconds),
      attempts=o.attempts+1
  FROM picked p WHERE (o.tenant_id,o.event_id)=(p.tenant_id,p.event_id)
  RETURNING o.tenant_id,o.event_id,o.claim_token,o.lease_until,o.attempts,o.event_type
 )
 SELECT c.tenant_id,c.event_id,c.claim_token,c.lease_until,c.attempts,
  jsonb_build_object('tenant_id',c.tenant_id,'event_id',c.event_id,'event_type',c.event_type,
   'campaign_id',j.campaign_id,'auction_id',j.auction_id,'impression_id',j.impression_id,
   'publisher_id',j.publisher_id,'contract_version',j.contract_version,'currency',j.currency,
   'amount_nano',j.amount_nano::text,'fee_bps',j.fee_bps,'fee_nano',j.fee_nano::text,'publisher_nano',j.publisher_nano::text)
 FROM claimed c JOIN adtech_budget.journal j ON (c.tenant_id,c.event_id)=(j.tenant_id,j.event_id);
END $$;

-- Check authority after acquiring the row lock. ACK replay is valid only
-- for the exact winning token. Never acknowledge an expired live claim.
CREATE FUNCTION adtech_budget.ack_billing_outbox(p_tenant text,p_event text,p_token uuid)
 RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE o adtech_budget.billing_outbox%ROWTYPE;
BEGIN
 IF p_token IS NULL THEN RETURN false; END IF;
 SELECT * INTO o FROM adtech_budget.billing_outbox WHERE tenant_id=p_tenant AND event_id=p_event FOR UPDATE;
 IF NOT FOUND OR o.claim_token IS DISTINCT FROM p_token THEN RETURN false; END IF;
 IF o.acked_at IS NOT NULL THEN RETURN true; END IF;
 IF o.lease_until IS NULL OR o.lease_until<=clock_timestamp() THEN RETURN false; END IF;
 UPDATE adtech_budget.billing_outbox SET acked_at=clock_timestamp(),lease_until=NULL
 WHERE tenant_id=p_tenant AND event_id=p_event;
 RETURN true;
END $$;

CREATE FUNCTION adtech_budget.retry_billing_outbox(p_tenant text,p_event text,p_token uuid,p_delay_seconds integer)
 RETURNS boolean LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE o adtech_budget.billing_outbox%ROWTYPE;
BEGIN
 IF p_delay_seconds IS NULL OR p_delay_seconds NOT BETWEEN 0 AND 3600 THEN
  RAISE EXCEPTION 'invalid outbox retry delay' USING ERRCODE='23514';
 END IF;
 IF p_token IS NULL THEN RETURN false; END IF;
 SELECT * INTO o FROM adtech_budget.billing_outbox WHERE tenant_id=p_tenant AND event_id=p_event FOR UPDATE;
 IF NOT FOUND OR o.claim_token IS DISTINCT FROM p_token OR o.acked_at IS NOT NULL
 OR o.lease_until IS NULL OR o.lease_until<=clock_timestamp() THEN RETURN false; END IF;
 UPDATE adtech_budget.billing_outbox SET claim_token=NULL,lease_until=NULL,
  available_at=clock_timestamp()+make_interval(secs=>p_delay_seconds)
 WHERE tenant_id=p_tenant AND event_id=p_event;
 RETURN true;
END $$;
ALTER FUNCTION adtech_budget.claim_billing_outbox(text,integer,integer) OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.ack_billing_outbox(text,text,uuid) OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.retry_billing_outbox(text,text,uuid,integer) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_billing_outbox(text,integer,integer),adtech_budget.ack_billing_outbox(text,text,uuid),adtech_budget.retry_billing_outbox(text,text,uuid,integer) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_outbox;
GRANT EXECUTE ON FUNCTION adtech_budget.claim_billing_outbox(text,integer,integer),adtech_budget.ack_billing_outbox(text,text,uuid),adtech_budget.retry_billing_outbox(text,text,uuid,integer) TO adtech_budget_outbox;
COMMIT;
