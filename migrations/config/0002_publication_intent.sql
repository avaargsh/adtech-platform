-- Independent control DB; desired publication is NOT runtime activation.
BEGIN;
CREATE ROLE adtech_config_publisher NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_config.publication_head (
 tenant_id text COLLATE "C" PRIMARY KEY CHECK (tenant_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 generation bigint NOT NULL CHECK (generation>=0)
);
CREATE TABLE adtech_config.publication_intent (
 tenant_id text COLLATE "C" NOT NULL REFERENCES adtech_config.publication_head(tenant_id),
 operation_id text COLLATE "C" NOT NULL CHECK (operation_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 expected_generation bigint NOT NULL CHECK (expected_generation>=0),
 generation bigint NOT NULL CHECK (generation>0 AND generation-1=expected_generation),
 version text COLLATE "C" NOT NULL,
 requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (tenant_id,operation_id),
 UNIQUE (tenant_id,generation),
 FOREIGN KEY (tenant_id,version) REFERENCES adtech_config.snapshot(tenant_id,version)
);
ALTER TABLE adtech_config.publication_head OWNER TO adtech_config_owner;
ALTER TABLE adtech_config.publication_intent OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.publication_head,adtech_config.publication_intent FROM PUBLIC;
CREATE TRIGGER publication_intent_immutable BEFORE UPDATE OR DELETE ON adtech_config.publication_intent
 FOR EACH ROW EXECUTE FUNCTION adtech_config.reject_snapshot_mutation();

CREATE FUNCTION adtech_config.request_publication(p_tenant text,p_operation text,p_expected bigint,p_version text)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE current_generation bigint; prior adtech_config.publication_intent%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_expected IS NULL OR p_expected<0
 OR p_version IS NULL OR p_version COLLATE "C" !~ '^sha256:[0-9a-f]{64}$' THEN
  RAISE EXCEPTION 'invalid publication identity' USING ERRCODE='23514';
 END IF;
 INSERT INTO adtech_config.publication_head VALUES(p_tenant,0) ON CONFLICT(tenant_id) DO NOTHING;
 SELECT generation INTO STRICT current_generation FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 -- Check exact historical operation before comparing the current fence.
 SELECT * INTO prior FROM adtech_config.publication_intent WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF FOUND THEN
  IF prior.expected_generation IS DISTINCT FROM p_expected OR prior.version IS DISTINCT FROM p_version THEN
   RAISE EXCEPTION 'publication operation conflict' USING ERRCODE='23505';
  END IF;
  RETURN prior.generation;
 END IF;
 IF current_generation<>p_expected THEN RAISE EXCEPTION 'stale publication generation' USING ERRCODE='40001'; END IF;
 IF current_generation=9223372036854775807 THEN RAISE EXCEPTION 'publication generation exhausted' USING ERRCODE='22003'; END IF;
 INSERT INTO adtech_config.publication_intent(tenant_id,operation_id,expected_generation,generation,version)
 VALUES(p_tenant,p_operation,p_expected,current_generation+1,p_version);
 UPDATE adtech_config.publication_head SET generation=current_generation+1 WHERE tenant_id=p_tenant;
 RETURN current_generation+1;
END $$;
ALTER FUNCTION adtech_config.request_publication(text,text,bigint,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.request_publication(text,text,bigint,text) FROM PUBLIC;
CREATE FUNCTION adtech_config.read_desired_publication(p_tenant text)
 RETURNS TABLE(generation bigint,version text) LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT i.generation,i.version FROM adtech_config.publication_head h
 JOIN adtech_config.publication_intent i ON i.tenant_id=h.tenant_id AND i.generation=h.generation
 WHERE h.tenant_id=p_tenant
$$;
ALTER FUNCTION adtech_config.read_desired_publication(text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_desired_publication(text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_publisher;
GRANT EXECUTE ON FUNCTION adtech_config.request_publication(text,text,bigint,text) TO adtech_config_publisher;
GRANT EXECUTE ON FUNCTION adtech_config.read_desired_publication(text) TO adtech_config_reader;
COMMIT;
