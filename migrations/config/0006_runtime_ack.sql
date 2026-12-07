-- Independent control DB: immutable preparation receipts, not activation.
BEGIN;
CREATE ROLE adtech_config_ack_writer NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_config_ack_reader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
ALTER TABLE adtech_config.registered_projection_binding ADD CONSTRAINT registered_projection_binding_exact_identity
 UNIQUE(tenant_id,generation,snapshot_version,runtime_version);
CREATE TABLE adtech_config.runtime_ack (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL,
 worker_id text COLLATE "C" NOT NULL CHECK(worker_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 worker_incarnation text COLLATE "C" NOT NULL CHECK(worker_incarnation ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 acknowledged_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation,worker_id,worker_incarnation),
 FOREIGN KEY(tenant_id,generation,snapshot_version,runtime_version)
  REFERENCES adtech_config.registered_projection_binding(tenant_id,generation,snapshot_version,runtime_version),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_config.projection_confirmation(tenant_id,generation)
);
ALTER TABLE adtech_config.runtime_ack OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.runtime_ack FROM PUBLIC;
CREATE TRIGGER runtime_ack_immutable BEFORE UPDATE OR DELETE ON adtech_config.runtime_ack
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- All input identities are asserted by trusted capabilities. Serialize
-- with publication, without crossing database or credential boundaries.
CREATE FUNCTION adtech_config.record_runtime_ack(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text,p_worker text,p_incarnation text)
 RETURNS timestamptz LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint; prior adtech_config.runtime_ack%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR p_worker IS NULL OR p_worker COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_incarnation IS NULL OR p_incarnation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid runtime ACK identity' USING ERRCODE='23514';
 END IF;
 SELECT generation INTO head FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF head IS DISTINCT FROM p_generation THEN RAISE EXCEPTION 'stale runtime ACK generation' USING ERRCODE='40001'; END IF;
 IF NOT EXISTS(SELECT 1 FROM adtech_config.registered_projection_binding b
 JOIN adtech_config.projection_confirmation c ON c.tenant_id=b.tenant_id AND c.generation=b.generation
 JOIN adtech_config.snapshot s ON s.tenant_id=b.tenant_id AND s.version=b.snapshot_version
 WHERE b.tenant_id=p_tenant AND b.generation=p_generation
 AND b.snapshot_version=p_snapshot AND b.runtime_version=p_runtime
 AND c.route_count=jsonb_array_length(convert_from(s.canonical_bytes,'UTF8')::jsonb->'routes')) THEN
  RAISE EXCEPTION 'missing or mismatched registered confirmation' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.runtime_ack(tenant_id,generation,snapshot_version,runtime_version,worker_id,worker_incarnation)
 VALUES(p_tenant,p_generation,p_snapshot,p_runtime,p_worker,p_incarnation)
 ON CONFLICT(tenant_id,generation,worker_id,worker_incarnation) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.runtime_ack
 WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker AND worker_incarnation=p_incarnation;
 IF prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'runtime ACK identity conflict' USING ERRCODE='23505';
 END IF;
 RETURN prior.acknowledged_at;
END $$;
ALTER FUNCTION adtech_config.record_runtime_ack(text,bigint,text,text,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.record_runtime_ack(text,bigint,text,text,text,text) FROM PUBLIC;

CREATE FUNCTION adtech_config.read_runtime_ack(p_tenant text,p_generation bigint,p_worker text,p_incarnation text)
 RETURNS TABLE(snapshot_version text,runtime_version text,acknowledged_at timestamptz)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT a.snapshot_version,a.runtime_version,a.acknowledged_at FROM adtech_config.runtime_ack a
 WHERE a.tenant_id=p_tenant AND a.generation=p_generation AND a.worker_id=p_worker AND a.worker_incarnation=p_incarnation
$$;
ALTER FUNCTION adtech_config.read_runtime_ack(text,bigint,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_runtime_ack(text,bigint,text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_ack_writer,adtech_config_ack_reader;
GRANT EXECUTE ON FUNCTION adtech_config.record_runtime_ack(text,bigint,text,text,text,text) TO adtech_config_ack_writer;
GRANT EXECUTE ON FUNCTION adtech_config.read_runtime_ack(text,bigint,text,text) TO adtech_config_ack_reader;
COMMIT;
