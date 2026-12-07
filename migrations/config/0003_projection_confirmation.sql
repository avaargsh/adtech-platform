-- Independent control DB only. A confirmation is historical installation
-- evidence, NEVER an active/effective runtime version or worker ACK.
BEGIN;
CREATE ROLE adtech_config_projection_reconciler NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
ALTER TABLE adtech_config.publication_intent ADD CONSTRAINT publication_intent_projection_identity UNIQUE(tenant_id,generation,version);
CREATE TABLE adtech_config.projection_binding (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL,
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL CHECK (runtime_version ~ '^runtime-sha256:[0-9a-f]{64}$'),
 bound_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation),
 FOREIGN KEY(tenant_id,generation,snapshot_version) REFERENCES adtech_config.publication_intent(tenant_id,generation,version)
);
CREATE TABLE adtech_config.projection_confirmation (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL,
 route_count integer NOT NULL CHECK(route_count BETWEEN 1 AND 32),
 confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_config.projection_binding(tenant_id,generation)
);
ALTER TABLE adtech_config.projection_binding OWNER TO adtech_config_owner;
ALTER TABLE adtech_config.projection_confirmation OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.projection_binding,adtech_config.projection_confirmation FROM PUBLIC;
CREATE TRIGGER projection_binding_immutable BEFORE UPDATE OR DELETE ON adtech_config.projection_binding
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();
CREATE TRIGGER projection_confirmation_immutable BEFORE UPDATE OR DELETE ON adtech_config.projection_confirmation
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Bind only the current desired generation. Lock the same row as
-- request_publication, never hold this transaction across a source DB call.
CREATE FUNCTION adtech_config.bind_projection(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint; prior adtech_config.projection_binding%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid projection binding identity' USING ERRCODE='23514';
 END IF;
 SELECT generation INTO head FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF head IS DISTINCT FROM p_generation THEN RAISE EXCEPTION 'stale projection generation' USING ERRCODE='40001'; END IF;
 IF NOT EXISTS(SELECT 1 FROM adtech_config.publication_intent WHERE tenant_id=p_tenant AND generation=p_generation AND version=p_snapshot) THEN
  RAISE EXCEPTION 'projection snapshot is not desired' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.projection_binding(tenant_id,generation,snapshot_version,runtime_version)
 VALUES(p_tenant,p_generation,p_snapshot,p_runtime) ON CONFLICT(tenant_id,generation) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.projection_binding WHERE tenant_id=p_tenant AND generation=p_generation;
 IF prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'projection binding conflict' USING ERRCODE='23505';
 END IF;
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_config.bind_projection(text,bigint,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.bind_projection(text,bigint,text,text) FROM PUBLIC;

-- Trusted reconciler asserts independent source readback. This function
-- cannot observe the source DB; it fences that assertion in the control DB.
CREATE FUNCTION adtech_config.confirm_projection(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text,p_count integer)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE head bigint; prior adtech_config.projection_binding%ROWTYPE; recorded integer; expected_count integer;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0 OR p_count IS NULL OR p_count NOT BETWEEN 1 AND 32
 OR p_snapshot IS NULL OR p_snapshot COLLATE "C" !~ '^sha256:[0-9a-f]{64}$'
 OR p_runtime IS NULL OR p_runtime COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid projection confirmation identity' USING ERRCODE='23514';
 END IF;
 SELECT generation INTO head FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF head IS DISTINCT FROM p_generation THEN RAISE EXCEPTION 'stale projection generation' USING ERRCODE='40001'; END IF;
 SELECT * INTO prior FROM adtech_config.projection_binding WHERE tenant_id=p_tenant AND generation=p_generation;
 IF NOT FOUND OR prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'missing or conflicting projection binding' USING ERRCODE='23514';
 END IF;
 -- Correlate the asserted count with the immutable registered bytes. A
 -- trusted SQL caller may still assert remote verification; this check is
 -- not proof of canonical semantics or a remote transaction.
 SELECT jsonb_array_length(convert_from(canonical_bytes,'UTF8')::jsonb->'routes') INTO STRICT expected_count
 FROM adtech_config.snapshot WHERE tenant_id=p_tenant AND version=p_snapshot;
 IF expected_count IS DISTINCT FROM p_count THEN
  RAISE EXCEPTION 'projection confirmation count mismatch' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.projection_confirmation(tenant_id,generation,route_count)
 VALUES(p_tenant,p_generation,p_count) ON CONFLICT(tenant_id,generation) DO NOTHING;
 SELECT route_count INTO STRICT recorded FROM adtech_config.projection_confirmation WHERE tenant_id=p_tenant AND generation=p_generation;
 IF recorded IS DISTINCT FROM p_count THEN RAISE EXCEPTION 'projection confirmation conflict' USING ERRCODE='23505'; END IF;
 RETURN p_generation;
END $$;
ALTER FUNCTION adtech_config.confirm_projection(text,bigint,text,text,integer) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.confirm_projection(text,bigint,text,text,integer) FROM PUBLIC;

CREATE FUNCTION adtech_config.read_current_projection_confirmation(p_tenant text)
 RETURNS TABLE(generation bigint,snapshot_version text,runtime_version text,route_count integer)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT b.generation,b.snapshot_version,b.runtime_version,c.route_count FROM adtech_config.publication_head h
 JOIN adtech_config.projection_binding b ON b.tenant_id=h.tenant_id AND b.generation=h.generation
 JOIN adtech_config.projection_confirmation c ON c.tenant_id=b.tenant_id AND c.generation=b.generation
 WHERE h.tenant_id=p_tenant
$$;
ALTER FUNCTION adtech_config.read_current_projection_confirmation(text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_current_projection_confirmation(text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_projection_reconciler;
GRANT EXECUTE ON FUNCTION adtech_config.bind_projection(text,bigint,text,text),adtech_config.confirm_projection(text,bigint,text,text,integer) TO adtech_config_projection_reconciler;
GRANT EXECUTE ON FUNCTION adtech_config.read_current_projection_confirmation(text) TO adtech_config_reader;
COMMIT;
