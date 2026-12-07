-- Independent control DB: retain full canonical synthetic runtime identities
-- for historical recovery, not activation or worker acknowledgement.
BEGIN;
CREATE ROLE adtech_config_runtime_writer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_config_runtime_reader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_config.runtime_manifest (
 tenant_id text COLLATE "C" NOT NULL CHECK (tenant_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 runtime_version text COLLATE "C" NOT NULL CHECK (runtime_version ~ '^runtime-sha256:[0-9a-f]{64}$'),
 snapshot_version text COLLATE "C" NOT NULL,
 canonical_bytes bytea NOT NULL CHECK (octet_length(canonical_bytes) BETWEEN 1 AND 4096),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,runtime_version),
 FOREIGN KEY(tenant_id,snapshot_version) REFERENCES adtech_config.snapshot(tenant_id,version),
 CHECK (runtime_version='runtime-sha256:'||encode(sha256(canonical_bytes),'hex'))
);
ALTER TABLE adtech_config.runtime_manifest OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.runtime_manifest FROM PUBLIC;
CREATE TRIGGER runtime_manifest_immutable BEFORE UPDATE OR DELETE ON adtech_config.runtime_manifest
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Trusted writer: digest and structural identity are checked in SQL.
-- The Go codec additionally enforces exact canonical semantics.
CREATE FUNCTION adtech_config.put_runtime_manifest(p_tenant text,p_runtime text,p_snapshot text,p_raw bytea)
 RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE doc jsonb; prior adtech_config.runtime_manifest%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_raw IS NULL OR octet_length(p_raw) NOT BETWEEN 1 AND 4096
 OR p_runtime IS DISTINCT FROM 'runtime-sha256:'||encode(sha256(p_raw),'hex') THEN
  RAISE EXCEPTION 'invalid runtime manifest identity' USING ERRCODE='23514';
 END IF;
 -- Parse only after the bounded raw bytes and exact digest are checked.
 -- JSONB is used for structural validation, never as stored canonical bytes.
 doc:=convert_from(p_raw,'UTF8')::jsonb;
 IF jsonb_typeof(doc) IS DISTINCT FROM 'object'
 OR jsonb_typeof(doc->'format') IS DISTINCT FROM 'string'
 OR jsonb_typeof(doc->'tenant_id') IS DISTINCT FROM 'string'
 OR jsonb_typeof(doc->'snapshot_version') IS DISTINCT FROM 'string'
 OR doc->>'format' IS DISTINCT FROM 'adtech.synthetic-runtime/v1'
 OR doc->>'tenant_id' IS DISTINCT FROM p_tenant
 OR doc->>'snapshot_version' IS DISTINCT FROM p_snapshot THEN
  RAISE EXCEPTION 'runtime manifest projection mismatch' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.runtime_manifest(tenant_id,runtime_version,snapshot_version,canonical_bytes)
 VALUES(p_tenant,p_runtime,p_snapshot,p_raw) ON CONFLICT(tenant_id,runtime_version) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.runtime_manifest WHERE tenant_id=p_tenant AND runtime_version=p_runtime;
 IF prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.canonical_bytes IS DISTINCT FROM p_raw THEN
  RAISE EXCEPTION 'runtime manifest conflict' USING ERRCODE='23505';
 END IF;
 RETURN 'stored';
END $$;
ALTER FUNCTION adtech_config.put_runtime_manifest(text,text,text,bytea) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.put_runtime_manifest(text,text,text,bytea) FROM PUBLIC;

-- Resolve the exact referenced projection and manifest in one DB snapshot.
CREATE FUNCTION adtech_config.read_runtime_manifest(p_tenant text,p_runtime text)
 RETURNS TABLE(snapshot_version text,manifest_bytes bytea,snapshot_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT m.snapshot_version,m.canonical_bytes,s.canonical_bytes FROM adtech_config.runtime_manifest m
 JOIN adtech_config.snapshot s ON s.tenant_id=m.tenant_id AND s.version=m.snapshot_version
 WHERE m.tenant_id=p_tenant AND m.runtime_version=p_runtime
$$;
ALTER FUNCTION adtech_config.read_runtime_manifest(text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_runtime_manifest(text,text) FROM PUBLIC;

-- New typed orchestration uses this seam. Require registry presence in the
-- binding authority itself; the trusted legacy bind_projection SQL capability
-- remains for earlier low-level projection callers, not activation.
CREATE FUNCTION adtech_config.bind_registered_projection(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF NOT EXISTS(SELECT 1 FROM adtech_config.runtime_manifest WHERE tenant_id=p_tenant AND runtime_version=p_runtime AND snapshot_version=p_snapshot) THEN
  RAISE EXCEPTION 'missing registered runtime manifest' USING ERRCODE='23514';
 END IF;
 RETURN adtech_config.bind_projection(p_tenant,p_generation,p_snapshot,p_runtime);
END $$;
ALTER FUNCTION adtech_config.bind_registered_projection(text,bigint,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.bind_registered_projection(text,bigint,text,text) FROM PUBLIC;

GRANT USAGE ON SCHEMA adtech_config TO adtech_config_runtime_writer,adtech_config_runtime_reader;
GRANT EXECUTE ON FUNCTION adtech_config.put_runtime_manifest(text,text,text,bytea) TO adtech_config_runtime_writer;
GRANT EXECUTE ON FUNCTION adtech_config.read_runtime_manifest(text,text) TO adtech_config_runtime_reader;
GRANT EXECUTE ON FUNCTION adtech_config.bind_registered_projection(text,bigint,text,text) TO adtech_config_projection_reconciler;
-- Historical target lookup is available only when the exact manifest
-- is registered. No legacy hash-only target is synthesized into a manifest.
CREATE FUNCTION adtech_config.read_registered_binding(p_tenant text,p_generation bigint)
 RETURNS TABLE(snapshot_version text,runtime_version text)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT b.snapshot_version,b.runtime_version FROM adtech_config.projection_binding b
 JOIN adtech_config.runtime_manifest m ON m.tenant_id=b.tenant_id AND m.runtime_version=b.runtime_version
 AND m.snapshot_version=b.snapshot_version
 WHERE b.tenant_id=p_tenant AND b.generation=p_generation
$$;
ALTER FUNCTION adtech_config.read_registered_binding(text,bigint) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_registered_binding(text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.read_registered_binding(text,bigint) TO adtech_config_runtime_reader;
COMMIT;
