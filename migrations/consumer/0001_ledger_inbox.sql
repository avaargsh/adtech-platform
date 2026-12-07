-- Independent downstream database migration. Not part of the source
-- adtech_budget migration sequence; no source journal or account access.
BEGIN;
CREATE ROLE adtech_inbox_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_inbox_consumer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE SCHEMA adtech_inbox AUTHORIZATION adtech_inbox_owner;
REVOKE ALL ON SCHEMA adtech_inbox FROM PUBLIC;
CREATE TABLE adtech_inbox.ledger_receipt (
 tenant_id text NOT NULL,
 event_id text NOT NULL,
 payload jsonb NOT NULL,
 accepted_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,event_id)
);
ALTER TABLE adtech_inbox.ledger_receipt OWNER TO adtech_inbox_owner;
REVOKE ALL ON adtech_inbox.ledger_receipt FROM PUBLIC;
CREATE FUNCTION adtech_inbox.reject_receipt_mutation()
 RETURNS trigger LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 RAISE EXCEPTION 'receipt is append-only' USING ERRCODE='23514';
END $$;
ALTER FUNCTION adtech_inbox.reject_receipt_mutation() OWNER TO adtech_inbox_owner;
REVOKE ALL ON FUNCTION adtech_inbox.reject_receipt_mutation() FROM PUBLIC;
CREATE TRIGGER receipt_immutable BEFORE UPDATE OR DELETE ON adtech_inbox.ledger_receipt
 FOR EACH ROW EXECUTE FUNCTION adtech_inbox.reject_receipt_mutation();

CREATE FUNCTION adtech_inbox.accept_ledger_posted(p_tenant text,p_event text,p_payload jsonb)
 RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE existing jsonb; k text; amount numeric; fee numeric; publisher numeric; bps numeric;
BEGIN
 IF p_tenant IS NULL OR length(p_tenant) NOT BETWEEN 1 AND 128
 OR p_event IS NULL OR length(p_event) NOT BETWEEN 1 AND 128
 OR jsonb_typeof(p_payload) IS DISTINCT FROM 'object'
 OR p_payload->>'tenant_id' IS DISTINCT FROM p_tenant
 OR p_payload->>'event_id' IS DISTINCT FROM p_event
 OR p_payload->>'event_type' IS DISTINCT FROM 'LedgerPosted' THEN
  RAISE EXCEPTION 'invalid receipt identity' USING ERRCODE='23514';
 END IF;
 IF (SELECT count(*) FROM jsonb_object_keys(p_payload))<>13 THEN
  RAISE EXCEPTION 'invalid receipt fields' USING ERRCODE='23514';
 END IF;
 FOREACH k IN ARRAY ARRAY['tenant_id','event_id','event_type','campaign_id','auction_id','impression_id','publisher_id','contract_version','currency'] LOOP
  IF jsonb_typeof(p_payload->k) IS DISTINCT FROM 'string' OR length(p_payload->>k) NOT BETWEEN 1 AND 128 THEN
   RAISE EXCEPTION 'invalid receipt text field' USING ERRCODE='23514';
  END IF;
 END LOOP;
 FOREACH k IN ARRAY ARRAY['amount_nano','fee_nano','publisher_nano'] LOOP
  IF jsonb_typeof(p_payload->k) IS DISTINCT FROM 'string' OR (p_payload->>k) !~ '^(0|[1-9][0-9]{0,18})$' THEN
   RAISE EXCEPTION 'invalid receipt amount' USING ERRCODE='23514';
  END IF;
 END LOOP;
 IF jsonb_typeof(p_payload->'fee_bps') IS DISTINCT FROM 'number' OR (p_payload->>'fee_bps') !~ '^(0|[1-9][0-9]{0,4})$' THEN
  RAISE EXCEPTION 'invalid receipt fee rate' USING ERRCODE='23514';
 END IF;
 amount:=(p_payload->>'amount_nano')::numeric;
 fee:=(p_payload->>'fee_nano')::numeric;
 publisher:=(p_payload->>'publisher_nano')::numeric;
 bps:=(p_payload->>'fee_bps')::numeric;
 IF amount<=0 OR amount>9223372036854775807 OR bps>10000 OR fee<>floor(amount*bps/10000) OR publisher<>amount-fee THEN
  RAISE EXCEPTION 'invalid receipt conservation' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_inbox.ledger_receipt(tenant_id,event_id,payload)
 VALUES(p_tenant,p_event,p_payload) ON CONFLICT(tenant_id,event_id) DO NOTHING;
 SELECT payload INTO STRICT existing FROM adtech_inbox.ledger_receipt WHERE tenant_id=p_tenant AND event_id=p_event;
 IF existing IS DISTINCT FROM p_payload THEN RAISE EXCEPTION 'receipt payload conflict' USING ERRCODE='23505'; END IF;
 RETURN 'accepted';
END $$;
ALTER FUNCTION adtech_inbox.accept_ledger_posted(text,text,jsonb) OWNER TO adtech_inbox_owner;
REVOKE ALL ON FUNCTION adtech_inbox.accept_ledger_posted(text,text,jsonb) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_inbox TO adtech_inbox_consumer;
-- Trusted service capability, not tenant-level authorization.
GRANT EXECUTE ON FUNCTION adtech_inbox.accept_ledger_posted(text,text,jsonb) TO adtech_inbox_consumer;
GRANT SELECT ON adtech_inbox.ledger_receipt TO adtech_inbox_consumer;
COMMIT;
