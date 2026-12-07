-- Single authorization schema from 0007; reuse existing issuance and reclaim.
-- Policy-bound grants are the only eligible input for future evidence billing.
-- Existing unbound historical grants are NOT promoted.
BEGIN;
CREATE ROLE adtech_budget_delivery NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_budget.delivery_policy (
 tenant_id text NOT NULL CHECK (length(tenant_id) BETWEEN 1 AND 128),
 config_version text NOT NULL CHECK (length(config_version) BETWEEN 1 AND 128),
 bidder_id text NOT NULL CHECK (length(bidder_id) BETWEEN 1 AND 128),
 campaign_id text NOT NULL CHECK (length(campaign_id) BETWEEN 1 AND 128),
 contract_version text NOT NULL CHECK (length(contract_version) BETWEEN 1 AND 128),
 publisher_id text NOT NULL CHECK (length(publisher_id) BETWEEN 1 AND 128),
 creative_id text NOT NULL CHECK (length(creative_id) BETWEEN 1 AND 128),
 fee_bps integer NOT NULL CHECK (fee_bps BETWEEN 0 AND 10000),
 ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 300),
 PRIMARY KEY (tenant_id,config_version,bidder_id,campaign_id,contract_version)
);
ALTER TABLE adtech_budget.delivery_authorization ADD UNIQUE (tenant_id,authorization_id);
CREATE TABLE adtech_budget.delivery_policy_binding (
 authorization_id uuid PRIMARY KEY,
 tenant_id text NOT NULL,
 config_version text NOT NULL,
 bidder_id text NOT NULL,
 campaign_id text NOT NULL,
 contract_version text NOT NULL,
 FOREIGN KEY (tenant_id,authorization_id)
   REFERENCES adtech_budget.delivery_authorization(tenant_id,authorization_id),
 FOREIGN KEY (tenant_id,config_version,bidder_id,campaign_id,contract_version)
   REFERENCES adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version)
);
ALTER TABLE adtech_budget.delivery_policy OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.delivery_policy_binding OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.delivery_policy,adtech_budget.delivery_policy_binding FROM PUBLIC;
GRANT SELECT ON adtech_budget.delivery_policy,adtech_budget.delivery_policy_binding TO adtech_budget_auditor;
CREATE TRIGGER delivery_policy_immutable BEFORE UPDATE OR DELETE ON adtech_budget.delivery_policy
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();
CREATE TRIGGER delivery_policy_binding_immutable BEFORE UPDATE OR DELETE ON adtech_budget.delivery_policy_binding
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

CREATE FUNCTION adtech_budget.authorize_policy_delivery(p_tenant text,p_auction text,p_impression text)
 RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 d adtech_budget.auction_decision%ROWTYPE;
 p adtech_budget.delivery_policy%ROWTYPE;
 g adtech_budget.delivery_authorization%ROWTYPE;
 b adtech_budget.delivery_policy_binding%ROWTYPE;
 existing boolean;
BEGIN
 SELECT * INTO d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR d.bidder_id IS NULL THEN
   RAISE EXCEPTION 'no canonical winning decision' USING ERRCODE='23514';
 END IF;
 -- Serialize with issuance, release, consumption and reclamation.
 PERFORM 1 FROM adtech_budget.account WHERE tenant_id=d.tenant_id AND campaign_id=d.campaign_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing budget account' USING ERRCODE='23514'; END IF;
 SELECT * INTO p FROM adtech_budget.delivery_policy WHERE tenant_id=d.tenant_id
 AND config_version=d.config_version AND bidder_id=d.bidder_id AND campaign_id=d.campaign_id
 AND contract_version=d.contract_version;
 IF NOT FOUND THEN RAISE EXCEPTION 'trusted delivery policy missing' USING ERRCODE='23514'; END IF;
 SELECT * INTO g FROM adtech_budget.delivery_authorization
 WHERE tenant_id=d.tenant_id AND auction_id=d.auction_id AND impression_id=d.impression_id;
 existing:=FOUND;
 IF existing THEN
   SELECT * INTO b FROM adtech_budget.delivery_policy_binding WHERE authorization_id=g.authorization_id;
   IF NOT FOUND OR b.tenant_id IS DISTINCT FROM d.tenant_id OR b.config_version IS DISTINCT FROM d.config_version
     OR b.bidder_id IS DISTINCT FROM d.bidder_id OR b.campaign_id IS DISTINCT FROM d.campaign_id
     OR b.contract_version IS DISTINCT FROM d.contract_version THEN
     RAISE EXCEPTION 'grant lacks exact trusted policy binding' USING ERRCODE='23514';
   END IF;
 END IF;
 -- Existing primitive validates active reservation, decision and binding,
 -- immutable TTL and expiry; the wrapper cannot reopen an expired grant.
 SELECT * INTO STRICT g FROM adtech_budget.issue_delivery_authorization
 (d.tenant_id,d.auction_id,d.impression_id,d.config_version,p.ttl_seconds);
 IF NOT existing THEN
   INSERT INTO adtech_budget.delivery_policy_binding
   (authorization_id,tenant_id,config_version,bidder_id,campaign_id,contract_version)
   VALUES (g.authorization_id,d.tenant_id,d.config_version,d.bidder_id,d.campaign_id,d.contract_version);
 END IF;
 RETURN g.authorization_id;
END $$;
ALTER FUNCTION adtech_budget.authorize_policy_delivery(text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.authorize_policy_delivery(text,text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_delivery;
GRANT EXECUTE ON FUNCTION adtech_budget.authorize_policy_delivery(text,text,text) TO adtech_budget_delivery;
-- The legacy function remains internal to the owner; no trader raw issuance.
REVOKE EXECUTE ON FUNCTION adtech_budget.issue_delivery_authorization(text,text,text,text,integer) FROM adtech_budget_trader;
-- Policy binding and privilege cutover must become visible atomically.
-- Existing raw evidence interface is owner-only; no client publisher/fee.
CREATE FUNCTION adtech_budget.accept_policy_impression(
 p_tenant text,p_auction text,p_impression text,p_authorization uuid,
 p_event text,p_occurred timestamptz,p_digest text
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
 -- Immutable rows above supply financial attributes. The existing primitive
 -- locks the account and revalidates mutable reservation state and DB-clock
 -- expiry, posts evidence/journal/outbox atomically, and handles exact replay.
 RETURN adtech_budget.accept_verified_impression(p_tenant,p_auction,p_impression,
   p_authorization,p_event,p.publisher_id,p.fee_bps,p_occurred,p_digest);
END $$;
ALTER FUNCTION adtech_budget.accept_policy_impression(text,text,text,uuid,text,timestamptz,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.accept_policy_impression(text,text,text,uuid,text,timestamptz,text) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION adtech_budget.accept_verified_impression(text,text,text,uuid,text,text,integer,timestamptz,text) FROM adtech_budget_evidence_biller;
GRANT EXECUTE ON FUNCTION adtech_budget.accept_policy_impression(text,text,text,uuid,text,timestamptz,text) TO adtech_budget_evidence_biller;
COMMIT;
