-- Read-only candidate discovery; each release is revalidated by the
-- authoritative reclaim functions in a separate transaction. The caller
-- is a trusted worker, not an authenticated tenant-facing API.
BEGIN;
CREATE INDEX delivery_authorization_expiry_idx
 ON adtech_budget.delivery_authorization(expires_at,tenant_id,auction_id,impression_id);
CREATE FUNCTION adtech_budget.list_reclaim_candidates(p_tenant text,p_limit integer)
 RETURNS TABLE(tenant_id text,auction_id text,impression_id text,kind text,authorization_id uuid)
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE cutoff timestamptz:=clock_timestamp();
BEGIN
 IF p_tenant IS NULL OR length(p_tenant) NOT BETWEEN 1 AND 128 OR
    p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100 THEN
  RAISE EXCEPTION 'invalid reclaim query bounds' USING ERRCODE='23514';
 END IF;
 RETURN QUERY
 SELECT q.tenant_id,q.auction_id,q.impression_id,q.kind,q.authorization_id
 FROM (
  SELECT l.tenant_id,l.auction_id,l.impression_id,'unissued'::text AS kind,NULL::uuid AS authorization_id,l.deadline AS due
  FROM adtech_budget.reservation_lease l
  JOIN adtech_budget.reservation r USING(tenant_id,auction_id,impression_id)
  WHERE l.tenant_id=p_tenant AND l.deadline<=cutoff AND r.state='reserved'
   AND NOT EXISTS(SELECT 1 FROM adtech_budget.delivery_authorization g
     WHERE g.tenant_id=l.tenant_id AND g.auction_id=l.auction_id AND g.impression_id=l.impression_id)
  UNION ALL
  SELECT g.tenant_id,g.auction_id,g.impression_id,'issued'::text,g.authorization_id,g.expires_at
  FROM adtech_budget.delivery_authorization g
  JOIN adtech_budget.reservation r USING(tenant_id,auction_id,impression_id)
  WHERE g.tenant_id=p_tenant AND g.expires_at<=cutoff AND r.state='reserved'
 ) q
 ORDER BY q.due,q.auction_id,q.impression_id,q.kind
 LIMIT p_limit;
END $$;
ALTER FUNCTION adtech_budget.list_reclaim_candidates(text,integer) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.list_reclaim_candidates(text,integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.list_reclaim_candidates(text,integer) TO adtech_budget_reclaimer;
COMMIT;
