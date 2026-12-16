package demoview

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// All nullable evidence represents absence, never an inferred financial state.
// Integer monetary values remain decimal strings, not JSON numbers.
type TradeDecision struct {
	Currency string `json:"currency"`
	FloorMicroCPM string `json:"floor_micro_cpm"`
	ConfigVersion string `json:"config_version"`
	BidderID *string `json:"bidder_id"`
	BidID *string `json:"bid_id"`
	CampaignID *string `json:"campaign_id"`
	ContractVersion *string `json:"contract_version"`
	PriceMicroCPM *string `json:"price_micro_cpm"`
}
type TradeReservation struct {
	State string `json:"state"`
	AmountNano string `json:"amount_nano"`
	Currency string `json:"currency"`
	CampaignID string `json:"campaign_id"`
	ContractVersion string `json:"contract_version"`
}
type TradeAuthorization struct {
	ConfigVersion string `json:"config_version"`
	IssuedAt time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
}
type TradeImpression struct {
	EventID string `json:"event_id"`
	PublisherID string `json:"publisher_id"`
	OccurredAt time.Time `json:"occurred_at"`
	AcceptedAt time.Time `json:"accepted_at"`
}
type TradeJournal struct {
	EventID string `json:"event_id"`
	CampaignID string `json:"campaign_id"`
	PublisherID string `json:"publisher_id"`
	Currency string `json:"currency"`
	AmountNano string `json:"amount_nano"`
	FeeNano string `json:"fee_nano"`
	PublisherNano string `json:"publisher_nano"`
}
type TradeClaim struct {
	Generation string `json:"generation"`
	WorkerID string `json:"worker_id"`
	ClaimedAt *time.Time `json:"claimed_at"`
}
type TradeResolution struct {
	Reason string `json:"reason"`
	ClosedGeneration string `json:"closed_generation"`
	ResolvedAt time.Time `json:"resolved_at"`
}
type TradeSnapshot struct {
	Scope string `json:"scope"`
	TenantID string `json:"tenant_id"`
	AuctionID string `json:"auction_id"`
	ImpressionID string `json:"impression_id"`
	ObservedAt time.Time `json:"observed_at"`
	Found bool `json:"found"`
	Claim *TradeClaim `json:"claim"`
	Resolution *TradeResolution `json:"resolution"`
	Decision *TradeDecision `json:"decision"`
	Reservation *TradeReservation `json:"reservation"`
	Authorization *TradeAuthorization `json:"authorization"`
	Impression *TradeImpression `json:"impression"`
	Journal *TradeJournal `json:"journal"`
}

func validTradeKey(s string) bool {
	return len(s) >= 1 && len(s) <= 128 && utf8.ValidString(s) &&
		!strings.ContainsRune(s, 0) && strings.Trim(s, " ") == s
}
func (s TradeSnapshot) hasEvidence() bool {
	return s.Claim != nil || s.Resolution != nil || s.Decision != nil ||
		s.Reservation != nil || s.Authorization != nil || s.Impression != nil || s.Journal != nil
}

// A single audit identity guard is shared by both preview readers.
func previewAuditIdentity(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var observed time.Time
	var eligible bool
	err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp(),
 (current_user=session_user AND current_user='preview_auditor' AND r.rolcanlogin AND NOT r.rolsuper
 AND NOT r.rolcreatedb AND NOT r.rolcreaterole AND NOT r.rolreplication AND NOT r.rolbypassrls
 AND pg_has_role(r.oid,'adtech_budget_auditor'::regrole,'USAGE')
 AND NOT EXISTS (SELECT 1 FROM pg_roles g WHERE left(g.rolname::text,14)='adtech_budget_'
 AND g.oid<>r.oid AND g.rolname<>'adtech_budget_auditor' AND pg_has_role(r.oid,g.oid,'MEMBER')))
 FROM pg_roles r WHERE r.rolname=current_user`).Scan(&observed, &eligible)
	if err != nil {
		return time.Time{}, err
	}
	if !eligible {
		return time.Time{}, errors.New("independent preview audit login required")
	}
	return observed.UTC(), nil
}

// All joined relations have a unique tenant/auction/impression key.
// Explicit field allowlist excludes authorization IDs, claim tokens and digests.
const previewTradeSQL = `WITH k AS (
 SELECT 'preview'::text AS tenant_id, $1::text AS auction_id, $2::text AS impression_id
)
SELECT jsonb_build_object(
 'claim', CASE WHEN c.auction_id IS NOT NULL THEN jsonb_build_object('generation',c.generation::text,'worker_id',c.worker_id,'claimed_at',c.claimed_at) END,
 'resolution', CASE WHEN x.auction_id IS NOT NULL THEN jsonb_build_object('reason',x.reason,'closed_generation',x.closed_generation::text,'resolved_at',x.resolved_at) END,
 'decision', CASE WHEN d.auction_id IS NOT NULL THEN jsonb_build_object('currency',d.currency,'floor_micro_cpm',d.floor_micro_cpm::text,'config_version',d.config_version,'bidder_id',d.bidder_id,'bid_id',d.bid_id,'campaign_id',d.campaign_id,'contract_version',d.contract_version,'price_micro_cpm',d.price_micro_cpm::text) END,
 'reservation', CASE WHEN r.auction_id IS NOT NULL THEN jsonb_build_object('state',r.state,'amount_nano',r.amount_nano::text,'currency',r.currency,'campaign_id',r.campaign_id,'contract_version',r.contract_version) END,
 'authorization', CASE WHEN g.auction_id IS NOT NULL THEN jsonb_build_object('config_version',g.config_version,'issued_at',g.issued_at,'expires_at',g.expires_at) END,
 'impression', CASE WHEN e.auction_id IS NOT NULL THEN jsonb_build_object('event_id',e.event_id,'publisher_id',e.publisher_id,'occurred_at',e.occurred_at,'accepted_at',e.accepted_at) END,
 'journal', CASE WHEN j.auction_id IS NOT NULL THEN jsonb_build_object('event_id',j.event_id,'campaign_id',j.campaign_id,'publisher_id',j.publisher_id,'currency',j.currency,'amount_nano',j.amount_nano::text,'fee_nano',j.fee_nano::text,'publisher_nano',j.publisher_nano::text) END
)
FROM k
LEFT JOIN adtech_budget.auction_admission_claim c USING(tenant_id,auction_id,impression_id)
LEFT JOIN adtech_budget.auction_admission_resolution x USING(tenant_id,auction_id,impression_id)
LEFT JOIN adtech_budget.auction_decision d USING(tenant_id,auction_id,impression_id)
LEFT JOIN adtech_budget.reservation r USING(tenant_id,auction_id,impression_id)
LEFT JOIN adtech_budget.delivery_authorization g USING(tenant_id,auction_id,impression_id)
LEFT JOIN adtech_budget.impression_evidence e USING(tenant_id,auction_id,impression_id)
LEFT JOIN adtech_budget.journal j USING(tenant_id,auction_id,impression_id)`

// ReadPreviewTrade is a trusted local operator read, not tenant authorization,
// a billing receipt, a verified real impression, or permission to serve.
func ReadPreviewTrade(parent context.Context, db *sql.DB, auctionID, impressionID string) (TradeSnapshot, error) {
	if db == nil || !validTradeKey(auctionID) || !validTradeKey(impressionID) {
		return TradeSnapshot{}, errors.New("audit database and valid auction/impression identities required")
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly:true, Isolation:sql.LevelRepeatableRead})
	if err != nil { return TradeSnapshot{}, err }
	defer tx.Rollback()
	observed, err := previewAuditIdentity(ctx, tx)
	if err != nil { return TradeSnapshot{}, err }
	var raw []byte
	if err := tx.QueryRowContext(ctx, previewTradeSQL, auctionID, impressionID).Scan(&raw); err != nil {
		return TradeSnapshot{}, err
	}
	var out TradeSnapshot
	if err := json.Unmarshal(raw, &out); err != nil { return TradeSnapshot{}, err }
	out.Scope, out.TenantID = "synthetic-preview", "preview"
	out.AuctionID, out.ImpressionID, out.ObservedAt = auctionID, impressionID, observed
	out.Found = out.hasEvidence()
	if err := tx.Commit(); err != nil { return TradeSnapshot{}, err }
	if err := ctx.Err(); err != nil { return TradeSnapshot{}, err }
	return out, nil
}
