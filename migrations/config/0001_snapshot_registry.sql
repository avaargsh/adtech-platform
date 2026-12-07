-- Independent control-plane database. Not a source financial migration.
BEGIN;
CREATE ROLE adtech_config_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_config_writer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_config_reader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE SCHEMA adtech_config AUTHORIZATION adtech_config_owner;
REVOKE ALL ON SCHEMA adtech_config FROM PUBLIC;
CREATE TABLE adtech_config.snapshot (
 tenant_id text COLLATE "C" NOT NULL CHECK (tenant_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 version text COLLATE "C" NOT NULL CHECK (version ~ '^sha256:[0-9a-f]{64}$'),
 canonical_bytes bytea NOT NULL CHECK (octet_length(canonical_bytes) BETWEEN 1 AND 65536),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,version),
 CHECK (version = 'sha256:' || encode(sha256(canonical_bytes),'hex'))
);
ALTER TABLE adtech_config.snapshot OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.snapshot FROM PUBLIC;
CREATE FUNCTION adtech_config.reject_snapshot_mutation()
 RETURNS trigger LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 RAISE EXCEPTION 'snapshot is immutable' USING ERRCODE='23514';
END $$;
ALTER FUNCTION adtech_config.reject_snapshot_mutation() OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.reject_snapshot_mutation() FROM PUBLIC;
CREATE TRIGGER snapshot_immutable BEFORE UPDATE OR DELETE ON adtech_config.snapshot
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Trusted compiler capability: SQL enforces identity, size and immutability,
-- not the canonical v1 business schema. Go Restore enforces that boundary.
CREATE FUNCTION adtech_config.put_snapshot(p_tenant text,p_version text,p_raw bytea)
 RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE existing bytea;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_version IS NULL OR p_version COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_raw IS NULL OR octet_length(p_raw) NOT BETWEEN 1 AND 65536
 OR p_version <> 'sha256:' || encode(sha256(p_raw),'hex') THEN
  RAISE EXCEPTION 'invalid snapshot identity or bytes' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.snapshot(tenant_id,version,canonical_bytes)
 VALUES(p_tenant,p_version,p_raw) ON CONFLICT(tenant_id,version) DO NOTHING;
 SELECT canonical_bytes INTO STRICT existing FROM adtech_config.snapshot
 WHERE tenant_id=p_tenant AND version=p_version;
 IF existing IS DISTINCT FROM p_raw THEN
  RAISE EXCEPTION 'snapshot content conflict' USING ERRCODE='23505';
 END IF;
 RETURN 'stored';
END $$;
ALTER FUNCTION adtech_config.put_snapshot(text,text,bytea) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.put_snapshot(text,text,bytea) FROM PUBLIC;
CREATE FUNCTION adtech_config.read_snapshot(p_tenant text,p_version text)
 RETURNS bytea LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT canonical_bytes FROM adtech_config.snapshot
 WHERE tenant_id=p_tenant AND version=p_version
$$;
ALTER FUNCTION adtech_config.read_snapshot(text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_snapshot(text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_writer,adtech_config_reader;
GRANT EXECUTE ON FUNCTION adtech_config.put_snapshot(text,text,bytea) TO adtech_config_writer;
GRANT EXECUTE ON FUNCTION adtech_config.read_snapshot(text,text) TO adtech_config_reader;
COMMIT;
