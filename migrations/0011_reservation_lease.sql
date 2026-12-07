-- New candidate reservations acquire a fixed synthetic 30s issuance lease
-- atomically. Historical candidate bindings are deliberately not backfilled.
-- Existing issued grants use their independent authorization expiry.
BEGIN;
CREATE TABLE adtech_budget.reservation_lease (
 tenant_id text NOT NULL,
 auction_id text NOT NULL,
 impression_id text NOT NULL,
 created_at timestamptz NOT NULL,
 deadline timestamptz NOT NULL,
 PRIMARY KEY(tenant_id,auction_id,impression_id),
 FOREIGN KEY(tenant_id,auction_id,impression_id)
   REFERENCES adtech_budget.candidate_binding(tenant_id,auction_id,impression_id),
 CHECK(deadline=created_at+interval '30 seconds')
);
ALTER TABLE adtech_budget.reservation_lease OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.reservation_lease FROM PUBLIC;
GRANT SELECT ON adtech_budget.reservation_lease TO adtech_budget_auditor;
CREATE INDEX reservation_lease_deadline_idx ON adtech_budget.reservation_lease(deadline,tenant_id,auction_id,impression_id);
CREATE TRIGGER reservation_lease_immutable BEFORE UPDATE OR DELETE ON adtech_budget.reservation_lease
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

CREATE FUNCTION adtech_budget.create_candidate_lease()
 RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE stamp timestamptz:=clock_timestamp();
BEGIN
 INSERT INTO adtech_budget.reservation_lease(tenant_id,auction_id,impression_id,created_at,deadline)
 VALUES(NEW.tenant_id,NEW.auction_id,NEW.impression_id,stamp,stamp+interval '30 seconds');
 RETURN NEW;
END $$;
ALTER FUNCTION adtech_budget.create_candidate_lease() OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.create_candidate_lease() FROM PUBLIC;
CREATE TRIGGER candidate_lease_insert AFTER INSERT ON adtech_budget.candidate_binding
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.create_candidate_lease();

-- Issuance already locks the account. Independently acquire that same row
-- lock here before checking DB time, including any future insertion caller.
-- No legacy unleased reservation may acquire a new grant after cutover.
CREATE FUNCTION adtech_budget.require_live_candidate_lease()
 RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE
 r adtech_budget.reservation%ROWTYPE;
 l adtech_budget.reservation_lease%ROWTYPE;
BEGIN
 SELECT * INTO STRICT r FROM adtech_budget.reservation
 WHERE tenant_id=NEW.tenant_id AND auction_id=NEW.auction_id AND impression_id=NEW.impression_id;
 PERFORM 1 FROM adtech_budget.account WHERE tenant_id=r.tenant_id AND campaign_id=r.campaign_id FOR UPDATE;
 SELECT * INTO STRICT r FROM adtech_budget.reservation
 WHERE tenant_id=NEW.tenant_id AND auction_id=NEW.auction_id AND impression_id=NEW.impression_id;
 IF r.state IS DISTINCT FROM 'reserved' THEN RAISE EXCEPTION 'reservation not eligible for issuance' USING ERRCODE='23514'; END IF;
 SELECT * INTO l FROM adtech_budget.reservation_lease
 WHERE tenant_id=NEW.tenant_id AND auction_id=NEW.auction_id AND impression_id=NEW.impression_id;
 IF NOT FOUND THEN RAISE EXCEPTION 'reservation lease missing' USING ERRCODE='23514'; END IF;
 IF l.deadline<=clock_timestamp() THEN RAISE EXCEPTION 'reservation lease expired' USING ERRCODE='23514'; END IF;
 RETURN NEW;
END $$;
ALTER FUNCTION adtech_budget.require_live_candidate_lease() OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.require_live_candidate_lease() FROM PUBLIC;
CREATE TRIGGER delivery_requires_live_lease BEFORE INSERT ON adtech_budget.delivery_authorization
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.require_live_candidate_lease();

-- Re-read reservation and grant under the authoritative account lock.
-- Do not reclaim any issued grant here, even when its own deadline is past.
CREATE FUNCTION adtech_budget.reclaim_unissued_reservation(p_tenant text,p_auction text,p_impression text)
 RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE r adtech_budget.reservation%ROWTYPE; l adtech_budget.reservation_lease%ROWTYPE;
BEGIN
 SELECT * INTO l FROM adtech_budget.reservation_lease WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RAISE EXCEPTION 'reservation lease missing' USING ERRCODE='23514'; END IF;
 SELECT * INTO STRICT r FROM adtech_budget.reservation WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 PERFORM 1 FROM adtech_budget.account WHERE tenant_id=r.tenant_id AND campaign_id=r.campaign_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'budget account missing' USING ERRCODE='23514'; END IF;
 SELECT * INTO STRICT r FROM adtech_budget.reservation WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF r.state IN ('released','consumed') THEN RETURN r.state; END IF;
 IF r.state IS DISTINCT FROM 'reserved' THEN RAISE EXCEPTION 'unknown reservation state' USING ERRCODE='23514'; END IF;
 PERFORM 1 FROM adtech_budget.delivery_authorization WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF FOUND THEN RETURN 'authorized'; END IF;
 IF l.deadline>clock_timestamp() THEN RETURN 'active'; END IF;
 RETURN adtech_budget.release(p_tenant,r.campaign_id,p_auction,p_impression);
END $$;
ALTER FUNCTION adtech_budget.reclaim_unissued_reservation(text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.reclaim_unissued_reservation(text,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.reclaim_unissued_reservation(text,text,text) TO adtech_budget_reclaimer;
COMMIT;
