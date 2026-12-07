-- Add cyclic, bounded advisory discovery. This is a process-local scan
-- cursor, not a durable claim or an authorization. Monetary transitions
-- still use the existing locked reclaim functions.
BEGIN;
CREATE FUNCTION adtech_budget.list_reclaim_candidates_rotated(p_tenant text,p_limit integer,p_after_due timestamptz,p_after_auction text,p_after_impression text,p_after_kind text)
 RETURNS TABLE(tenant_id text,auction_id text,impression_id text,kind text,authorization_id uuid,due_at timestamptz)
 LANGUAGE plpgsql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
DECLARE cutoff timestamptz:=clock_timestamp();
BEGIN
 IF p_tenant IS NULL OR length(p_tenant) NOT BETWEEN 1 AND 128 OR
    p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100 THEN
  RAISE EXCEPTION 'invalid reclaim query bounds' USING ERRCODE='23514';
 END IF;
 IF p_after_due IS NULL THEN
  IF p_after_auction IS NOT NULL OR p_after_impression IS NOT NULL OR p_after_kind IS NOT NULL THEN
   RAISE EXCEPTION 'partial reclaim cursor' USING ERRCODE='23514';
  END IF;
 ELSE
  IF NOT isfinite(p_after_due) OR p_after_auction IS NULL OR length(p_after_auction) NOT BETWEEN 1 AND 128
     OR p_after_impression IS NULL OR length(p_after_impression) NOT BETWEEN 1 AND 128
     OR p_after_kind IS NULL OR p_after_kind NOT IN ('issued','unissued') THEN
   RAISE EXCEPTION 'invalid reclaim cursor' USING ERRCODE='23514';
  END IF;
 END IF;
 RETURN QUERY
 SELECT q.tenant_id,q.auction_id,q.impression_id,q.kind,q.authorization_id,q.due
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
 ORDER BY CASE WHEN p_after_due IS NULL OR
   (q.due,q.auction_id,q.impression_id,q.kind) >
   (p_after_due,p_after_auction,p_after_impression,p_after_kind) THEN 0 ELSE 1 END,
   q.due,q.auction_id,q.impression_id,q.kind
 LIMIT p_limit;
END $$;

ALTER FUNCTION adtech_budget.list_reclaim_candidates_rotated(text,integer,timestamptz,text,text,text) OWNER TO adtech_budget_owner;
REVOKE ALL ON FUNCTION adtech_budget.list_reclaim_candidates_rotated(text,integer,timestamptz,text,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION adtech_budget.list_reclaim_candidates_rotated(text,integer,timestamptz,text,text,text) TO adtech_budget_reclaimer;

-- Retain the original oldest-first API; share the eligibility definition.
CREATE OR REPLACE FUNCTION adtech_budget.list_reclaim_candidates(p_tenant text,p_limit integer)
 RETURNS TABLE(tenant_id text,auction_id text,impression_id text,kind text,authorization_id uuid)
 LANGUAGE sql SECURITY DEFINER SET search_path TO pg_catalog,pg_temp AS $$
 SELECT q.tenant_id,q.auction_id,q.impression_id,q.kind,q.authorization_id
 FROM adtech_budget.list_reclaim_candidates_rotated(p_tenant,p_limit,NULL,NULL,NULL,NULL) q
 ORDER BY q.due_at,q.auction_id,q.impression_id,q.kind
$$;
COMMIT;
