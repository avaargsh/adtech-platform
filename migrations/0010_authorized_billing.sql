-- Upgrade after deployed 0009 delivery_policy_binding; never recreate it.
-- The evidence primitive and policy-only privilege cutover commit atomically.
-- Trusted evidence ingestion boundary, NOT proof of an actual impression.
-- The caller must authenticate the source and verify the payload before calling.
-- Strict policy: first acceptance must occur before grant expiration.
BEGIN;
CREATE ROLE adtech_budget_evidence_biller NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_evidence_biller;
CREATE TABLE adtech_budget.impression_evidence (
 tenant_id text NOT NULL,
 event_id text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 128),
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 authorization_id uuid NOT NULL UNIQUE,
 publisher_id text NOT NULL CHECK (length(publisher_id) BETWEEN 1 AND 128),
 fee_bps integer NOT NULL CHECK (fee_bps BETWEEN 0 AND 10000),
 occurred_at timestamptz NOT NULL,
 accepted_at timestamptz NOT NULL,
 payload_sha256 text NOT NULL CHECK (payload_sha256 ~ '^[0-9a-f]{64}$'),
 PRIMARY KEY (tenant_id,event_id),
 UNIQUE (tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,event_id) REFERENCES adtech_budget.journal(tenant_id,event_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id) REFERENCES adtech_budget.delivery_authorization(tenant_id,auction_id,impression_id),
 FOREIGN KEY (authorization_id) REFERENCES adtech_budget.delivery_authorization(authorization_id),
 CHECK (occurred_at<=accepted_at)
);
ALTER TABLE adtech_budget.impression_evidence OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.impression_evidence FROM PUBLIC;
GRANT SELECT ON adtech_budget.impression_evidence TO adtech_budget_auditor;
CREATE TRIGGER impression_evidence_immutable BEFORE UPDATE OR DELETE ON adtech_budget.impression_evidence
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- Upgrade boundary: previous service biller cannot bypass evidence validation.
-- The internal posting primitive remains executable by its owner.
REVOKE EXECUTE ON FUNCTION adtech_budget.accept_billable(text,text,text,text,text,text,text,integer) FROM adtech_budget_biller;

CREATE FUNCTION adtech_budget.accept_verified_impression(
 p_tenant text,p_auction text,p_impression text,p_authorization uuid,
 p_event text,p_publisher text,p_fee_bps integer,p_occurred timestamptz,p_digest text
) RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 g adtech_budget.delivery_authorization%ROWTYPE;
 d adtech_budget.auction_decision%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
 b adtech_budget.candidate_binding%ROWTYPE;
 e adtech_budget.impression_evidence%ROWTYPE;
 now_at timestamptz;
 outcome text;
BEGIN
 IF p_event IS NULL OR length(p_event) NOT BETWEEN 1 AND 128 OR
    p_publisher IS NULL OR length(p_publisher) NOT BETWEEN 1 AND 128 OR
    p_fee_bps IS NULL OR p_fee_bps NOT BETWEEN 0 AND 10000 OR
    p_occurred IS NULL OR NOT isfinite(p_occurred) OR
    p_digest IS NULL OR p_digest !~ '^[0-9a-f]{64}$' THEN
   RAISE EXCEPTION 'invalid impression evidence' USING ERRCODE='23514';
 END IF;
 SELECT * INTO g FROM adtech_budget.delivery_authorization
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing delivery authorization' USING ERRCODE='23514'; END IF;
 IF g.authorization_id IS DISTINCT FROM p_authorization THEN
   RAISE EXCEPTION 'authorization identity conflict' USING ERRCODE='23505';
 END IF;
 SELECT * INTO STRICT d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 PERFORM 1 FROM adtech_budget.account WHERE tenant_id=p_tenant AND campaign_id=d.campaign_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing budget account' USING ERRCODE='23514'; END IF;
 SELECT * INTO r FROM adtech_budget.reservation
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR r.campaign_id IS DISTINCT FROM d.campaign_id OR r.currency IS DISTINCT FROM d.currency OR
    r.contract_version IS DISTINCT FROM d.contract_version OR r.amount_nano IS DISTINCT FROM d.price_micro_cpm THEN
   RAISE EXCEPTION 'reservation identity mismatch' USING ERRCODE='23514';
 END IF;
 SELECT * INTO b FROM adtech_budget.candidate_binding
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR b.bidder_id IS DISTINCT FROM d.bidder_id OR b.bid_id IS DISTINCT FROM d.bid_id OR
    g.config_version IS DISTINCT FROM d.config_version THEN
   RAISE EXCEPTION 'canonical authorization mismatch' USING ERRCODE='23514';
 END IF;
 -- Exact committed replay is allowed even after expiry; no new charge.
 SELECT * INTO e FROM adtech_budget.impression_evidence WHERE tenant_id=p_tenant AND event_id=p_event;
 IF FOUND THEN
   IF e.auction_id IS DISTINCT FROM p_auction OR e.impression_id IS DISTINCT FROM p_impression OR
      e.authorization_id IS DISTINCT FROM p_authorization OR e.publisher_id IS DISTINCT FROM p_publisher OR
      e.fee_bps IS DISTINCT FROM p_fee_bps OR e.occurred_at IS DISTINCT FROM p_occurred OR e.payload_sha256 IS DISTINCT FROM p_digest THEN
     RAISE EXCEPTION 'impression event conflict' USING ERRCODE='23505';
   END IF;
   IF r.state IS DISTINCT FROM 'consumed' THEN RAISE EXCEPTION 'inconsistent posted evidence' USING ERRCODE='23514'; END IF;
   RETURN adtech_budget.accept_billable(p_tenant,d.campaign_id,p_auction,p_impression,p_event,p_publisher,d.contract_version,p_fee_bps);
 END IF;
 PERFORM 1 FROM adtech_budget.impression_evidence WHERE authorization_id=p_authorization;
 IF FOUND THEN RAISE EXCEPTION 'authorization already billed' USING ERRCODE='23505'; END IF;
 now_at:=clock_timestamp();
 IF r.state IS DISTINCT FROM 'reserved' OR now_at>=g.expires_at OR
    p_occurred<g.issued_at OR p_occurred>=g.expires_at OR p_occurred>now_at THEN
   RAISE EXCEPTION 'impression not eligible for billing' USING ERRCODE='23514';
 END IF;
 outcome:=adtech_budget.accept_billable(p_tenant,d.campaign_id,p_auction,p_impression,p_event,p_publisher,d.contract_version,p_fee_bps);
 IF outcome IS DISTINCT FROM 'posted' THEN RAISE EXCEPTION 'unexpected billing outcome' USING ERRCODE='23514'; END IF;
 INSERT INTO adtech_budget.impression_evidence
 (tenant_id,event_id,auction_id,impression_id,authorization_id,publisher_id,fee_bps,occurred_at,accepted_at,payload_sha256)
 VALUES(p_tenant,p_event,p_auction,p_impression,p_authorization,p_publisher,p_fee_bps,p_occurred,now_at,p_digest);
 RETURN outcome;
END $$;
ALTER FUNCTION adtech_budget.accept_verified_impression(text,text,text,uuid,text,text,integer,timestamptz,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.accept_verified_impression(text,text,text,uuid,text,text,integer,timestamptz,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.accept_verified_impression(text,text,text,uuid,text,text,integer,timestamptz,text) TO adtech_budget_evidence_biller;

-- Policy binding and privilege cutover must become visible atomically.
-- Existing raw evidence interface is owner-only; no client publisher/fee.
CREATE FUNCTION adtech_budget.accept_policy_impression(
 p_tenant text,p_auction text,p_impression text,p_authorization uuid,
 p_event text,p_creative text,p_occurred timestamptz,p_digest text
) RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 g adtech_budget.delivery_authorization%ROWTYPE;
 d adtech_budget.auction_decision%ROWTYPE;
 b adtech_budget.delivery_policy_binding%ROWTYPE;
 p adtech_budget.delivery_policy%ROWTYPE;
BEGIN
 SELECT * INTO g FROM adtech_budget.delivery_authorization
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing delivery authorization' USING ERRCODE='23514'; END IF;
 IF g.authorization_id IS DISTINCT FROM p_authorization THEN
   RAISE EXCEPTION 'authorization identity conflict' USING ERRCODE='23505';
 END IF;
 SELECT * INTO d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR d.bidder_id IS NULL OR g.config_version IS DISTINCT FROM d.config_version THEN
   RAISE EXCEPTION 'canonical decision mismatch' USING ERRCODE='23514';
 END IF;
 SELECT * INTO b FROM adtech_budget.delivery_policy_binding WHERE authorization_id=g.authorization_id;
 IF NOT FOUND OR b.tenant_id IS DISTINCT FROM d.tenant_id OR b.config_version IS DISTINCT FROM d.config_version
   OR b.bidder_id IS DISTINCT FROM d.bidder_id OR b.campaign_id IS DISTINCT FROM d.campaign_id
   OR b.contract_version IS DISTINCT FROM d.contract_version THEN
   RAISE EXCEPTION 'grant lacks exact trusted policy binding' USING ERRCODE='23514';
 END IF;
 SELECT * INTO p FROM adtech_budget.delivery_policy WHERE tenant_id=b.tenant_id
 AND config_version=b.config_version AND bidder_id=b.bidder_id AND campaign_id=b.campaign_id
 AND contract_version=b.contract_version;
 IF NOT FOUND OR p.ttl_seconds IS DISTINCT FROM g.ttl_seconds THEN
   RAISE EXCEPTION 'trusted delivery policy mismatch' USING ERRCODE='23514';
 END IF;
 IF p_creative IS DISTINCT FROM p.creative_id THEN
   RAISE EXCEPTION 'creative identity mismatch' USING ERRCODE='23514';
 END IF;
 -- Immutable rows above supply financial attributes. The existing primitive
 -- locks the account and revalidates mutable reservation state and DB-clock
 -- expiry, posts evidence/journal/outbox atomically, and handles exact replay.
 RETURN adtech_budget.accept_verified_impression(p_tenant,p_auction,p_impression,
   p_authorization,p_event,p.publisher_id,p.fee_bps,p_occurred,p_digest);
END $$;
ALTER FUNCTION adtech_budget.accept_policy_impression(text,text,text,uuid,text,text,timestamptz,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.accept_policy_impression(text,text,text,uuid,text,text,timestamptz,text) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION adtech_budget.accept_verified_impression(text,text,text,uuid,text,text,integer,timestamptz,text) FROM adtech_budget_evidence_biller;
GRANT EXECUTE ON FUNCTION adtech_budget.accept_policy_impression(text,text,text,uuid,text,text,timestamptz,text) TO adtech_budget_evidence_biller;
COMMIT;
