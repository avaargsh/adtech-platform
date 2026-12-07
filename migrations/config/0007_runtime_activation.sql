-- Independent control authority. Select one prepared worker per desired
-- generation for the synthetic candidate. This is NOT a trading grant.
BEGIN;
CREATE ROLE adtech_config_runtime_activator NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

ALTER TABLE adtech_config.runtime_preparation_ack
 ADD CONSTRAINT runtime_preparation_ack_identity
 UNIQUE (tenant_id,generation,worker_id,snapshot_version,runtime_version);

CREATE TABLE adtech_config.runtime_activation (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK (generation > 0),
 worker_id text COLLATE "C" NOT NULL,
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL,
 activated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (tenant_id,generation),
 FOREIGN KEY (tenant_id,generation,worker_id,snapshot_version,runtime_version)
  REFERENCES adtech_config.runtime_preparation_ack
    (tenant_id,generation,worker_id,snapshot_version,runtime_version)
);
ALTER TABLE adtech_config.runtime_activation OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.runtime_activation FROM PUBLIC;
CREATE TRIGGER runtime_activation_immutable
 BEFORE UPDATE OR DELETE ON adtech_config.runtime_activation
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Publication, binding, confirmation, ACK and activation serialize on the
-- same tenant head. Historical exact retries do not bypass the fence.
CREATE FUNCTION adtech_config.activate_runtime(
 p_tenant text,p_generation bigint,p_worker text,p_snapshot text,p_runtime text
) RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE
 head bigint;
 prior adtech_config.runtime_activation%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation <= 0
 OR p_worker IS NULL OR p_worker COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid runtime activation identity' USING ERRCODE='23514';
 END IF;
 SELECT generation INTO head FROM adtech_config.publication_head
  WHERE tenant_id=p_tenant FOR UPDATE;
 IF head IS DISTINCT FROM p_generation THEN
  RAISE EXCEPTION 'stale runtime activation generation' USING ERRCODE='40001';
 END IF;
 IF NOT EXISTS (
  SELECT 1 FROM adtech_config.runtime_preparation_ack a
  WHERE a.tenant_id=p_tenant AND a.generation=p_generation AND a.worker_id=p_worker
    AND a.snapshot_version=p_snapshot AND a.runtime_version=p_runtime
 ) THEN
  RAISE EXCEPTION 'missing exact runtime preparation ACK' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.runtime_activation
   (tenant_id,generation,worker_id,snapshot_version,runtime_version)
 VALUES (p_tenant,p_generation,p_worker,p_snapshot,p_runtime)
 ON CONFLICT (tenant_id,generation) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.runtime_activation
  WHERE tenant_id=p_tenant AND generation=p_generation;
 IF prior.worker_id IS DISTINCT FROM p_worker
 OR prior.snapshot_version IS DISTINCT FROM p_snapshot
 OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'conflicting runtime activation selection' USING ERRCODE='23505';
 END IF;
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_config.activate_runtime(text,bigint,text,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.activate_runtime(text,bigint,text,text,text) FROM PUBLIC;

-- No mutable effective pointer and no fallback to previously activated
-- versions. When a newer desired generation commits, absence is explicit.
CREATE FUNCTION adtech_config.read_current_runtime_activation(p_tenant text)
 RETURNS TABLE(generation bigint,worker_id text,snapshot_version text,runtime_version text,manifest_bytes bytea,snapshot_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT a.generation,a.worker_id,a.snapshot_version,a.runtime_version,m.canonical_bytes,s.canonical_bytes
 FROM adtech_config.publication_head h
 JOIN adtech_config.runtime_activation a ON a.tenant_id=h.tenant_id AND a.generation=h.generation
 JOIN adtech_config.runtime_manifest m ON m.tenant_id=a.tenant_id
  AND m.runtime_version=a.runtime_version AND m.snapshot_version=a.snapshot_version
 JOIN adtech_config.snapshot s ON s.tenant_id=m.tenant_id AND s.version=m.snapshot_version
 WHERE h.tenant_id=p_tenant
$$;
ALTER FUNCTION adtech_config.read_current_runtime_activation(text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_current_runtime_activation(text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_runtime_activator;
GRANT EXECUTE ON FUNCTION adtech_config.activate_runtime(text,bigint,text,text,text) TO adtech_config_runtime_activator;
GRANT EXECUTE ON FUNCTION adtech_config.read_current_runtime_activation(text) TO adtech_config_runtime_reader;
COMMIT;
