-- Independent control DB: immutable preparation evidence, NOT activation,
-- serving authorization, worker authentication or continuous health.
BEGIN;
CREATE ROLE adtech_config_runtime_acknowledger NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
ALTER TABLE adtech_config.registered_projection_binding ADD CONSTRAINT registered_projection_binding_identity
 UNIQUE(tenant_id,generation,snapshot_version,runtime_version);
CREATE TABLE adtech_config.runtime_preparation_ack (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 worker_id text COLLATE "C" NOT NULL CHECK(worker_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL,
 acknowledged_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation,worker_id),
 FOREIGN KEY(tenant_id,generation,snapshot_version,runtime_version)
  REFERENCES adtech_config.registered_projection_binding(tenant_id,generation,snapshot_version,runtime_version),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_config.projection_confirmation(tenant_id,generation)
);
ALTER TABLE adtech_config.runtime_preparation_ack OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.runtime_preparation_ack FROM PUBLIC;
CREATE TRIGGER runtime_preparation_ack_immutable BEFORE UPDATE OR DELETE ON adtech_config.runtime_preparation_ack
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Same head lock as publication and confirmation. The trusted worker
-- capability asserts successful preparation, not actual process liveness.
CREATE FUNCTION adtech_config.record_runtime_preparation_ack(p_tenant text,p_generation bigint,p_worker text,p_snapshot text,p_runtime text)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint; prior adtech_config.runtime_preparation_ack%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_worker IS NULL OR p_worker COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid preparation ACK identity' USING ERRCODE='23514';
 END IF;
 SELECT generation INTO head FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF head IS DISTINCT FROM p_generation THEN
  RAISE EXCEPTION 'stale preparation ACK generation' USING ERRCODE='40001';
 END IF;
 IF NOT EXISTS(
  SELECT 1 FROM adtech_config.registered_projection_binding b
  JOIN adtech_config.projection_confirmation c ON c.tenant_id=b.tenant_id AND c.generation=b.generation
  WHERE b.tenant_id=p_tenant AND b.generation=p_generation AND b.snapshot_version=p_snapshot AND b.runtime_version=p_runtime
 ) THEN RAISE EXCEPTION 'missing matching registered confirmation' USING ERRCODE='23514'; END IF;
 INSERT INTO adtech_config.runtime_preparation_ack(tenant_id,generation,worker_id,snapshot_version,runtime_version)
 VALUES(p_tenant,p_generation,p_worker,p_snapshot,p_runtime) ON CONFLICT(tenant_id,generation,worker_id) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.runtime_preparation_ack WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 IF prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'preparation ACK conflict' USING ERRCODE='23505';
 END IF;
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_config.record_runtime_preparation_ack(text,bigint,text,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.record_runtime_preparation_ack(text,bigint,text,text,text) FROM PUBLIC;
CREATE FUNCTION adtech_config.read_current_runtime_preparation_ack(p_tenant text,p_worker text)
 RETURNS TABLE(generation bigint,worker_id text,snapshot_version text,runtime_version text,manifest_bytes bytea,snapshot_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT a.generation,a.worker_id,a.snapshot_version,a.runtime_version,m.canonical_bytes,s.canonical_bytes
 FROM adtech_config.publication_head h
 JOIN adtech_config.runtime_preparation_ack a ON a.tenant_id=h.tenant_id AND a.generation=h.generation
 JOIN adtech_config.runtime_manifest m ON m.tenant_id=a.tenant_id AND m.runtime_version=a.runtime_version AND m.snapshot_version=a.snapshot_version
 JOIN adtech_config.snapshot s ON s.tenant_id=m.tenant_id AND s.version=m.snapshot_version
 WHERE h.tenant_id=p_tenant AND a.worker_id=p_worker
$$;
ALTER FUNCTION adtech_config.read_current_runtime_preparation_ack(text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_current_runtime_preparation_ack(text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_runtime_acknowledger;
GRANT EXECUTE ON FUNCTION adtech_config.record_runtime_preparation_ack(text,bigint,text,text,text) TO adtech_config_runtime_acknowledger;
GRANT EXECUTE ON FUNCTION adtech_config.read_current_runtime_preparation_ack(text,text) TO adtech_config_runtime_reader;
COMMIT;
