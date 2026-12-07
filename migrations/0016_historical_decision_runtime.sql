-- V0.3 only. Discover the immutable runtime identity of one committed
-- decision without exposing winner, financial records, or trading writes.
BEGIN;
CREATE ROLE adtech_budget_decision_runtime_reader
 NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;

CREATE FUNCTION adtech_budget.read_decision_runtime(
 p_tenant text,p_auction text,p_impression text,p_currency text,p_floor bigint
) RETURNS TABLE(runtime_version text)
 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE d adtech_budget.auction_decision%ROWTYPE;
BEGIN
 IF p_tenant IS NULL OR octet_length(p_tenant) NOT BETWEEN 1 AND 128 OR btrim(p_tenant)<>p_tenant OR
    p_auction IS NULL OR octet_length(p_auction) NOT BETWEEN 1 AND 128 OR btrim(p_auction)<>p_auction OR
    p_impression IS NULL OR octet_length(p_impression) NOT BETWEEN 1 AND 128 OR btrim(p_impression)<>p_impression OR
    p_currency IS NULL OR p_currency COLLATE "C" !~ '^[A-Z]{3}$' OR p_floor IS NULL OR p_floor<0 THEN
   RAISE EXCEPTION 'invalid decision recovery identity' USING ERRCODE='23514';
 END IF;
 SELECT * INTO d FROM adtech_budget.auction_decision
 WHERE tenant_id=p_tenant AND auction_id=p_auction AND impression_id=p_impression;
 IF NOT FOUND THEN RETURN; END IF;
 IF d.currency IS DISTINCT FROM p_currency OR d.floor_micro_cpm IS DISTINCT FROM p_floor THEN
   RAISE EXCEPTION 'auction request identity conflict' USING ERRCODE='23505';
 END IF;
 -- Legacy opaque configuration IDs remain immutable but cannot be used
 -- for registered runtime restore. Never turn a present row into absence.
 IF d.config_version COLLATE "C" !~ '^runtime-sha256:[0-9a-f]{64}$' THEN
   RAISE EXCEPTION 'decision has unsupported runtime identity' USING ERRCODE='23514';
 END IF;
 RETURN QUERY SELECT d.config_version;
END $$;
ALTER FUNCTION adtech_budget.read_decision_runtime(text,text,text,text,bigint) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.read_decision_runtime(text,text,text,text,bigint) FROM PUBLIC;
GRANT USAGE ON SCHEMA adtech_budget TO adtech_budget_decision_runtime_reader;
GRANT EXECUTE ON FUNCTION adtech_budget.read_decision_runtime(text,text,text,text,bigint) TO adtech_budget_decision_runtime_reader;
COMMIT;
