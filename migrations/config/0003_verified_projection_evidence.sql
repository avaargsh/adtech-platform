-- Independent control database: evidence of a verified source projection,
-- not runtime activation or a distributed transaction.
BEGIN;
CREATE ROLE adtech_config_projection_recorder NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_config.publication_projection_evidence (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK (generation>0),
 runtime_version text COLLATE "C" NOT NULL CHECK (runtime_version ~ '^runtime-sha256:[0-9a-f]{64}$'),
 route_count integer NOT NULL CHECK (route_count BETWEEN 1 AND 32),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (tenant_id,generation),
 FOREIGN KEY (tenant_id,generation) REFERENCES adtech_config.publication_intent(tenant_id,generation)
);
ALTER TABLE adtech_config.publication_projection_evidence OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.publication_projection_evidence FROM PUBLIC;
CREATE TRIGGER publication_projection_evidence_immutable BEFORE UPDATE OR DELETE ON adtech_config.publication_projection_evidence
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Trusted recorder asserts it has independently verified the source.
-- Serialize with request_publication; never attach a late result to a new
-- generation, even if the new intent points to identical snapshot bytes.
CREATE FUNCTION adtech_config.record_verified_projection(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text,p_count integer)
 RETURNS integer LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE current_generation bigint; desired_snapshot text; prior adtech_config.publication_projection_evidence%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$'
 OR p_count IS NULL OR p_count NOT BETWEEN 1 AND 32 THEN
  RAISE EXCEPTION 'invalid projection evidence identity' USING ERRCODE='23514';
 END IF;
 SELECT generation INTO current_generation FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF NOT FOUND OR current_generation<>p_generation THEN
  RAISE EXCEPTION 'stale projection evidence generation' USING ERRCODE='40001';
 END IF;
 SELECT version INTO STRICT desired_snapshot FROM adtech_config.publication_intent WHERE tenant_id=p_tenant AND generation=p_generation;
 IF desired_snapshot IS DISTINCT FROM p_snapshot THEN
  RAISE EXCEPTION 'projection evidence snapshot mismatch' USING ERRCODE='23514';
 END IF;
 SELECT * INTO prior FROM adtech_config.publication_projection_evidence WHERE tenant_id=p_tenant AND generation=p_generation;
 IF FOUND THEN
  IF prior.runtime_version IS DISTINCT FROM p_runtime OR prior.route_count IS DISTINCT FROM p_count THEN
   RAISE EXCEPTION 'projection evidence conflict' USING ERRCODE='23505';
  END IF;
  RETURN prior.route_count;
 END IF;
 INSERT INTO adtech_config.publication_projection_evidence(tenant_id,generation,runtime_version,route_count)
 VALUES(p_tenant,p_generation,p_runtime,p_count);
 RETURN p_count;
END $$;
ALTER FUNCTION adtech_config.record_verified_projection(text,bigint,text,text,integer) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.record_verified_projection(text,bigint,text,text,integer) FROM PUBLIC;
CREATE FUNCTION adtech_config.read_current_verified_projection(p_tenant text)
 RETURNS TABLE(generation bigint,snapshot_version text,runtime_version text,route_count integer)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT e.generation,i.version,e.runtime_version,e.route_count
 FROM adtech_config.publication_head h
 JOIN adtech_config.publication_intent i ON i.tenant_id=h.tenant_id AND i.generation=h.generation
 JOIN adtech_config.publication_projection_evidence e ON e.tenant_id=i.tenant_id AND e.generation=i.generation
 WHERE h.tenant_id=p_tenant
$$;
ALTER FUNCTION adtech_config.read_current_verified_projection(text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_current_verified_projection(text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_projection_recorder;
GRANT EXECUTE ON FUNCTION adtech_config.record_verified_projection(text,bigint,text,text,integer) TO adtech_config_projection_recorder;
GRANT EXECUTE ON FUNCTION adtech_config.read_current_verified_projection(text) TO adtech_config_reader;
COMMIT;
