-- Read-only operational evidence audit; run as adtech_budget_auditor
-- after migration 0010. One statement = one MVCC snapshot.
-- Empty result means no drift in these persisted relationships, NOT proof
-- of genuine impressions, cryptographic verification, or external settlement.
-- Historical policy-bound journal entries before cutover may lack evidence;
-- they are reported for review, not automatically treated as invalid charges.
WITH evidence AS (
 SELECT e.tenant_id,e.auction_id,e.impression_id,e.event_id,e.authorization_id,
   e.publisher_id AS evidence_publisher,e.fee_bps AS evidence_fee,
   e.occurred_at,e.accepted_at,
   g.authorization_id AS grant_id,g.issued_at,g.expires_at,g.config_version AS grant_config,g.ttl_seconds AS grant_ttl,
   d.bidder_id,d.bid_id,d.campaign_id,d.contract_version,d.currency,d.price_micro_cpm,d.config_version AS decision_config,
   b.bidder_id AS bound_bidder,b.bid_id AS bound_bid,
   r.state AS reservation_state,r.campaign_id AS reserved_campaign,r.contract_version AS reserved_contract,
   r.currency AS reserved_currency,r.amount_nano AS reserved_amount,
   pb.authorization_id AS policy_binding_id,pb.tenant_id AS policy_tenant,pb.config_version AS policy_config,
   pb.bidder_id AS policy_bidder,pb.campaign_id AS policy_campaign,pb.contract_version AS policy_contract,
   p.publisher_id AS policy_publisher,p.fee_bps AS policy_fee,p.ttl_seconds AS policy_ttl,
   j.event_id AS journal_event,j.auction_id AS journal_auction,j.impression_id AS journal_impression,
   j.campaign_id AS journal_campaign,j.contract_version AS journal_contract,j.currency AS journal_currency,
   j.amount_nano AS journal_amount,j.publisher_id AS journal_publisher,j.fee_bps AS journal_fee,
   j.fee_nano,j.publisher_nano
 FROM adtech_budget.impression_evidence e
 LEFT JOIN adtech_budget.delivery_authorization g USING(tenant_id,auction_id,impression_id)
 LEFT JOIN adtech_budget.auction_decision d USING(tenant_id,auction_id,impression_id)
 LEFT JOIN adtech_budget.candidate_binding b USING(tenant_id,auction_id,impression_id)
 LEFT JOIN adtech_budget.reservation r USING(tenant_id,auction_id,impression_id)
 LEFT JOIN adtech_budget.delivery_policy_binding pb ON pb.authorization_id=e.authorization_id
 LEFT JOIN adtech_budget.delivery_policy p ON (p.tenant_id,p.config_version,p.bidder_id,p.campaign_id,p.contract_version)
    =(pb.tenant_id,pb.config_version,pb.bidder_id,pb.campaign_id,pb.contract_version)
 LEFT JOIN adtech_budget.journal j ON j.tenant_id=e.tenant_id AND j.event_id=e.event_id
), findings AS (
 SELECT 'EVIDENCE_AUTHORIZATION_MISMATCH'::text AS code,tenant_id,auction_id,impression_id,event_id
 FROM evidence WHERE grant_id IS DISTINCT FROM authorization_id OR bidder_id IS NULL
 OR grant_config IS DISTINCT FROM decision_config OR bound_bidder IS DISTINCT FROM bidder_id OR bound_bid IS DISTINCT FROM bid_id
 OR reservation_state IS DISTINCT FROM 'consumed'
 OR reserved_campaign IS DISTINCT FROM campaign_id OR reserved_contract IS DISTINCT FROM contract_version
 OR reserved_currency IS DISTINCT FROM currency OR reserved_amount IS DISTINCT FROM price_micro_cpm
 UNION ALL
 SELECT 'EVIDENCE_POLICY_MISMATCH',tenant_id,auction_id,impression_id,event_id
 FROM evidence WHERE policy_binding_id IS NULL OR policy_tenant IS DISTINCT FROM tenant_id
 OR policy_config IS DISTINCT FROM decision_config OR policy_bidder IS DISTINCT FROM bidder_id
 OR policy_campaign IS DISTINCT FROM campaign_id OR policy_contract IS DISTINCT FROM contract_version
 OR policy_publisher IS DISTINCT FROM evidence_publisher OR policy_fee IS DISTINCT FROM evidence_fee
 OR policy_ttl IS DISTINCT FROM grant_ttl
 UNION ALL
 SELECT 'EVIDENCE_TIME_MISMATCH',tenant_id,auction_id,impression_id,event_id
 FROM evidence WHERE grant_id IS NULL OR NOT isfinite(occurred_at) OR NOT isfinite(accepted_at)
 OR occurred_at<issued_at OR occurred_at>accepted_at OR accepted_at>=expires_at
 UNION ALL
 SELECT 'EVIDENCE_JOURNAL_MISMATCH',tenant_id,auction_id,impression_id,event_id
 FROM evidence WHERE journal_event IS NULL OR journal_auction IS DISTINCT FROM auction_id
 OR journal_impression IS DISTINCT FROM impression_id OR journal_campaign IS DISTINCT FROM campaign_id
 OR journal_contract IS DISTINCT FROM contract_version OR journal_currency IS DISTINCT FROM currency
 OR journal_amount IS DISTINCT FROM price_micro_cpm OR journal_publisher IS DISTINCT FROM evidence_publisher
 OR journal_fee IS DISTINCT FROM evidence_fee
 OR fee_nano::numeric IS DISTINCT FROM floor(journal_amount::numeric*evidence_fee/10000)
 OR publisher_nano::numeric IS DISTINCT FROM journal_amount::numeric-fee_nano::numeric
 UNION ALL
 SELECT 'POLICY_BOUND_JOURNAL_WITHOUT_EVIDENCE',j.tenant_id,j.auction_id,j.impression_id,j.event_id
 FROM adtech_budget.journal j
 JOIN adtech_budget.delivery_authorization g USING(tenant_id,auction_id,impression_id)
 JOIN adtech_budget.delivery_policy_binding pb ON pb.tenant_id=g.tenant_id AND pb.authorization_id=g.authorization_id
 LEFT JOIN adtech_budget.impression_evidence e ON e.tenant_id=j.tenant_id AND e.event_id=j.event_id
 WHERE e.event_id IS NULL
)
SELECT code,tenant_id,auction_id,impression_id,event_id FROM findings
ORDER BY code,tenant_id,auction_id,impression_id,event_id;
