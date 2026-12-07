-- Immutable delivery grant record. Issuance observes a live reservation under
-- the account lock; this is not proof of delivery and is not a bearer token.
BEGIN;
CREATE TABLE adtech_budget.delivery_authorization (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 authorization_id uuid NOT NULL UNIQUE,
 config_version text NOT NULL,
 issued_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 ttl_seconds integer NOT NULL CHECK (ttl_seconds BETWEEN 1 AND 300),
 PRIMARY KEY (tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.auction_decision(tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.candidate_binding(tenant_id,auction_id,impression_id),
 CHECK (expires_at=issued_at+ttl_seconds*interval '1 second')
);
ALTER TABLE adtech_budget.delivery_authorization OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.delivery_authorization FROM PUBLIC;
GRANT SELECT ON adtech_budget.delivery_authorization TO adtech_budget_auditor;
CREATE TRIGGER delivery_authorization_immutable BEFORE UPDATE OR DELETE ON adtech_budget.delivery_authorization
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- Share account lock order with reserve/release/accept_billable. Replays must
-- preserve the original deadline; no terminal reservation or expired grant
-- can be reopened. A grant may cease to be active immediately after commit,
-- so future delivery and billing consumers must revalidate under this lock.
CREATE FUNCTION adtech_budget.issue_delivery_authorization(
 p_tenant text,p_auction text,p_impression text,p_config text,p_ttl integer
) RETURNS SETOF adtech_budget.delivery_authorization
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 d adtech_budget.auction_decision%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
 b adtech_budget.candidate_binding%ROWTYPE;
 g adtech_budget.delivery_authorization%ROWTYPE;
 now_at timestamptz;
BEGIN
 IF p_ttl IS NULL OR p_ttl NOT BETWEEN 1 AND 300 OR p_config IS NULL OR p_config='' THEN
   RAISE EXCEPTION 'invalid authorization policy' USING ERRCODE='23514';
 END IF;
 SELECT * INTO d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR d.bid_id IS NULL THEN
   RAISE EXCEPTION 'no eligible canonical decision' USING ERRCODE='23514';
 END IF;
 IF d.config_version IS DISTINCT FROM p_config THEN
   RAISE EXCEPTION 'authorization configuration conflict' USING ERRCODE='23505';
 END IF;
 PERFORM 1 FROM adtech_budget.account
 WHERE tenant_id=p_tenant AND campaign_id=d.campaign_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing budget account' USING ERRCODE='23514'; END IF;
 SELECT * INTO r FROM adtech_budget.reservation
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR r.state IS DISTINCT FROM 'reserved' OR
    r.campaign_id IS DISTINCT FROM d.campaign_id OR r.currency IS DISTINCT FROM d.currency OR
    r.contract_version IS DISTINCT FROM d.contract_version OR r.amount_nano IS DISTINCT FROM d.price_micro_cpm THEN
   RAISE EXCEPTION 'reservation not eligible for delivery' USING ERRCODE='23514';
 END IF;
 SELECT * INTO b FROM adtech_budget.candidate_binding
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR b.bidder_id IS DISTINCT FROM d.bidder_id OR b.bid_id IS DISTINCT FROM d.bid_id THEN
   RAISE EXCEPTION 'candidate binding mismatch' USING ERRCODE='23514';
 END IF;
 now_at:=clock_timestamp();
 SELECT * INTO g FROM adtech_budget.delivery_authorization
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF FOUND THEN
   IF g.config_version IS DISTINCT FROM p_config OR g.ttl_seconds IS DISTINCT FROM p_ttl THEN
     RAISE EXCEPTION 'authorization policy conflict' USING ERRCODE='23505';
   END IF;
   IF g.expires_at<=now_at THEN RAISE EXCEPTION 'authorization expired' USING ERRCODE='23514'; END IF;
   RETURN NEXT g;
   RETURN;
 END IF;
 INSERT INTO adtech_budget.delivery_authorization
 (tenant_id,auction_id,impression_id,authorization_id,config_version,issued_at,expires_at,ttl_seconds)
 VALUES(p_tenant,p_auction,p_impression,gen_random_uuid(),p_config,now_at,now_at+p_ttl*interval '1 second',p_ttl)
 RETURNING * INTO g;
 RETURN NEXT g;
END $$;
ALTER FUNCTION adtech_budget.issue_delivery_authorization(text,text,text,text,integer) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.issue_delivery_authorization(text,text,text,text,integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.issue_delivery_authorization(text,text,text,text,integer) TO adtech_budget_trader;
COMMIT;
