-- Explicit one-grant reclamation, not a scheduler or a reservation lease.
-- Trusted reclaimer can release only an expired issued grant, using DB time.
BEGIN;
CREATE ROLE adtech_budget_reclaimer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_reclaimer;
CREATE FUNCTION adtech_budget.reclaim_expired_authorization(
 p_tenant text,p_auction text,p_impression text,p_authorization uuid
) RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 g adtech_budget.delivery_authorization%ROWTYPE;
 d adtech_budget.auction_decision%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
 b adtech_budget.candidate_binding%ROWTYPE;
BEGIN
 SELECT * INTO g FROM adtech_budget.delivery_authorization
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing delivery authorization' USING ERRCODE='23514'; END IF;
 IF g.authorization_id IS DISTINCT FROM p_authorization THEN
   RAISE EXCEPTION 'authorization identity conflict' USING ERRCODE='23505';
 END IF;
 SELECT * INTO STRICT d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 -- All supported money transitions serialize on this account row.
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
 -- A terminal state may have been reached by another trusted operation.
 -- Never claim that this invocation caused an already released reservation.
 IF r.state IN ('released','consumed') THEN RETURN r.state; END IF;
 IF r.state IS DISTINCT FROM 'reserved' THEN RAISE EXCEPTION 'unknown reservation state' USING ERRCODE='23514'; END IF;
 IF g.expires_at>clock_timestamp() THEN RETURN 'active'; END IF;
 RETURN adtech_budget.release(p_tenant,d.campaign_id,p_auction,p_impression);
END $$;
ALTER FUNCTION adtech_budget.reclaim_expired_authorization(text,text,text,uuid) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.reclaim_expired_authorization(text,text,text,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.reclaim_expired_authorization(text,text,text,uuid) TO adtech_budget_reclaimer;
COMMIT;
