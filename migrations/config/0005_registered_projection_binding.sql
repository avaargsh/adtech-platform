-- Extend the selected independent control registry (0004); no second
-- manifest byte store. Record the registered path's exact generation link.
BEGIN;
ALTER TABLE adtech_config.projection_binding ADD CONSTRAINT projection_binding_runtime_identity
 UNIQUE(tenant_id,generation,snapshot_version,runtime_version);
ALTER TABLE adtech_config.runtime_manifest ADD CONSTRAINT runtime_manifest_projection_identity
 UNIQUE(tenant_id,runtime_version,snapshot_version);
CREATE TABLE adtech_config.registered_projection_binding (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 snapshot_version text COLLATE "C" NOT NULL,
 runtime_version text COLLATE "C" NOT NULL,
 linked_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant_id,generation),
 FOREIGN KEY(tenant_id,generation,snapshot_version,runtime_version)
  REFERENCES adtech_config.projection_binding(tenant_id,generation,snapshot_version,runtime_version),
 FOREIGN KEY(tenant_id,runtime_version,snapshot_version)
  REFERENCES adtech_config.runtime_manifest(tenant_id,runtime_version,snapshot_version)
);
ALTER TABLE adtech_config.registered_projection_binding OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.registered_projection_binding FROM PUBLIC;
CREATE TRIGGER registered_projection_binding_immutable BEFORE UPDATE OR DELETE ON adtech_config.registered_projection_binding
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

-- Retain the 0004 registered presence check and 0003 publication lock.
-- The binding and link commit atomically. No legacy backfill is inferred.
CREATE OR REPLACE FUNCTION adtech_config.bind_registered_projection(p_tenant text,p_generation bigint,p_snapshot text,p_runtime text)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE bound bigint; prior adtech_config.registered_projection_binding%ROWTYPE;
BEGIN
 IF NOT EXISTS(SELECT 1 FROM adtech_config.runtime_manifest WHERE tenant_id=p_tenant AND runtime_version=p_runtime AND snapshot_version=p_snapshot) THEN
  RAISE EXCEPTION 'missing registered runtime manifest' USING ERRCODE='23514';
 END IF;
 bound:=adtech_config.bind_projection(p_tenant,p_generation,p_snapshot,p_runtime);
 INSERT INTO adtech_config.registered_projection_binding(tenant_id,generation,snapshot_version,runtime_version)
 VALUES(p_tenant,p_generation,p_snapshot,p_runtime) ON CONFLICT(tenant_id,generation) DO NOTHING;
 SELECT * INTO STRICT prior FROM adtech_config.registered_projection_binding WHERE tenant_id=p_tenant AND generation=p_generation;
 IF prior.snapshot_version IS DISTINCT FROM p_snapshot OR prior.runtime_version IS DISTINCT FROM p_runtime THEN
  RAISE EXCEPTION 'registered projection binding conflict' USING ERRCODE='23505';
 END IF;
 RETURN bound;
END $$;
REVOKE ALL ON FUNCTION adtech_config.bind_registered_projection(text,bigint,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.bind_registered_projection(text,bigint,text,text) TO adtech_config_projection_reconciler;

CREATE FUNCTION adtech_config.read_bound_runtime_manifest(p_tenant text,p_generation bigint)
 RETURNS TABLE(snapshot_version text,runtime_version text,manifest_bytes bytea,snapshot_bytes bytea)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT b.snapshot_version,b.runtime_version,m.canonical_bytes,s.canonical_bytes
 FROM adtech_config.registered_projection_binding b
 JOIN adtech_config.runtime_manifest m ON m.tenant_id=b.tenant_id AND m.runtime_version=b.runtime_version AND m.snapshot_version=b.snapshot_version
 JOIN adtech_config.snapshot s ON s.tenant_id=m.tenant_id AND s.version=m.snapshot_version
 WHERE b.tenant_id=p_tenant AND b.generation=p_generation
$$;
ALTER FUNCTION adtech_config.read_bound_runtime_manifest(text,bigint) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_bound_runtime_manifest(text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.read_bound_runtime_manifest(text,bigint) TO adtech_config_runtime_reader;
-- Narrow the existing 0004 target lookup to an explicit registered link.
-- Its signature and restricted grant remain stable.
CREATE OR REPLACE FUNCTION adtech_config.read_registered_binding(p_tenant text,p_generation bigint)
 RETURNS TABLE(snapshot_version text,runtime_version text)
 LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT b.snapshot_version,b.runtime_version FROM adtech_config.registered_projection_binding b
 WHERE b.tenant_id=p_tenant AND b.generation=p_generation
$$;
REVOKE ALL ON FUNCTION adtech_config.read_registered_binding(text,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_config.read_registered_binding(text,bigint) TO adtech_config_runtime_reader;
COMMIT;
