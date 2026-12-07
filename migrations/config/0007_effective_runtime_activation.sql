-- Independent control DB: an effective configuration is not a serving grant.
BEGIN;
CREATE ROLE adtech_config_runtime_activator NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

CREATE TABLE adtech_config.runtime_activation (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 operation_id text COLLATE "C" NOT NULL CHECK(operation_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 expected_effective_generation bigint NOT NULL CHECK(expected_effective_generation>=0 AND expected_effective_generation<generation),
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL,
 activated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation),
 UNIQUE(tenant_id,operation_id),
 FOREIGN KEY(tenant_id,generation,snapshot_version,runtime_version)
  REFERENCES adtech_config.registered_projection_binding(tenant_id,generation,snapshot_version,runtime_version),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_config.projection_confirmation(tenant_id,generation)
);
CREATE TABLE adtech_config.runtime_activation_worker (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL,
 worker_id text COLLATE "C" NOT NULL,
 PRIMARY KEY(tenant_id,generation,worker_id),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_config.runtime_activation(tenant_id,generation),
 FOREIGN KEY(tenant_id,generation,worker_id) REFERENCES adtech_config.runtime_preparation_ack(tenant_id,generation,worker_id)
);
CREATE TABLE adtech_config.effective_runtime_head (
 tenant_id text COLLATE "C" PRIMARY KEY,
 generation bigint NOT NULL,
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_config.runtime_activation(tenant_id,generation)
);
ALTER TABLE adtech_config.runtime_activation OWNER TO adtech_config_owner;
ALTER TABLE adtech_config.runtime_activation_worker OWNER TO adtech_config_owner;
ALTER TABLE adtech_config.effective_runtime_head OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.runtime_activation,adtech_config.runtime_activation_worker,adtech_config.effective_runtime_head FROM PUBLIC;
CREATE TRIGGER runtime_activation_immutable BEFORE UPDATE OR DELETE ON adtech_config.runtime_activation
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();
CREATE TRIGGER runtime_activation_worker_immutable BEFORE UPDATE OR DELETE ON adtech_config.runtime_activation_worker
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- All publications, preparations and activations serialize on the SAME
-- tenant publication head. A newer desired generation does not erase the
-- last effective generation. A rollback is a NEW desired generation.
CREATE FUNCTION adtech_config.activate_runtime(p_tenant text,p_generation bigint,p_operation text,p_expected bigint,p_snapshot text,p_runtime text,p_workers text[])
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE desired bigint; effective bigint; prior adtech_config.runtime_activation%ROWTYPE; workers text[]; recorded_workers text[];
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_expected IS NULL OR p_expected<0 OR p_expected>=p_generation
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR p_workers IS NULL OR array_ndims(p_workers) IS DISTINCT FROM 1 OR cardinality(p_workers) NOT BETWEEN 1 AND 32 THEN
  RAISE EXCEPTION 'invalid activation identity' USING ERRCODE='23514';
 END IF;
 IF EXISTS(SELECT 1 FROM unnest(p_workers) AS t(w) WHERE w IS NULL OR w COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$')
 OR (SELECT count(DISTINCT w COLLATE "C") FROM unnest(p_workers) AS t(w))<>cardinality(p_workers) THEN
  RAISE EXCEPTION 'invalid activation worker set' USING ERRCODE='23514';
 END IF;
 SELECT array_agg(w ORDER BY w COLLATE "C") INTO workers FROM unnest(p_workers) AS t(w);

 SELECT generation INTO desired FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF desired IS DISTINCT FROM p_generation THEN
  RAISE EXCEPTION 'stale activation generation' USING ERRCODE='40001';
 END IF;
 SELECT generation INTO effective FROM adtech_config.effective_runtime_head WHERE tenant_id=p_tenant;
 effective:=coalesce(effective,0);
 SELECT * INTO prior FROM adtech_config.runtime_activation WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF FOUND THEN
  SELECT array_agg(worker_id ORDER BY worker_id COLLATE "C") INTO recorded_workers FROM adtech_config.runtime_activation_worker WHERE tenant_id=p_tenant AND generation=prior.generation;
  IF prior.generation IS DISTINCT FROM p_generation OR prior.expected_effective_generation IS DISTINCT FROM p_expected
   OR prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime
   OR recorded_workers IS DISTINCT FROM workers THEN
   RAISE EXCEPTION 'activation operation conflict' USING ERRCODE='23505';
  END IF;
  IF effective IS DISTINCT FROM p_generation THEN
   RAISE EXCEPTION 'activation head mismatch' USING ERRCODE='40001';
  END IF;
  RETURN p_generation;
 END IF;
 IF effective IS DISTINCT FROM p_expected THEN
  RAISE EXCEPTION 'effective generation CAS conflict' USING ERRCODE='40001';
 END IF;
 IF NOT EXISTS(SELECT 1 FROM adtech_config.registered_projection_binding b
  JOIN adtech_config.projection_confirmation c USING(tenant_id,generation)
  WHERE b.tenant_id=p_tenant AND b.generation=p_generation AND b.snapshot_version=p_snapshot AND b.runtime_version=p_runtime) THEN
  RAISE EXCEPTION 'missing exact registered confirmed activation target' USING ERRCODE='23514';
 END IF;
 IF EXISTS(SELECT 1 FROM unnest(workers) AS t(w) WHERE NOT EXISTS(
  SELECT 1 FROM adtech_config.runtime_preparation_ack a WHERE a.tenant_id=p_tenant AND a.generation=p_generation AND a.worker_id=w AND a.snapshot_version=p_snapshot AND a.runtime_version=p_runtime)) THEN
  RAISE EXCEPTION 'required runtime worker ACK missing' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.runtime_activation(tenant_id,generation,operation_id,expected_effective_generation,snapshot_version,runtime_version)
 VALUES(p_tenant,p_generation,p_operation,p_expected,p_snapshot,p_runtime);
 INSERT INTO adtech_config.runtime_activation_worker(tenant_id,generation,worker_id)
 SELECT p_tenant,p_generation,w FROM unnest(workers) AS t(w);
 INSERT INTO adtech_config.effective_runtime_head(tenant_id,generation) VALUES(p_tenant,p_generation)
 ON CONFLICT(tenant_id) DO UPDATE SET generation=EXCLUDED.generation;
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_config.activate_runtime(text,bigint,text,bigint,text,text,text[]) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.activate_runtime(text,bigint,text,bigint,text,text,text[]) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_runtime_activator;
GRANT EXECUTE ON FUNCTION adtech_config.activate_runtime(text,bigint,text,bigint,text,text,text[]) TO adtech_config_runtime_activator;

-- The effective head is deliberately independent of the newer desired
-- head. Read exact historical bytes and selected ACK identities together.
CREATE FUNCTION adtech_config.read_effective_runtime(p_tenant text)
 RETURNS TABLE(generation bigint,operation_id text,expected_effective_generation bigint,snapshot_version text,runtime_version text,worker_ids text[],manifest_bytes bytea,snapshot_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT a.generation,a.operation_id,a.expected_effective_generation,a.snapshot_version,a.runtime_version,
  ARRAY(SELECT w.worker_id FROM adtech_config.runtime_activation_worker w WHERE w.tenant_id=a.tenant_id AND w.generation=a.generation ORDER BY w.worker_id COLLATE "C"),
  m.canonical_bytes,s.canonical_bytes
 FROM adtech_config.effective_runtime_head h
 JOIN adtech_config.runtime_activation a ON a.tenant_id=h.tenant_id AND a.generation=h.generation
 JOIN adtech_config.runtime_manifest m ON m.tenant_id=a.tenant_id AND m.runtime_version=a.runtime_version AND m.snapshot_version=a.snapshot_version
 JOIN adtech_config.snapshot s ON s.tenant_id=m.tenant_id AND s.version=m.snapshot_version
 WHERE h.tenant_id=p_tenant
$$;
ALTER FUNCTION adtech_config.read_effective_runtime(text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_effective_runtime(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.read_effective_runtime(text) TO adtech_config_runtime_reader;
COMMIT;
