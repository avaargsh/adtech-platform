-- AD-REC-003b: source-local projection state only, NOT admission authority.
-- No old claim, decision, reserve, history or billing function changes.
BEGIN;
CREATE ROLE adtech_budget_lease_projector NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
-- Pending identities have NO source schema or function access in this slice.
CREATE ROLE adtech_budget_leased_trader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

CREATE TABLE adtech_budget.source_worker_lease (
 tenant_id text NOT NULL,
 generation bigint NOT NULL,
 worker_id text NOT NULL,
 lease_id text NOT NULL,
 login_name text,
 login_oid oid,
 revision bigint NOT NULL DEFAULT 0 CHECK(revision>=0),
 deadline timestamptz,
 revoked_at timestamptz,
 challenge_id uuid,
 challenge_started_at timestamptz,
 PRIMARY KEY(tenant_id,generation,worker_id),
 UNIQUE(tenant_id,lease_id),
 UNIQUE(login_name),
 UNIQUE(login_oid),
 FOREIGN KEY(tenant_id,generation) REFERENCES adtech_budget.auction_admission_epoch(tenant_id,generation),
 CHECK ((login_name IS NULL)=(login_oid IS NULL)),
 CHECK (login_name IS NOT NULL OR (revoked_at IS NOT NULL AND revision=0)),
 CHECK ((revision=0)=(deadline IS NULL)),
 CHECK ((challenge_id IS NULL)=(challenge_started_at IS NULL)),
 CHECK (revoked_at IS NULL OR challenge_id IS NULL)
);
CREATE TABLE adtech_budget.source_worker_lease_receipt (
 tenant_id text NOT NULL,
 operation_id text NOT NULL,
 generation bigint NOT NULL,
 worker_id text NOT NULL,
 lease_id text NOT NULL,
 kind text NOT NULL CHECK(kind IN ('PROJECT','REVOKE')),
 expected_revision bigint NOT NULL CHECK(expected_revision>=0),
 revision bigint NOT NULL CHECK(revision>=0),
 challenge_id uuid,
 remaining_ms integer,
 deadline timestamptz,
 PRIMARY KEY(tenant_id,operation_id),
 FOREIGN KEY(tenant_id,generation,worker_id) REFERENCES adtech_budget.source_worker_lease(tenant_id,generation,worker_id),
 CHECK ((kind='PROJECT' AND revision>expected_revision AND challenge_id IS NOT NULL AND remaining_ms IS NOT NULL AND remaining_ms BETWEEN 1001 AND 60000 AND deadline IS NOT NULL)
 OR (kind='REVOKE' AND revision=expected_revision AND challenge_id IS NULL AND remaining_ms IS NULL AND deadline IS NULL))
);
ALTER TABLE adtech_budget.source_worker_lease OWNER TO adtech_budget_owner;
ALTER TABLE adtech_budget.source_worker_lease_receipt OWNER TO adtech_budget_owner;
REVOKE ALL ON adtech_budget.source_worker_lease,adtech_budget.source_worker_lease_receipt FROM PUBLIC;
CREATE TRIGGER source_worker_lease_receipt_immutable BEFORE UPDATE OR DELETE ON adtech_budget.source_worker_lease_receipt
 FOR EACH ROW EXECUTE FUNCTION adtech_budget.reject_journal_mutation();

-- Shared lock with source epoch, claim and record. Validate the immutable
-- selected generation, including for historical exact operation retries.
CREATE FUNCTION adtech_budget.source_lease_epoch(p_tenant text,p_generation bigint,p_worker text,p_lease text)
 RETURNS adtech_budget.auction_admission_epoch LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_worker IS NULL OR p_worker COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_lease IS NULL OR p_lease COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid source lease identity' USING ERRCODE='23514';
 END IF;
 PERFORM adtech_budget.lock_auction_admission(p_tenant);
 SELECT * INTO e FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant AND generation=p_generation;
 IF NOT FOUND OR NOT p_worker=ANY(e.worker_ids) THEN
  RAISE EXCEPTION 'source selected worker absent' USING ERRCODE='40001';
 END IF;
 RETURN e;
END $$;
ALTER FUNCTION adtech_budget.source_lease_epoch(text,bigint,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.source_lease_epoch(text,bigint,text,text) FROM PUBLIC;

-- This checks a trusted provisioner's pending login, not remote attestation.
-- No source privileges at all until a separate enforcement migration.
CREATE FUNCTION adtech_budget.source_lease_pending_login(p_login text) RETURNS oid
 LANGUAGE plpgsql SET search_path TO pg_catalog,pg_temp AS $$
DECLARE identity oid;
BEGIN
 IF p_login IS NULL OR octet_length(p_login) NOT BETWEEN 1 AND 63 OR p_login COLLATE "C" !~ '^[A-Za-z0-9_.:-]+$' THEN
  RAISE EXCEPTION 'invalid source lease login' USING ERRCODE='23514';
 END IF;
 SELECT r.oid INTO identity FROM pg_roles r WHERE r.rolname::text=p_login AND r.rolcanlogin
 AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
 AND pg_has_role(r.oid,'adtech_budget_leased_trader','USAGE')
 AND NOT EXISTS(SELECT 1 FROM pg_auth_members am WHERE am.member=r.oid AND am.admin_option)
 AND NOT EXISTS(SELECT 1 FROM pg_roles g WHERE g.oid<>r.oid AND g.rolname<>'adtech_budget_leased_trader' AND pg_has_role(r.oid,g.oid,'MEMBER'))
 AND NOT has_schema_privilege(r.oid,'adtech_budget','USAGE,CREATE')
 AND NOT EXISTS(SELECT 1 FROM pg_proc f WHERE f.pronamespace='adtech_budget'::regnamespace AND has_function_privilege(r.oid,f.oid,'EXECUTE'))
 AND NOT EXISTS(SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_budget'::regnamespace AND t.relkind IN ('r','p','v','m','f','S')
  AND CASE WHEN t.relkind='S' THEN has_sequence_privilege(r.oid,t.oid,'USAGE,SELECT,UPDATE')
  ELSE has_table_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
   OR has_any_column_privilege(r.oid,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END);
 IF NOT FOUND THEN RAISE EXCEPTION 'restricted pending worker login required' USING ERRCODE='42501'; END IF;
 RETURN identity;
END $$;
ALTER FUNCTION adtech_budget.source_lease_pending_login(text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.source_lease_pending_login(text) FROM PUBLIC;

-- A new database-generated challenge replaces any outstanding challenge.
-- Its timestamp never moves on apply/retry; challenge timeout is 5 seconds.
CREATE FUNCTION adtech_budget.begin_source_worker_lease_observation(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_login text,p_expected bigint)
 RETURNS uuid LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE; l adtech_budget.source_worker_lease%ROWTYPE; identity oid; tick timestamptz; token uuid;
BEGIN
 IF p_expected IS NULL OR p_expected<0 THEN RAISE EXCEPTION 'invalid expected source lease revision' USING ERRCODE='23514'; END IF;
 e:=adtech_budget.source_lease_epoch(p_tenant,p_generation,p_worker,p_lease);
 IF p_generation IS DISTINCT FROM (SELECT max(generation) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant) THEN
  RAISE EXCEPTION 'source lease epoch superseded' USING ERRCODE='40001';
 END IF;
 identity:=adtech_budget.source_lease_pending_login(p_login);
 SELECT * INTO l FROM adtech_budget.source_worker_lease WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 tick:=clock_timestamp();
 IF FOUND THEN
  IF l.lease_id IS DISTINCT FROM p_lease OR l.login_oid IS DISTINCT FROM identity OR l.login_name IS DISTINCT FROM p_login
   OR l.revision<>p_expected OR l.revoked_at IS NOT NULL OR (l.deadline IS NOT NULL AND l.deadline<=tick) THEN
   RAISE EXCEPTION 'source lease identity, revision or terminal state conflict' USING ERRCODE='40001';
  END IF;
 ELSE
  IF p_expected<>0 THEN RAISE EXCEPTION 'missing source lease revision' USING ERRCODE='40001'; END IF;
  INSERT INTO adtech_budget.source_worker_lease(tenant_id,generation,worker_id,lease_id,login_name,login_oid)
  VALUES(p_tenant,p_generation,p_worker,p_lease,p_login,identity);
 END IF;
 token:=gen_random_uuid();
 UPDATE adtech_budget.source_worker_lease SET challenge_id=token,challenge_started_at=tick
 WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 RETURN token;
END $$;
ALTER FUNCTION adtech_budget.begin_source_worker_lease_observation(text,bigint,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.begin_source_worker_lease_observation(text,bigint,text,text,text,bigint) FROM PUBLIC;

-- A completed operation receipt is historical, not a statement of liveness.
-- Exact replay never extends a deadline, even after expiry/revoke/cutover.
CREATE FUNCTION adtech_budget.project_source_worker_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_login text,
 p_expected bigint,p_challenge uuid,p_operation text,p_revision bigint,p_snapshot text,p_runtime text,p_activation text,p_remaining_ms integer)
 RETURNS timestamptz LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE; l adtech_budget.source_worker_lease%ROWTYPE;
 prior adtech_budget.source_worker_lease_receipt%ROWTYPE; tick timestamptz; bound timestamptz;
BEGIN
 IF p_expected IS NULL OR p_expected<0 OR p_revision IS NULL OR p_revision<=p_expected OR p_challenge IS NULL
 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_remaining_ms IS NULL OR p_remaining_ms NOT BETWEEN 1001 AND 60000 THEN
  RAISE EXCEPTION 'invalid source lease evidence' USING ERRCODE='23514';
 END IF;
 e:=adtech_budget.source_lease_epoch(p_tenant,p_generation,p_worker,p_lease);
 IF e.snapshot_version IS DISTINCT FROM p_snapshot OR e.runtime_version IS DISTINCT FROM p_runtime OR e.operation_id IS DISTINCT FROM p_activation THEN
  RAISE EXCEPTION 'source lease activation mismatch' USING ERRCODE='23514';
 END IF;
 SELECT * INTO l FROM adtech_budget.source_worker_lease WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 IF NOT FOUND OR l.lease_id IS DISTINCT FROM p_lease OR l.login_name IS DISTINCT FROM p_login THEN
  RAISE EXCEPTION 'source lease identity not bound' USING ERRCODE='40001';
 END IF;
 SELECT * INTO prior FROM adtech_budget.source_worker_lease_receipt WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF FOUND THEN
  IF prior.kind='PROJECT' AND prior.generation=p_generation AND prior.worker_id=p_worker AND prior.lease_id=p_lease
   AND prior.expected_revision=p_expected AND prior.revision=p_revision AND prior.challenge_id=p_challenge AND prior.remaining_ms=p_remaining_ms THEN
   RETURN prior.deadline;
  END IF;
  RAISE EXCEPTION 'source lease operation conflict' USING ERRCODE='23505';
 END IF;
 IF p_generation IS DISTINCT FROM (SELECT max(generation) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=p_tenant)
 OR l.login_oid IS DISTINCT FROM adtech_budget.source_lease_pending_login(p_login) THEN
  RAISE EXCEPTION 'source lease epoch or login superseded' USING ERRCODE='40001';
 END IF;
 tick:=clock_timestamp();
 IF l.revision<>p_expected OR l.revoked_at IS NOT NULL OR (l.deadline IS NOT NULL AND l.deadline<=tick)
 OR l.challenge_id IS DISTINCT FROM p_challenge OR l.challenge_started_at IS NULL
 OR tick<l.challenge_started_at OR tick>=l.challenge_started_at+interval '5 seconds' THEN
  RAISE EXCEPTION 'source lease challenge, CAS or terminal state conflict' USING ERRCODE='40001';
 END IF;
 -- No cross-DB wall-clock comparison. The challenge predates observation.
 -- Floor in control, subtract 1000ms source margin; never start TTL on receipt.
 bound:=l.challenge_started_at+(p_remaining_ms-1000)*interval '1 millisecond';
 IF bound<=tick THEN RAISE EXCEPTION 'source lease evidence already elapsed' USING ERRCODE='40001'; END IF;
 UPDATE adtech_budget.source_worker_lease SET revision=p_revision,deadline=bound,challenge_id=NULL,challenge_started_at=NULL
 WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 INSERT INTO adtech_budget.source_worker_lease_receipt(tenant_id,operation_id,generation,worker_id,lease_id,kind,expected_revision,revision,challenge_id,remaining_ms,deadline)
 VALUES(p_tenant,p_operation,p_generation,p_worker,p_lease,'PROJECT',p_expected,p_revision,p_challenge,p_remaining_ms,bound);
 RETURN bound;
END $$;
ALTER FUNCTION adtech_budget.project_source_worker_lease(text,bigint,text,text,text,bigint,uuid,text,bigint,text,text,text,integer) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.project_source_worker_lease(text,bigint,text,text,text,bigint,uuid,text,bigint,text,text,text,integer) FROM PUBLIC;

-- Revocation may target a selected historical epoch or precede a first
-- challenge. A tombstone never needs a live login or control connection.
CREATE FUNCTION adtech_budget.revoke_source_worker_lease(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_expected bigint,p_operation text)
 RETURNS bigint LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE; l adtech_budget.source_worker_lease%ROWTYPE;
 prior adtech_budget.source_worker_lease_receipt%ROWTYPE; tick timestamptz; present boolean;
BEGIN
 IF p_expected IS NULL OR p_expected<0 OR p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid source lease revocation' USING ERRCODE='23514';
 END IF;
 e:=adtech_budget.source_lease_epoch(p_tenant,p_generation,p_worker,p_lease);
 SELECT * INTO prior FROM adtech_budget.source_worker_lease_receipt WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF FOUND THEN
  IF prior.kind='REVOKE' AND prior.generation=p_generation AND prior.worker_id=p_worker AND prior.lease_id=p_lease AND prior.expected_revision=p_expected THEN
   RETURN prior.revision;
  END IF;
  RAISE EXCEPTION 'source lease operation conflict' USING ERRCODE='23505';
 END IF;
 SELECT * INTO l FROM adtech_budget.source_worker_lease WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 present:=FOUND;
 tick:=clock_timestamp();
 IF present THEN
  IF l.lease_id IS DISTINCT FROM p_lease OR l.revision<>p_expected OR l.revoked_at IS NOT NULL THEN
   RAISE EXCEPTION 'source lease revocation conflict' USING ERRCODE='40001';
  END IF;
  UPDATE adtech_budget.source_worker_lease SET revoked_at=tick,challenge_id=NULL,challenge_started_at=NULL
  WHERE tenant_id=p_tenant AND generation=p_generation AND worker_id=p_worker;
 ELSE
  IF p_expected<>0 THEN RAISE EXCEPTION 'missing source lease revision' USING ERRCODE='40001'; END IF;
  INSERT INTO adtech_budget.source_worker_lease(tenant_id,generation,worker_id,lease_id,revoked_at)
  VALUES(p_tenant,p_generation,p_worker,p_lease,tick);
 END IF;
 INSERT INTO adtech_budget.source_worker_lease_receipt(tenant_id,operation_id,generation,worker_id,lease_id,kind,expected_revision,revision)
 VALUES(p_tenant,p_operation,p_generation,p_worker,p_lease,'REVOKE',p_expected,p_expected);
 RETURN p_expected;
END $$;
ALTER FUNCTION adtech_budget.revoke_source_worker_lease(text,bigint,text,text,bigint,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.revoke_source_worker_lease(text,bigint,text,text,bigint,text) FROM PUBLIC;
-- Read an exact committed operation after an uncertain acknowledgment.
-- This is a receipt, never an assertion that the old grant is still live.
CREATE FUNCTION adtech_budget.read_source_worker_lease_receipt(p_tenant text,p_generation bigint,p_worker text,p_lease text,p_operation text)
 RETURNS TABLE(kind text,expected_revision bigint,revision bigint,deadline timestamptz)
 LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE e adtech_budget.auction_admission_epoch%ROWTYPE; prior adtech_budget.source_worker_lease_receipt%ROWTYPE;
BEGIN
 IF p_operation IS NULL OR p_operation COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid source lease operation' USING ERRCODE='23514';
 END IF;
 e:=adtech_budget.source_lease_epoch(p_tenant,p_generation,p_worker,p_lease);
 SELECT * INTO prior FROM adtech_budget.source_worker_lease_receipt WHERE tenant_id=p_tenant AND operation_id=p_operation;
 IF NOT FOUND THEN RETURN; END IF;
 IF prior.generation IS DISTINCT FROM p_generation OR prior.worker_id IS DISTINCT FROM p_worker OR prior.lease_id IS DISTINCT FROM p_lease THEN
  RAISE EXCEPTION 'source lease operation identity conflict' USING ERRCODE='23505';
 END IF;
 RETURN QUERY SELECT prior.kind,prior.expected_revision,prior.revision,prior.deadline;
END $$;
ALTER FUNCTION adtech_budget.read_source_worker_lease_receipt(text,bigint,text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.read_source_worker_lease_receipt(text,bigint,text,text,text) FROM PUBLIC;

GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_lease_projector;
GRANT EXECUTE ON FUNCTION adtech_budget.begin_source_worker_lease_observation(text,bigint,text,text,text,bigint),
 adtech_budget.project_source_worker_lease(text,bigint,text,text,text,bigint,uuid,text,bigint,text,text,text,integer),
 adtech_budget.revoke_source_worker_lease(text,bigint,text,text,bigint,text),
 adtech_budget.read_source_worker_lease_receipt(text,bigint,text,text,text)
 TO adtech_budget_lease_projector;
COMMIT;
