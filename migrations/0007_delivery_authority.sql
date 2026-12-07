-- AD-INT-004a: synthetic delivery authorization only, not billable evidence.
-- Immutable trusted policy is provisioned by migration/admin authority.
-- The delivery service is trusted across its configured tenants, not RLS.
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
 ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 3600),
 PRIMARY KEY (tenant_id,config_version,bidder_id,campaign_id,contract_version)
);
CREATE TABLE adtech_budget.delivery_authorization (
 authorization_id uuid PRIMARY KEY,
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 config_version text NOT NULL,
 bidder_id text NOT NULL,
 bid_id text NOT NULL,
 campaign_id text NOT NULL,
 contract_version text NOT NULL,
 currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
 amount_nano bigint NOT NULL CHECK (amount_nano>0),
 issued_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at>issued_at),
 UNIQUE (tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.auction_decision(tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.reservation(tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,config_version,bidder_id,campaign_id,contract_version)
   REFERENCES adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version)
);
ALTER TABLE adtech_budget.delivery_policy OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.delivery_authorization OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.delivery_policy,adtech_budget.delivery_authorization FROM PUBLIC;
GRANT SELECT ON adtech_budget.delivery_policy,adtech_budget.delivery_authorization TO adtech_budget_auditor;
CREATE TRIGGER delivery_policy_immutable BEFORE UPDATE OR DELETE ON adtech_budget.delivery_policy
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();
CREATE TRIGGER delivery_authorization_immutable BEFORE UPDATE OR DELETE ON adtech_budget.delivery_authorization
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- Only trusted identity input. Derive candidate and all policy attributes
-- from authoritative immutable records. A UUID is a correlation identity,
-- NOT a bearer credential; later evidence verification must recheck state.
CREATE FUNCTION adtech_budget.authorize_delivery(p_tenant text,p_auction text,p_impression text)
 RETURNS uuid LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 d adtech_budget.auction_decision%ROWTYPE;
 a adtech_budget.account%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
 b adtech_budget.candidate_binding%ROWTYPE;
 p adtech_budget.delivery_policy%ROWTYPE;
 auth adtech_budget.delivery_authorization%ROWTYPE;
 now_at timestamptz;
 new_id uuid;
BEGIN
 SELECT * INTO d FROM adtech_budget.auction_decision
  WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR d.bidder_id IS NULL THEN
  RAISE EXCEPTION 'no canonical winning decision' USING ERRCODE='23514';
 END IF;
 -- Account-first lock matches reserve/release/consume. Read reservation after
 -- obtaining the lock; never authorize a terminal or mismatched reservation.
 SELECT * INTO a FROM adtech_budget.account
  WHERE tenant_id=d.tenant_id AND campaign_id=d.campaign_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'no budget account' USING ERRCODE='23514'; END IF;
 SELECT * INTO r FROM adtech_budget.reservation
  WHERE tenant_id=d.tenant_id AND auction_id=d.auction_id AND impression_id=d.impression_id;
 IF NOT FOUND OR r.state<>'reserved' OR r.campaign_id IS DISTINCT FROM d.campaign_id
   OR r.contract_version IS DISTINCT FROM d.contract_version OR r.currency IS DISTINCT FROM d.currency
   OR r.amount_nano IS DISTINCT FROM d.price_micro_cpm OR r.amount_nano>a.reserved_nano THEN
  RAISE EXCEPTION 'reservation not eligible for delivery' USING ERRCODE='23514';
 END IF;
 SELECT * INTO b FROM adtech_budget.candidate_binding
  WHERE tenant_id=d.tenant_id AND auction_id=d.auction_id AND impression_id=d.impression_id;
 IF NOT FOUND OR b.bidder_id IS DISTINCT FROM d.bidder_id OR b.bid_id IS DISTINCT FROM d.bid_id THEN
  RAISE EXCEPTION 'candidate not bound to decision' USING ERRCODE='23514';
 END IF;
 SELECT * INTO p FROM adtech_budget.delivery_policy
  WHERE tenant_id=d.tenant_id AND config_version=d.config_version AND bidder_id=d.bidder_id
    AND campaign_id=d.campaign_id AND contract_version=d.contract_version;
 IF NOT FOUND THEN RAISE EXCEPTION 'trusted delivery policy missing' USING ERRCODE='23514'; END IF;
 now_at:=clock_timestamp();
 SELECT * INTO auth FROM adtech_budget.delivery_authorization
  WHERE tenant_id=d.tenant_id AND auction_id=d.auction_id AND impression_id=d.impression_id;
 IF FOUND THEN
  IF auth.expires_at<=now_at THEN RAISE EXCEPTION 'delivery authorization expired' USING ERRCODE='23514'; END IF;
  RETURN auth.authorization_id;
 END IF;
 new_id:=gen_random_uuid();
 INSERT INTO adtech_budget.delivery_authorization
 (authorization_id,tenant_id,auction_id,impression_id,config_version,bidder_id,bid_id,campaign_id,contract_version,currency,amount_nano,issued_at,expires_at)
 VALUES(new_id,d.tenant_id,d.auction_id,d.impression_id,d.config_version,d.bidder_id,d.bid_id,d.campaign_id,
        d.contract_version,d.currency,d.price_micro_cpm,now_at,now_at+make_interval(secs=>p.ttl_seconds));
 RETURN new_id;
END $$;
ALTER FUNCTION adtech_budget.authorize_delivery(text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.authorize_delivery(text,text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_delivery;
GRANT EXECUTE ON FUNCTION adtech_budget.authorize_delivery(text,text,text) TO adtech_budget_delivery;
COMMIT;
