-- Explicit one-candidate reclamation; not a scheduler or a hard grant deadline.
-- Only post-upgrade candidate reservations have trustworthy recorded age.
BEGIN;
CREATE TABLE adtech_budget.candidate_reservation_clock (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 recorded_at timestamptz NOT NULL CHECK (isfinite(recorded_at)),
 PRIMARY KEY (tenant_id,auction_id,impression_id),
 FOREIGN KEY (tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.candidate_binding(tenant_id,auction_id,impression_id)
);
ALTER TABLE adtech_budget.candidate_reservation_clock OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.candidate_reservation_clock FROM PUBLIC;
GRANT SELECT ON adtech_budget.candidate_reservation_clock TO adtech_budget_auditor;
CREATE TRIGGER candidate_reservation_clock_immutable BEFORE UPDATE OR DELETE ON adtech_budget.candidate_reservation_clock
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- reserve_candidate already holds the financial account lock; the trigger
-- writes the clock in the same transaction as the immutable binding.
CREATE FUNCTION adtech_budget.record_candidate_reservation_clock()
 RETURNS trigger LANGUAGE plpgsql SET search_path TO pg_catalog, pg_temp AS $$
BEGIN
 INSERT INTO adtech_budget.candidate_reservation_clock(tenant_id,auction_id,impression_id,recorded_at)
 VALUES (NEW.tenant_id,NEW.auction_id,NEW.impression_id,clock_timestamp());
 RETURN NEW;
END $$;
ALTER FUNCTION adtech_budget.record_candidate_reservation_clock() OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_candidate_reservation_clock() FROM PUBLIC;
CREATE TRIGGER record_candidate_reservation_clock AFTER INSERT ON adtech_budget.candidate_binding
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.record_candidate_reservation_clock();

-- The fixed 300s grace is a synthetic MVP policy, not an externally supplied
-- timeout. Eligibility does not itself revoke funds: issuance can win the lock
-- until a reclaimer commits. Issued grants follow their own reclaim protocol.
CREATE FUNCTION adtech_budget.reclaim_unissued_reservation(p_tenant text,p_auction text,p_impression text)
 RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog, pg_temp AS $$
DECLARE
 d adtech_budget.auction_decision%ROWTYPE;
 r adtech_budget.reservation%ROWTYPE;
 b adtech_budget.candidate_binding%ROWTYPE;
 c adtech_budget.candidate_reservation_clock%ROWTYPE;
BEGIN
 SELECT * INTO d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR d.bidder_id IS NULL THEN
   RAISE EXCEPTION 'missing canonical winning decision' USING ERRCODE='23514';
 END IF;
 PERFORM 1 FROM adtech_budget.account WHERE tenant_id=d.tenant_id AND campaign_id=d.campaign_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing budget account' USING ERRCODE='23514'; END IF;
 SELECT * INTO r FROM adtech_budget.reservation
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR r.campaign_id IS DISTINCT FROM d.campaign_id OR r.currency IS DISTINCT FROM d.currency OR
    r.contract_version IS DISTINCT FROM d.contract_version OR r.amount_nano IS DISTINCT FROM d.price_micro_cpm THEN
   RAISE EXCEPTION 'reservation identity mismatch' USING ERRCODE='23514';
 END IF;
 SELECT * INTO b FROM adtech_budget.candidate_binding
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR b.bidder_id IS DISTINCT FROM d.bidder_id OR b.bid_id IS DISTINCT FROM d.bid_id THEN
   RAISE EXCEPTION 'candidate binding mismatch' USING ERRCODE='23514';
 END IF;
 IF r.state IN ('released','consumed') THEN RETURN r.state; END IF;
 IF r.state IS DISTINCT FROM 'reserved' THEN RAISE EXCEPTION 'unknown reservation state' USING ERRCODE='23514'; END IF;
 -- Recheck after account lock, including expired historical grants. Never
 -- release an issued grant through the unissued path.
 PERFORM 1 FROM adtech_budget.delivery_authorization
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF FOUND THEN RETURN 'authorized'; END IF;
 SELECT * INTO c FROM adtech_budget.candidate_reservation_clock
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RETURN 'untracked'; END IF;
 IF c.recorded_at+interval '300 seconds'>clock_timestamp() THEN RETURN 'active'; END IF;
 RETURN adtech_budget.release(p_tenant,d.campaign_id,p_auction,p_impression);
END $$;
ALTER FUNCTION adtech_budget.reclaim_unissued_reservation(text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.reclaim_unissued_reservation(text,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.reclaim_unissued_reservation(text,text,text) TO adtech_budget_reclaimer;
COMMIT;
