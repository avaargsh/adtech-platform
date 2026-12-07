-- Independent control database only; no active-version semantics.
BEGIN;
CREATE TABLE adtech_config.runtime_manifest (
 tenant_id text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL CHECK (runtime_version ~ '^runtime-sha256:[0-9a-f]{64}$'),
 snapshot_version text COLLATE "C" NOT NULL,
 canonical_bytes bytea NOT NULL CHECK (octet_length(canonical_bytes) BETWEEN 1 AND 4096),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,runtime_version),
 FOREIGN KEY(tenant_id,snapshot_version) REFERENCES adtech_config.snapshot(tenant_id,version),
 CHECK(runtime_version='runtime-sha256:'||encode(sha256(canonical_bytes),'hex'))
);
ALTER TABLE adtech_config.runtime_manifest OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.runtime_manifest FROM PUBLIC;
CREATE TRIGGER runtime_manifest_immutable BEFORE UPDATE OR DELETE ON adtech_config.runtime_manifest
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Trusted writer: digest and structural identity are checked in SQL.
-- Go RestoreRuntime additionally enforces exact canonical semantics.
CREATE FUNCTION adtech_config.put_runtime_manifest(p_tenant text,p_runtime text,p_snapshot text,p_raw bytea)
 RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE doc jsonb; prior adtech_config.runtime_manifest%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_raw IS NULL OR octet_length(p_raw) NOT BETWEEN 1 AND 4096
 OR p_runtime IS DISTINCT FROM 'runtime-sha256:'||encode(sha256(p_raw),'hex') THEN
  RAISE EXCEPTION 'invalid runtime manifest identity' USING ERRCODE='23514';
 END IF;
 doc:=convert_from(p_raw,'UTF8')::jsonb;
 IF doc->>'format' IS DISTINCT FROM 'adtech.synthetic-runtime/v1'
 OR doc->>'tenant_id' IS DISTINCT FROM p_tenant
 OR doc->>'snapshot_version' IS DISTINCT FROM p_snapshot THEN
  RAISE EXCEPTION 'runtime manifest projection mismatch' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.runtime_manifest(tenant_id,runtime_version,snapshot_version,canonical_bytes)
 VALUES(p_tenant,p_runtime,p_snapshot,p_raw) ON CONFLICT(tenant_id,runtime_version) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.runtime_manifest
 WHERE tenant_id=p_tenant AND runtime_version=p_runtime;
 IF prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.canonical_bytes IS DISTINCT FROM p_raw THEN
  RAISE EXCEPTION 'runtime manifest conflict' USING ERRCODE='23505';
 END IF;
 RETURN 'stored';
END $$;
ALTER FUNCTION adtech_config.put_runtime_manifest(text,text,text,bytea) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.put_runtime_manifest(text,text,text,bytea) FROM PUBLIC;

CREATE FUNCTION adtech_config.read_runtime_manifest(p_tenant text,p_runtime text)
 RETURNS TABLE(snapshot_version text,canonical_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT m.snapshot_version,m.canonical_bytes FROM adtech_config.runtime_manifest m
 WHERE m.tenant_id=p_tenant AND m.runtime_version=p_runtime
$$;
ALTER FUNCTION adtech_config.read_runtime_manifest(text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_runtime_manifest(text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.put_runtime_manifest(text,text,text,bytea) TO adtech_config_writer;
GRANT EXECUTE ON FUNCTION adtech_config.read_runtime_manifest(text,text) TO adtech_config_reader;
COMMIT;
