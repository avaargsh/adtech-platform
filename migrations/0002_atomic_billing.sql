-- Fixed three-leg journal for a prepaid CPM impression, not a general ledger.
BEGIN;
ALTER TABLE adtech_budget.reservation DROP CONSTRAINT reservation_state_check;
ALTER TABLE adtech_budget.reservation ADD CONSTRAINT reservation_state_check CHECK (state IN ('reserved','released','consumed'));
CREATE TABLE adtech_budget.journal (
 tenant_id text NOT NULL,
 event_id text NOT NULL CHECK (event_id <> ''),
 campaign_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 publisher_id text NOT NULL CHECK (publisher_id <> ''),
 contract_version text NOT NULL CHECK (contract_version <> ''),
 currency text NOT NULL,
 amount_nano bigint NOT NULL CHECK (amount_nano > 0),
 fee_bps integer NOT NULL CHECK (fee_bps BETWEEN 0 AND 10000),
 fee_nano bigint NOT NULL CHECK (fee_nano >= 0 AND fee_nano <= amount_nano),
 publisher_nano bigint NOT NULL CHECK (publisher_nano = amount_nano-fee_nano),
 PRIMARY KEY (tenant_id,event_id),
 UNIQUE (tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id) REFERENCES adtech_budget.reservation(tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,campaign_id,currency) REFERENCES adtech_budget.account(tenant_id,campaign_id,currency)
);
CREATE VIEW adtech_budget.ledger_entries AS
 SELECT tenant_id,event_id,currency,'advertiser_prepaid'::text AS account,campaign_id AS party_id,-amount_nano AS signed_nano FROM adtech_budget.journal
 UNION ALL SELECT tenant_id,event_id,currency,'publisher_payable',publisher_id,publisher_nano FROM adtech_budget.journal
 UNION ALL SELECT tenant_id,event_id,currency,'platform_fee','platform',fee_nano FROM adtech_budget.journal;
CREATE TABLE adtech_budget.billing_outbox (
 tenant_id text NOT NULL,
 event_id text NOT NULL,
 event_type text NOT NULL DEFAULT 'LedgerPosted' CHECK (event_type='LedgerPosted'),
 PRIMARY KEY (tenant_id,event_id),
 FOREIGN KEY (tenant_id,event_id) REFERENCES adtech_budget.journal(tenant_id,event_id)
);
CREATE FUNCTION adtech_budget.reject_journal_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'journal is append-only' USING ERRCODE='23514';
END $$;
CREATE TRIGGER journal_immutable BEFORE UPDATE OR DELETE ON adtech_budget.journal
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

CREATE OR REPLACE FUNCTION adtech_budget.release(
 p_tenant text,p_campaign text,p_auction text,p_impression text
) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
 a adtech_budget.account%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
BEGIN
 SELECT * INTO STRICT a FROM adtech_budget.account WHERE tenant_id=p_tenant AND campaign_id=p_campaign FOR UPDATE;
 SELECT * INTO STRICT r FROM adtech_budget.reservation WHERE tenant_id=p_tenant AND campaign_id=p_campaign
 AND auction_id=p_auction AND impression_id=p_impression;
 IF r.state='released' THEN RETURN 'released'; END IF;
 IF r.state<>'reserved' OR r.amount_nano>a.reserved_nano THEN
   RAISE EXCEPTION 'reservation not releasable' USING ERRCODE='23514';
 END IF;
 UPDATE adtech_budget.reservation SET state='released' WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 UPDATE adtech_budget.account SET reserved_nano=reserved_nano-r.amount_nano WHERE tenant_id=p_tenant AND campaign_id=p_campaign;
 RETURN 'released';
END $$;

-- Trusted upstream must validate billable evidence, publisher and contract fee.
-- No public endpoint or authorization is implied by this database function.
CREATE FUNCTION adtech_budget.accept_billable(
 p_tenant text,p_campaign text,p_auction text,p_impression text,
 p_event text,p_publisher text,p_contract text,p_fee_bps integer
) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
 a adtech_budget.account%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
 j adtech_budget.journal%ROWTYPE;
 fee bigint;
BEGIN
 IF p_event IS NULL OR p_event='' OR p_publisher IS NULL OR p_publisher=''
 OR p_contract IS NULL OR p_contract='' OR p_fee_bps IS NULL OR p_fee_bps NOT BETWEEN 0 AND 10000 THEN
   RAISE EXCEPTION 'invalid billing input' USING ERRCODE='23514';
 END IF;
 SELECT * INTO STRICT a FROM adtech_budget.account WHERE tenant_id=p_tenant AND campaign_id=p_campaign FOR UPDATE;
 SELECT * INTO STRICT r FROM adtech_budget.reservation WHERE tenant_id=p_tenant AND campaign_id=p_campaign
 AND auction_id=p_auction AND impression_id=p_impression;
 SELECT * INTO j FROM adtech_budget.journal WHERE tenant_id=p_tenant AND event_id=p_event;
 IF FOUND THEN
   IF j.campaign_id<>p_campaign OR j.auction_id<>p_auction OR j.impression_id<>p_impression OR
     j.publisher_id<>p_publisher OR j.contract_version<>p_contract OR j.fee_bps<>p_fee_bps THEN
     RAISE EXCEPTION 'billing event conflict' USING ERRCODE='23505';
   END IF;
   IF r.state<>'consumed' THEN RAISE EXCEPTION 'inconsistent journal' USING ERRCODE='23514'; END IF;
   RETURN 'posted';
 END IF;
 IF r.state<>'reserved' OR r.contract_version<>p_contract OR r.amount_nano>a.reserved_nano THEN
   RAISE EXCEPTION 'reservation not billable' USING ERRCODE='23514';
 END IF;
 -- Numeric intermediate avoids bigint multiplication overflow. Floor fee;
 -- publisher gets remainder, preserving the exact internal nano-unit total.
 fee := floor(r.amount_nano::numeric*p_fee_bps/10000)::bigint;
 INSERT INTO adtech_budget.journal(tenant_id,event_id,campaign_id,auction_id,impression_id,publisher_id,contract_version,currency,amount_nano,fee_bps,fee_nano,publisher_nano)
 VALUES(p_tenant,p_event,p_campaign,p_auction,p_impression,p_publisher,p_contract,r.currency,r.amount_nano,p_fee_bps,fee,r.amount_nano-fee);
 UPDATE adtech_budget.reservation SET state='consumed' WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 UPDATE adtech_budget.account SET reserved_nano=reserved_nano-r.amount_nano,consumed_nano=consumed_nano+r.amount_nano
 WHERE tenant_id=p_tenant AND campaign_id=p_campaign;
 INSERT INTO adtech_budget.billing_outbox(tenant_id,event_id) VALUES(p_tenant,p_event);
 RETURN 'posted';
END $$;
COMMIT;
