-- Independent control DB only. Persist exact full synthetic runtime bytes
-- atomically with their generation binding, not runtime adoption.
BEGIN;
ALTER TABLE adtech_config.projection_binding ADD CONSTRAINT projection_binding_runtime_identity
 UNIQUE(tenant_id,generation,snapshot_version,runtime_version);
CREATE TABLE adtech_config.projection_runtime_manifest (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL CHECK(runtime_version ~ '^runtime-sha256:[0-9a-f]{64}$'),
 canonical_bytes bytea NOT NULL CHECK(octet_length(canonical_bytes) BETWEEN 1 AND 4096),
 stored_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation),
 FOREIGN KEY(tenant_id,generation,snapshot_version,runtime_version)
  REFERENCES adtech_config.projection_binding(tenant_id,generation,snapshot_version,runtime_version),
 CHECK(runtime_version='runtime-sha256:'||encode(sha256(canonical_bytes),'hex'))
);
ALTER TABLE adtech_config.projection_runtime_manifest OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.projection_runtime_manifest FROM PUBLIC;
CREATE TRIGGER projection_runtime_manifest_immutable BEFORE UPDATE OR DELETE ON adtech_config.projection_runtime_manifest
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Trusted Go caller restores the manifest before invoking SQL. SQL checks
-- bounded bytes, hash and structural identity, not full canonical semantics.
-- Existing binding fence and manifest insert share the same transaction.
CREATE FUNCTION adtech_config.bind_verified_projection(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text,p_raw bytea)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE doc jsonb; prior bytea; bound bigint;
BEGIN
 IF p_raw IS NULL OR octet_length(p_raw) NOT BETWEEN 1 AND 4096
 OR p_runtime IS DISTINCT FROM 'runtime-sha256:'||encode(sha256(p_raw),'hex') THEN
  RAISE EXCEPTION 'invalid runtime manifest bytes or digest' USING ERRCODE='23514';
 END IF;
 doc:=convert_from(p_raw,'UTF8')::jsonb;
 IF doc->>'format' IS DISTINCT FROM 'adtech.synthetic-runtime/v1'
 OR doc->>'tenant_id' IS DISTINCT FROM p_tenant
 OR doc->>'snapshot_version' IS DISTINCT FROM p_snapshot THEN
  RAISE EXCEPTION 'runtime manifest identity mismatch' USING ERRCODE='23514';
 END IF;
 bound:=adtech_config.bind_projection(p_tenant,p_generation,p_snapshot,p_runtime);
 INSERT INTO adtech_config.projection_runtime_manifest(tenant_id,generation,snapshot_version,runtime_version,canonical_bytes)
 VALUES(p_tenant,p_generation,p_snapshot,p_runtime,p_raw) ON CONFLICT(tenant_id,generation) DO NOTHING;
 SELECT canonical_bytes INTO STRICT prior FROM adtech_config.projection_runtime_manifest
 WHERE tenant_id=p_tenant AND generation=p_generation;
 IF prior IS DISTINCT FROM p_raw THEN
  RAISE EXCEPTION 'runtime manifest bytes conflict' USING ERRCODE='23505';
 END IF;
 RETURN bound;
END $$;
ALTER FUNCTION adtech_config.bind_verified_projection(text,bigint,text,text,bytea) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.bind_verified_projection(text,bigint,text,text,bytea) FROM PUBLIC;
CREATE FUNCTION adtech_config.read_bound_runtime_manifest(p_tenant text,p_generation bigint)
 RETURNS TABLE(snapshot_version text,runtime_version text,canonical_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT m.snapshot_version,m.runtime_version,m.canonical_bytes FROM adtech_config.projection_runtime_manifest m
 WHERE m.tenant_id=p_tenant AND m.generation=p_generation
$$;
ALTER FUNCTION adtech_config.read_bound_runtime_manifest(text,bigint) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_bound_runtime_manifest(text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.bind_verified_projection(text,bigint,text,text,bytea) TO adtech_config_projection_reconciler;
GRANT EXECUTE ON FUNCTION adtech_config.read_bound_runtime_manifest(text,bigint) TO adtech_config_reader;
COMMIT;
