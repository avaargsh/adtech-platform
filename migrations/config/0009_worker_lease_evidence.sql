-- Control-side observational evidence only. No grant or source authority.
BEGIN;
CREATE ROLE adtech_config_worker_lease_evidence_reader NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE FUNCTION adtech_config.read_worker_lease_evidence(p_tenant text,p_generation bigint,p_worker text,p_lease text)
 RETURNS TABLE(tenant_id text,generation bigint,worker_id text,lease_id text,revision bigint,
  snapshot_version text,runtime_version text,activation_operation_id text,remaining_ms integer)
 LANGUAGE plpgsql VOLATILE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
BEGIN
 IF current_setting('transaction_isolation') <> 'read committed' THEN
  RAISE EXCEPTION 'worker lease evidence requires read committed' USING ERRCODE='25001';
 END IF;
 IF p_tenant IS NULL OR p_tenant COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_generation IS NULL OR p_generation<=0
 OR p_worker IS NULL OR p_worker COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$'
 OR p_lease IS NULL OR p_lease COLLATE "C" !~ '^[A-Za-z0-9_.:-]{1,128}$' THEN
  RAISE EXCEPTION 'invalid worker lease evidence identity' USING ERRCODE='23514';
 END IF;
 -- One clock sample and one committed snapshot for the whole tuple.
 -- Do not refresh the lifetime on read, round upward, or cap an invalid
 -- out-of-range deadline to a newly usable 60-second interval.
 RETURN QUERY
 WITH observed AS MATERIALIZED (SELECT clock_timestamp() AS ts)
 SELECT l.tenant_id,l.generation,l.worker_id,l.lease_id,l.revision,a.snapshot_version,a.runtime_version,a.operation_id,
  floor(extract(epoch FROM (l.expires_at-o.ts))*1000)::integer
 FROM adtech_config.worker_incarnation_lease l
 JOIN adtech_config.effective_runtime_head h ON h.tenant_id=l.tenant_id AND h.generation=l.generation
 JOIN adtech_config.runtime_activation a ON a.tenant_id=h.tenant_id AND a.generation=h.generation
 JOIN adtech_config.runtime_activation_worker w ON w.tenant_id=a.tenant_id AND w.generation=a.generation AND w.worker_id=l.worker_id
 CROSS JOIN observed o
 WHERE l.tenant_id=p_tenant AND l.generation=p_generation AND l.worker_id=p_worker AND l.lease_id=p_lease
 AND l.revoked_at IS NULL AND l.issued_at<=o.ts
 AND l.expires_at>=o.ts+interval '1 millisecond' AND l.expires_at<=o.ts+interval '60 seconds';
END $$;
ALTER FUNCTION adtech_config.read_worker_lease_evidence(text,bigint,text,text) OWNER TO adtech_config_owner;
REVOKE ALL ON FUNCTION adtech_config.read_worker_lease_evidence(text,bigint,text,text) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_config TO adtech_config_worker_lease_evidence_reader;
GRANT EXECUTE ON FUNCTION adtech_config.read_worker_lease_evidence(text,bigint,text,text) TO adtech_config_worker_lease_evidence_reader;
COMMIT;
