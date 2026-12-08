-- AD-REC-003c: opt-in lease enforcement in the existing source admission
-- transaction. Canonical decision, reservation and history remain unchanged.
BEGIN;
CREATE ROLE adtech_budget_lease_enabler NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_budget.source_lease_enforcement (
 tenant_id text PRIMARY KEY,
 enabled_generation bigint NOT NULL,
 operation_id text NOT NULL CHECK (operation_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 enabled_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(tenant_id,enabled_generation) REFERENCES adtech_budget.auction_admission_epoch(tenant_id,generation)
);
ALTER TABLE adtech_budget.source_lease_enforcement OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.source_lease_enforcement FROM PUBLIC;
GRANT SELECT ON adtech_budget.source_lease_enforcement TO adtech_budget_auditor;
CREATE TRIGGER source_lease_enforcement_immutable BEFORE UPDATE OR DELETE ON adtech_budget.source_lease_enforcement
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();
-- Existing claims retain NULL lease identity; no historical backfill.
ALTER TABLE adtech_budget.source_worker_lease ADD UNIQUE(tenant_id,generation,worker_id,lease_id);
ALTER TABLE adtech_budget.auction_admission_claim
 ADD COLUMN lease_id text,
 ADD COLUMN lease_login_name text,
 ADD COLUMN lease_login_oid oid,
 ADD CHECK ((lease_id IS NULL AND lease_login_name IS NULL AND lease_login_oid IS NULL)
 OR (lease_id IS NOT NULL AND lease_login_name IS NOT NULL AND lease_login_oid IS NOT NULL)),
 ADD FOREIGN KEY(tenant_id,generation,worker_id,lease_id)
 REFERENCES adtech_budget.source_worker_lease(tenant_id,generation,worker_id,lease_id);

-- The only enable operation; monotonic across epoch changes. Exact replay
-- is historical even after the selected generation moves.
CREATE FUNCTION adtech_budget.enable_source_worker_lease_enforcement(p_tenant text,p_expected bigint,p_operation text)
 RETURNS bigint LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE prior adtech_budget.source_lease_enforcement%ROWTYPE;
BEGIN
 IF p_expected IS NULL OR p_expected<=0 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 THEN RAISE EXCEPTION 'invalid source lease enable identity' USING ERRCODE='23514'; END IF;
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 SELECT * INTO prior FROM adtech_budget.source_lease_enforcement WHERE tenant_id=p_tenant;
 IF FOUND THEN
  IF prior.enabled_generation=p_expected AND prior.operation_id=p_operation THEN RETURN prior.enabled_generation; END IF;
  RAISE EXCEPTION 'source lease enforcement already enabled' USING ERRCODE='23505';
 END IF;
 IF p_expected IS DISTINCT FROM (SELECT max(generation) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant)
 THEN RAISE EXCEPTION 'source lease enable epoch mismatch' USING ERRCODE='40001'; END IF;
 INSERT INTO adtech_budget.source_lease_enforcement(tenant_id,enabled_generation,operation_id)
 VALUES(p_tenant,p_expected,p_operation);
 RETURN p_expected;
END $$;
ALTER FUNCTION adtech_budget.enable_source_worker_lease_enforcement(text,bigint,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.enable_source_worker_lease_enforcement(text,bigint,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_lease_enabler;
GRANT EXECUTE ON FUNCTION adtech_budget.enable_source_worker_lease_enforcement(text,bigint,text) TO adtech_budget_lease_enabler;

-- The source19 private login validator now checks the exact source20
-- serving capability instead of the inert pending role. Projectors still
-- call the same validator for initial grants and renewals.
CREATE OR REPLACE FUNCTION adtech_budget.source_lease_pending_login(p_login text) RETURNS oid
 LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
DECLARE identity oid;
 allowed oid[]:=ARRAY[
 'adtech_budget.read_auction_decision(text,text,text,text,bigint,text)'::regprocedure,
 'adtech_budget.claim_leased_first_auction(text,text,text,text,bigint,text,bigint,text,text,text)'::regprocedure,
 'adtech_budget.record_leased_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint)'::regprocedure,
 'adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)'::regprocedure];
BEGIN
 IF p_login IS NULL OR octet_length(p_login) NOT BETWEEN 1 AND 63 OR p_login COLLATE "C" !~ '^[A-Za-z0-9_.:-]+$' THEN
  RAISE EXCEPTION 'invalid source lease login' USING ERRCODE='23514';
 END IF;
 SELECT r.oid INTO identity FROM pg_roles r WHERE r.rolname::text=p_login AND r.rolcanlogin
 AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
 AND pg_has_role(r.oid,'adtech_budget_leased_trader','USAGE')
 AND NOT EXISTS(SELECT 1 FROM pg_auth_members am WHERE am.member=r.oid AND am.admin_option)
 AND NOT EXISTS(SELECT 1 FROM pg_roles g WHERE g.oid<>r.oid AND g.rolname<>'adtech_budget_leased_trader' AND pg_has_role(r.oid,g.oid,'MEMBER'))
 AND has_schema_privilege(r.oid,'adtech_budget','USAGE')
 AND NOT has_schema_privilege(r.oid,'adtech_budget','CREATE')
 AND NOT has_schema_privilege(r.oid,'adtech_budget','USAGE WITH GRANT OPTION')
 AND NOT EXISTS(SELECT 1 FROM pg_proc f WHERE f.pronamespace='adtech_budget'::regnamespace AND
  (has_function_privilege(r.oid,f.oid,'EXECUTE WITH GRANT OPTION')
  OR has_function_privilege(r.oid,f.oid,'EXECUTE') IS DISTINCT FROM (f.oid=ANY(allowed))))
 AND NOT EXISTS(SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_budget'::regnamespace AND t.relkind IN ('r','p','v','m','f','S')
  AND CASE WHEN t.relkind='S' THEN has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE')
  ELSE has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
   OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END);
 IF NOT FOUND THEN RAISE EXCEPTION 'restricted leased worker login required' USING ERRCODE='42501'; END IF;
 RETURN identity;
END $$;
ALTER FUNCTION adtech_budget.source_lease_pending_login(text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.source_lease_pending_login(text) FROM PUBLIC;

-- The shared lock and epoch check MUST precede this helper. No control DB
-- access while holding the source lock. Read source deadline after lock.
CREATE FUNCTION adtech_budget.require_source_admission_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text)
 RETURNS oid LANGUAGE plpgsql VOLATILE SET search_path TO pg_catalog,pg_temp AS $$
DECLARE l adtech_budget.source_worker_lease%ROWTYPE; identity oid; enabled boolean;
BEGIN
 SELECT EXISTS(SELECT 1 FROM adtech_budget.source_lease_enforcement WHERE tenant_id=p_tenant) INTO enabled;
 IF p_lease IS NULL THEN
  IF enabled THEN RAISE EXCEPTION 'source lease enforcement requires leased transaction' USING ERRCODE='40001'; END IF;
  RETURN NULL;
 END IF;
 IF NOT enabled OR p_lease COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' OR current_setting('role')<>'none' THEN
  RAISE EXCEPTION 'source lease enforcement or login unavailable' USING ERRCODE='42501';
 END IF;
 identity:=adtech_budget.source_lease_pending_login(session_user::text);
 SELECT * INTO l FROM adtech_budget.source_worker_lease WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 IF NOT FOUND OR l.lease_id IS DISTINCT FROM p_lease OR l.login_oid IS DISTINCT FROM identity OR l.login_name IS DISTINCT FROM session_user::text
 OR l.revoked_at IS NOT NULL OR l.revision<=0 OR l.deadline IS NULL OR l.deadline<=clock_timestamp() THEN
  RAISE EXCEPTION 'source worker lease absent, stale, expired or revoked' USING ERRCODE='40001';
 END IF;
 RETURN identity;
END $$;
ALTER FUNCTION adtech_budget.require_source_admission_lease(text,bigint,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.require_source_admission_lease(text,bigint,text,text) FROM PUBLIC;

-- Single private admission path, called by either legacy or leased entry.
CREATE FUNCTION adtech_budget.claim_first_auction_internal(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text,p_lease text
) RETURNS boolean LANGUAGE plpgsql VOLATILE SET search_path TO pg_catalog,pg_temp AS $$
DECLARE c adtech_budget.auction_admission_claim%ROWTYPE; inserted integer; identity oid;
BEGIN
 IF p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction
 OR p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression
 OR p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0
 OR p_token IS NULL OR p_token COLLATE "C" !~ '^[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid auction admission identity' USING ERRCODE='23514';
 END IF;
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 PERFORM adtech_budget.require_auction_admission_epoch(p_tenant,p_generation,p_runtime,p_worker);
 identity:=adtech_budget.require_source_admission_lease(p_tenant,p_generation,p_worker,p_lease);
 IF EXISTS(SELECT 1 FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime)) THEN RETURN false; END IF;
 SELECT * INTO c FROM adtech_budget.auction_admission_claim WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF FOUND THEN
  IF c.currency IS DISTINCT FROM p_currency OR c.floor_micro_cpm IS DISTINCT FROM p_floor THEN RAISE EXCEPTION 'auction admission request conflict' USING ERRCODE='23505'; END IF;
  RETURN false;
 END IF;
 INSERT INTO adtech_budget.auction_admission_claim
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,generation,worker_id,token_digest,lease_id,lease_login_name,lease_login_oid)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_generation,p_worker,sha256(convert_to(p_token,'UTF8')),p_lease,
 CASE WHEN identity IS NOT NULL THEN session_user::text END,identity)
 ON CONFLICT DO NOTHING;
 GET DIAGNOSTICS inserted=ROW_COUNT;
 RETURN inserted=1;
END $$;
ALTER FUNCTION adtech_budget.claim_first_auction_internal(text,text,text,text,bigint,text,bigint,text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_first_auction_internal(text,text,text,text,bigint,text,bigint,text,text,text) FROM PUBLIC;

CREATE FUNCTION adtech_budget.record_claimed_auction_internal(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text,p_lease text,p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision
 LANGUAGE plpgsql VOLATILE SET search_path TO pg_catalog,pg_temp AS $$
DECLARE c adtech_budget.auction_admission_claim%ROWTYPE; identity oid;
BEGIN
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 PERFORM adtech_budget.require_auction_admission_epoch(p_tenant,p_generation,p_runtime,p_worker);
 identity:=adtech_budget.require_source_admission_lease(p_tenant,p_generation,p_worker,p_lease);
 SELECT * INTO c FROM adtech_budget.auction_admission_claim WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND OR c.currency IS DISTINCT FROM p_currency OR c.floor_micro_cpm IS DISTINCT FROM p_floor
 OR c.generation IS DISTINCT FROM p_generation OR c.worker_id IS DISTINCT FROM p_worker OR p_token IS NULL OR p_token COLLATE "C" !~ '^[0-9a-f]{64}$'
 OR c.lease_id IS DISTINCT FROM p_lease OR c.lease_login_oid IS DISTINCT FROM identity
 OR c.lease_login_name IS DISTINCT FROM (CASE WHEN identity IS NOT NULL THEN session_user::text END)
 OR c.token_digest IS DISTINCT FROM sha256(convert_to(p_token,'UTF8')) THEN
  RAISE EXCEPTION 'auction claim mismatch' USING ERRCODE='23514';
 END IF;
 -- A restricted worker may propose an exact installed policy route only.
 IF p_bidder IS NOT NULL AND NOT EXISTS (
  SELECT 1 FROM adtech_budget.delivery_policy p
  JOIN adtech_budget.account a ON a.tenant_id=p.tenant_id AND a.campaign_id=p.campaign_id
  WHERE p.tenant_id=p_tenant AND p.config_version=p_runtime AND p.bidder_id=p_bidder
   AND p.campaign_id=p_campaign AND p.contract_version=p_contract AND a.currency=p_currency
 ) THEN RAISE EXCEPTION 'proposal has no installed route' USING ERRCODE='23514'; END IF;
 INSERT INTO adtech_budget.auction_decision
 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm)
 VALUES(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_bidder,p_bid,p_campaign,p_contract,p_price)
 ON CONFLICT (tenant_id,auction_id,impression_id) DO NOTHING;
 RETURN QUERY SELECT * FROM adtech_budget.read_auction_decision(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime);
 IF NOT FOUND THEN RAISE EXCEPTION 'canonical decision unavailable' USING ERRCODE='40001'; END IF;
END $$;
ALTER FUNCTION adtech_budget.record_claimed_auction_internal(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.record_claimed_auction_internal(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint) FROM PUBLIC;

-- Existing signatures/ACLs preserved; the shared helper refuses all old
-- writes once enabled, including callers holding a pre-enable claim.
CREATE OR REPLACE FUNCTION adtech_budget.claim_first_auction(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text
) RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 RETURN adtech_budget.claim_first_auction_internal(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_generation,p_worker,p_token,NULL);
END $$;
CREATE OR REPLACE FUNCTION adtech_budget.record_claimed_auction(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text,p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 RETURN QUERY SELECT * FROM adtech_budget.record_claimed_auction_internal(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_generation,p_worker,p_token,NULL,p_bidder,p_bid,p_campaign,p_contract,p_price);
END $$;
CREATE FUNCTION adtech_budget.claim_leased_first_auction(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text,p_lease text
) RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF p_lease IS NULL THEN RAISE EXCEPTION 'lease identity required' USING ERRCODE='23514'; END IF;
 RETURN adtech_budget.claim_first_auction_internal(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_generation,p_worker,p_token,p_lease);
END $$;
CREATE FUNCTION adtech_budget.record_leased_claimed_auction(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint,p_runtime text,
 p_generation bigint,p_worker text,p_token text,p_lease text,p_bidder text,p_bid text,p_campaign text,p_contract text,p_price bigint
) RETURNS SETOF adtech_budget.auction_decision LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF p_lease IS NULL THEN RAISE EXCEPTION 'lease identity required' USING ERRCODE='23514'; END IF;
 RETURN QUERY SELECT * FROM adtech_budget.record_claimed_auction_internal(p_tenant,p_auction,p_impression,p_currency,p_floor,p_runtime,p_generation,p_worker,p_token,p_lease,p_bidder,p_bid,p_campaign,p_contract,p_price);
END $$;
ALTER FUNCTION adtech_budget.claim_leased_first_auction(text,text,text,text,bigint,text,bigint,text,text,text) OWNER TO adtech_budget_owner;
ALTER FUNCTION adtech_budget.record_leased_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.claim_leased_first_auction(text,text,text,text,bigint,text,bigint,text,text,text),
 adtech_budget.record_leased_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_leased_trader;
GRANT EXECUTE ON FUNCTION adtech_budget.claim_leased_first_auction(text,text,text,text,bigint,text,bigint,text,text,text),
 adtech_budget.record_leased_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,text,bigint),
 adtech_budget.read_auction_decision(text,text,text,text,bigint,text),
 adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text) TO adtech_budget_leased_trader;
COMMIT;
