-- V0.3 only. Install a projection under an explicitly supplied complete
-- runtime identity. This is not activation or proof of the full runtime hash.
BEGIN;
CREATE ROLE adtech_budget_policy_installer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_budget_policy_verifier NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_budget.policy_projection_installation (
 tenant_id text NOT NULL CHECK (tenant_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 runtime_version text NOT NULL CHECK (runtime_version COLLATE "C" ~ '^runtime-sha256:[0-9a-f]{64}$'),
 snapshot_version text NOT NULL CHECK (snapshot_version COLLATE "C" ~ '^sha256:[0-9a-f]{64}$'),
 canonical_bytes bytea NOT NULL CHECK (octet_length(canonical_bytes) BETWEEN 1 AND 65536),
 route_count integer NOT NULL CHECK (route_count BETWEEN 1 AND 32),
 installed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,runtime_version),
 CHECK (snapshot_version='sha256:'||encode(sha256(canonical_bytes),'hex'))
);
ALTER TABLE adtech_budget.policy_projection_installation OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.policy_projection_installation FROM PUBLIC;
GRANT SELECT ON adtech_budget.policy_projection_installation TO adtech_budget_auditor;
CREATE TRIGGER policy_projection_installation_immutable BEFORE UPDATE OR DELETE ON adtech_budget.policy_projection_installation
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- Internal parser: the trusted Go installer verifies canonical bytes first.
-- SQL enforces hash, tenant, shape and projected domain bounds; it does not
-- implement the Go canonical encoding or authenticate the full runtime hash.
CREATE FUNCTION adtech_budget.projection_routes(p_tenant text,p_snapshot text,p_raw bytea)
 RETURNS TABLE(bidder_id text,campaign_id text,contract_version text,currency text,publisher_id text,creative_id text,fee_bps integer,ttl_seconds integer)
 LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
DECLARE doc jsonb; n integer;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_raw IS NULL OR octet_length(p_raw) NOT BETWEEN 1 AND 65536
 OR p_snapshot IS DISTINCT FROM 'sha256:'||encode(sha256(p_raw),'hex') THEN
  RAISE EXCEPTION 'invalid projection identity' USING ERRCODE='23514';
 END IF;
 doc:=convert_from(p_raw,'UTF8')::jsonb;
 IF doc->>'format' IS DISTINCT FROM 'adtech.route-policy/v1'
 OR doc->>'tenant_id' IS DISTINCT FROM p_tenant
 OR jsonb_typeof(doc->'routes') IS DISTINCT FROM 'array' THEN
  RAISE EXCEPTION 'invalid projection document' USING ERRCODE='23514';
 END IF;
 n:=jsonb_array_length(doc->'routes');
 IF n NOT BETWEEN 1 AND 32 THEN RAISE EXCEPTION 'invalid projection count' USING ERRCODE='23514'; END IF;
 IF EXISTS (
  SELECT 1 FROM jsonb_to_recordset(doc->'routes') AS r(bidder_id text,campaign_id text,contract_version text,currency text,publisher_id text,creative_id text,fee_bps integer,ttl_seconds integer)
  WHERE NOT COALESCE(r.bidder_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'
   AND r.campaign_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'
   AND r.contract_version COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'
   AND r.currency COLLATE "C" ~ '^[A-Z]{3}$'
   AND r.publisher_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'
   AND r.creative_id COLLATE "C" ~ '^[A-Za-z0-9_.:-]{1,128}$'
   AND r.fee_bps BETWEEN 0 AND 10000 AND r.ttl_seconds BETWEEN 1 AND 300,false)
 ) OR EXISTS (
  SELECT 1 FROM jsonb_to_recordset(doc->'routes') AS r(bidder_id text)
  GROUP BY r.bidder_id COLLATE "C" HAVING count(*)>1
 ) THEN RAISE EXCEPTION 'invalid projected route' USING ERRCODE='23514'; END IF;
 RETURN QUERY SELECT r.* FROM jsonb_to_recordset(doc->'routes') AS r(bidder_id text,campaign_id text,contract_version text,currency text,publisher_id text,creative_id text,fee_bps integer,ttl_seconds integer);
END $$;
ALTER FUNCTION adtech_budget.projection_routes(text,text,bytea) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.projection_routes(text,text,bytea) FROM PUBLIC;

CREATE FUNCTION adtech_budget.verify_policy_projection(p_tenant text,p_runtime text,p_snapshot text,p_raw bytea)
 RETURNS integer LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE receipt adtech_budget.policy_projection_installation%ROWTYPE; n integer;
BEGIN
 SELECT * INTO receipt FROM adtech_budget.policy_projection_installation WHERE tenant_id=p_tenant AND runtime_version=p_runtime;
 IF NOT FOUND OR receipt.snapshot_version IS DISTINCT FROM p_snapshot OR receipt.canonical_bytes IS DISTINCT FROM p_raw THEN
  RAISE EXCEPTION 'missing or mismatched policy installation' USING ERRCODE='23514';
 END IF;
 SELECT count(*) INTO n FROM adtech_budget.delivery_policy WHERE tenant_id=p_tenant AND config_version=p_runtime;
 IF n<>receipt.route_count OR EXISTS (
  SELECT 1 FROM adtech_budget.projection_routes(p_tenant,p_snapshot,p_raw) r
  WHERE NOT EXISTS (
   SELECT 1 FROM adtech_budget.delivery_policy p
   WHERE p.tenant_id=p_tenant AND p.config_version=p_runtime
   AND p.bidder_id=r.bidder_id AND p.campaign_id=r.campaign_id AND p.contract_version=r.contract_version
   AND p.publisher_id=r.publisher_id AND p.creative_id=r.creative_id AND p.fee_bps=r.fee_bps AND p.ttl_seconds=r.ttl_seconds
  )
 ) THEN RAISE EXCEPTION 'policy projection mismatch' USING ERRCODE='23514'; END IF;
 RETURN n;
END $$;
ALTER FUNCTION adtech_budget.verify_policy_projection(text,text,text,bytea) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.verify_policy_projection(text,text,text,bytea) FROM PUBLIC;

CREATE FUNCTION adtech_budget.install_policy_projection(p_tenant text,p_runtime text,p_snapshot text,p_raw bytea)
 RETURNS integer LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE n integer; inserted integer; account_row record;
BEGIN
 IF p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid runtime target identity' USING ERRCODE='23514';
 END IF;
 SELECT count(*) INTO n FROM adtech_budget.projection_routes(p_tenant,p_snapshot,p_raw);
 INSERT INTO adtech_budget.policy_projection_installation(tenant_id,runtime_version,snapshot_version,canonical_bytes,route_count)
 VALUES(p_tenant,p_runtime,p_snapshot,p_raw,n) ON CONFLICT(tenant_id,runtime_version) DO NOTHING;
 GET DIAGNOSTICS inserted=ROW_COUNT;
 IF inserted=0 THEN RETURN adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,p_raw); END IF;
 IF EXISTS(SELECT 1 FROM adtech_budget.delivery_policy WHERE tenant_id=p_tenant AND config_version=p_runtime) THEN
  RAISE EXCEPTION 'preexisting policy without installation receipt' USING ERRCODE='23505';
 END IF;
 -- Lock campaign identities in deterministic order. No balance mutation.
 FOR account_row IN SELECT DISTINCT r.campaign_id,r.currency FROM adtech_budget.projection_routes(p_tenant,p_snapshot,p_raw) r ORDER BY r.campaign_id,r.currency LOOP
  PERFORM 1 FROM adtech_budget.account a WHERE a.tenant_id=p_tenant AND a.campaign_id=account_row.campaign_id AND a.currency=account_row.currency FOR KEY SHARE;
  IF NOT FOUND THEN RAISE EXCEPTION 'missing or mismatched policy account' USING ERRCODE='23514'; END IF;
 END LOOP;
 INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 SELECT p_tenant,p_runtime,r.bidder_id,r.campaign_id,r.contract_version,r.publisher_id,r.creative_id,r.fee_bps,r.ttl_seconds
 FROM adtech_budget.projection_routes(p_tenant,p_snapshot,p_raw) r;
 RETURN adtech_budget.verify_policy_projection(p_tenant,p_runtime,p_snapshot,p_raw);
END $$;
ALTER FUNCTION adtech_budget.install_policy_projection(text,text,text,bytea) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.install_policy_projection(text,text,text,bytea) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_policy_installer,adtech_budget_policy_verifier;
GRANT EXECUTE ON FUNCTION adtech_budget.install_policy_projection(text,text,text,bytea) TO adtech_budget_policy_installer;
GRANT EXECUTE ON FUNCTION adtech_budget.verify_policy_projection(text,text,text,bytea) TO adtech_budget_policy_verifier;
COMMIT;
