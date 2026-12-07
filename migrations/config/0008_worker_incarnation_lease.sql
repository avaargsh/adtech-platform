-- Control-only lease evidence, not a source transaction grant or authenticated heartbeat.
BEGIN;
CREATE ROLE adtech_config_worker_lease_controller NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE adtech_config_worker_lease_reader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE TABLE adtech_config.worker_incarnation_lease (
 tenant_id text COLLATE "C" NOT NULL,
 generation bigint NOT NULL,
 worker_id text COLLATE "C" NOT NULL,
 lease_id text COLLATE "C" NOT NULL CHECK (lease_id ~ '^[A-Za-z0-9_.:-]{1,128}$'),
 revision bigint NOT NULL CHECK (revision>0),
 initial_ttl integer NOT NULL CHECK (initial_ttl BETWEEN 1 AND 60),
 issued_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL CHECK (expires_at>issued_at),
 revoked_at timestamptz,
 PRIMARY KEY (tenant_id,generation,worker_id),
 UNIQUE (tenant_id,lease_id),
 FOREIGN KEY (tenant_id,generation,worker_id)
 REFERENCES adtech_config.runtime_activation_worker(tenant_id,generation,worker_id)
);
ALTER TABLE adtech_config.worker_incarnation_lease OWNER TO adtech_config_owner;
REVOKE ALL ON adtech_config.worker_incarnation_lease FROM PUBLIC;

-- Same tenant lock as activation. Never use desired generation as effective.
CREATE FUNCTION adtech_config.lock_worker_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text)
 RETURNS void LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF current_setting('transaction_isolation') <> 'read committed' THEN
  RAISE EXCEPTION 'worker lease requires read committed' USING ERRCODE='25001';
 END IF;
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_worker IS NULL OR p_worker COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_lease IS NULL OR p_lease COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid worker lease identity' USING ERRCODE='23514';
 END IF;
 PERFORM 1 FROM adtech_config.publication_head WHERE tenant_id=p_tenant FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'missing tenant head' USING ERRCODE='40001'; END IF;
END $$;
ALTER FUNCTION adtech_config.lock_worker_lease(text,bigint,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.lock_worker_lease(text,bigint,text,text) FROM PUBLIC;

CREATE FUNCTION adtech_config.require_effective_lease_worker(p_tenant text,p_generation bigint,p_worker text)
 RETURNS void LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM adtech_config.effective_runtime_head h
 JOIN adtech_config.runtime_activation_worker w USING(tenant_id,generation)
 WHERE h.tenant_id=p_tenant AND h.generation=p_generation AND w.worker_id=p_worker) THEN
  RAISE EXCEPTION 'worker not selected effective' USING ERRCODE='40001';
 END IF;
END $$;
ALTER FUNCTION adtech_config.require_effective_lease_worker(text,bigint,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.require_effective_lease_worker(text,bigint,text) FROM PUBLIC;

CREATE FUNCTION adtech_config.issue_worker_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_ttl integer)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE prior adtech_config.worker_incarnation_lease%ROWTYPE; observed timestamptz;
BEGIN
 IF p_ttl IS NULL OR p_ttl NOT BETWEEN 1 AND 60 THEN RAISE EXCEPTION 'invalid TTL' USING ERRCODE='23514'; END IF;
 PERFORM adtech_config.lock_worker_lease(p_tenant,p_generation,p_worker,p_lease);
 PERFORM adtech_config.require_effective_lease_worker(p_tenant,p_generation,p_worker);
 observed:=clock_timestamp();
 SELECT * INTO prior FROM adtech_config.worker_incarnation_lease
 WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 IF FOUND THEN
  IF prior.lease_id=p_lease AND prior.initial_ttl=p_ttl AND prior.revision=1
   AND prior.revoked_at IS NULL AND prior.expires_at>observed THEN RETURN 1; END IF;
  RAISE EXCEPTION 'lease cannot be reissued' USING ERRCODE='40001';
 END IF;
 INSERT INTO adtech_config.worker_incarnation_lease(tenant_id,generation,worker_id,lease_id,revision,initial_ttl,issued_at,expires_at)
 VALUES(p_tenant,p_generation,p_worker,p_lease,1,p_ttl,observed,observed+make_interval(secs=>p_ttl));
 RETURN 1;
END $$;
ALTER FUNCTION adtech_config.issue_worker_lease(text,bigint,text,text,integer) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.issue_worker_lease(text,bigint,text,text,integer) FROM PUBLIC;

CREATE FUNCTION adtech_config.renew_worker_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_revision bigint,p_ttl integer)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE observed timestamptz; next_revision bigint;
BEGIN
 IF p_ttl IS NULL OR p_ttl NOT BETWEEN 1 AND 60 OR p_revision IS NULL OR p_revision<=0 THEN RAISE EXCEPTION 'invalid renewal' USING ERRCODE='23514'; END IF;
 PERFORM adtech_config.lock_worker_lease(p_tenant,p_generation,p_worker,p_lease);
 PERFORM adtech_config.require_effective_lease_worker(p_tenant,p_generation,p_worker);
 observed:=clock_timestamp();
 UPDATE adtech_config.worker_incarnation_lease SET revision=revision+1,expires_at=observed+make_interval(secs=>p_ttl)
 WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker
 AND lease_id=p_lease AND revision=p_revision AND revoked_at IS NULL AND expires_at>observed
 RETURNING revision INTO next_revision;
 IF NOT FOUND THEN RAISE EXCEPTION 'stale or terminal lease' USING ERRCODE='40001'; END IF;
 RETURN next_revision;
END $$;
ALTER FUNCTION adtech_config.renew_worker_lease(text,bigint,text,text,bigint,integer) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.renew_worker_lease(text,bigint,text,text,bigint,integer) FROM PUBLIC;

CREATE FUNCTION adtech_config.revoke_worker_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_revision bigint)
 RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE next_revision bigint;
BEGIN
 IF p_revision IS NULL OR p_revision<=0 THEN RAISE EXCEPTION 'invalid revocation' USING ERRCODE='23514'; END IF;
 PERFORM adtech_config.lock_worker_lease(p_tenant,p_generation,p_worker,p_lease);
 UPDATE adtech_config.worker_incarnation_lease SET revision=revision+1,revoked_at=clock_timestamp()
 WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker
 AND lease_id=p_lease AND revision=p_revision AND revoked_at IS NULL
 RETURNING revision INTO next_revision;
 IF NOT FOUND THEN RAISE EXCEPTION 'stale or revoked lease' USING ERRCODE='40001'; END IF;
 RETURN next_revision;
END $$;
ALTER FUNCTION adtech_config.revoke_worker_lease(text,bigint,text,text,bigint) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.revoke_worker_lease(text,bigint,text,text,bigint) FROM PUBLIC;

-- A current read is observational only. Refuse old MVCC snapshots.
CREATE FUNCTION adtech_config.worker_lease_live(p_tenant text,p_generation bigint,p_worker text,p_lease text)
 RETURNS boolean LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF current_setting('transaction_isolation') <> 'read committed' THEN
  RAISE EXCEPTION 'worker lease read requires read committed' USING ERRCODE='25001';
 END IF;
 RETURN EXISTS(SELECT 1 FROM adtech_config.worker_incarnation_lease l
 JOIN adtech_config.effective_runtime_head h USING(tenant_id,generation)
 WHERE l.tenant_id=p_tenant AND l.generation=p_generation AND l.worker_id=p_worker
 AND l.lease_id=p_lease AND l.revoked_at IS NULL AND l.expires_at>clock_timestamp());
END $$;
ALTER FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_worker_lease_controller,adtech_config_worker_lease_reader;
GRANT EXECUTE ON FUNCTION adtech_config.issue_worker_lease(text,bigint,text,text,integer),
 adtech_config.renew_worker_lease(text,bigint,text,text,bigint,integer),
 adtech_config.revoke_worker_lease(text,bigint,text,text,bigint) TO adtech_config_worker_lease_controller;
GRANT EXECUTE ON FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) TO adtech_config_worker_lease_reader;
COMMIT;
