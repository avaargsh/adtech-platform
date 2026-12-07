package decision

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
)

// ClaimedRecord is request-bound authority returned only after a positive,
// acknowledged durable claim. It does not authorize demand retries.
type ClaimedRecord func(context.Context, *Winner) (Result, error)

// ClaimedStore uses the isolated claim-bound trader; no raw write is granted.
type ClaimedStore struct {
	fenced *FencedStore
}

func NewClaimed(db *sql.DB, tenant string, generation int64, version string) (*ClaimedStore, error) {
	f, err := NewFenced(db, tenant, generation, version)
	if err != nil { return nil, err }
	return &ClaimedStore{fenced: f}, nil
}

func (s *ClaimedStore) Read(ctx context.Context, r Request) (Result, bool, error) {
	if s == nil || s.fenced == nil { return Result{}, false, errors.New("missing claimed decision authority") }
	return s.fenced.Read(ctx, r)
}

// Record intentionally cannot bypass Claim (including via DecisionStore).
func (s *ClaimedStore) Record(context.Context, Request, *Winner) (Result, error) {
	return Result{}, errors.New("request-bound attempt claim required")
}

func (s *ClaimedStore) Claim(ctx context.Context, r Request) (ClaimedRecord, bool, error) {
	if s == nil || s.fenced == nil || !s.fenced.valid(r) { return nil, false, errors.New("invalid claim-bound decision request") }
	if err := ctx.Err(); err != nil { return nil, false, err }
	f := s.fenced
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil { return nil, false, err }
	a := append([]any{f.generation}, args(r)...)
	a = append(a, token)
	tx, err := f.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil { return nil, false, err }
	defer tx.Rollback()
	var acquired bool
	if err := tx.QueryRowContext(ctx, "SELECT adtech_budget.claim_fenced_first_attempt($1,$2,$3,$4,$5,$6,$7,$8)", a...).Scan(&acquired); err != nil {
		return nil, false, fmt.Errorf("claim fenced attempt: %w", err)
	}
	if err := ctx.Err(); err != nil { return nil, false, err }
	if err := tx.Commit(); err != nil { return nil, false, fmt.Errorf("attempt claim commit uncertain: %w", err) }
	if err := ctx.Err(); err != nil { return nil, false, err }
	if !acquired { return nil, false, nil }
	// r is a value and token belongs exclusively to this invocation.
	return func(ctx context.Context, w *Winner) (Result, error) {
		if w != nil && !w.valid(r) { return Result{}, errors.New("invalid claimed decision proposal") }
		if err := ctx.Err(); err != nil { return Result{}, err }
		recordArgs := append([]any{f.generation}, args(r)...)
		recordArgs = append(recordArgs, token)
		if w == nil { recordArgs = append(recordArgs, nil, nil, nil, nil, nil) } else {
			recordArgs = append(recordArgs, w.Bid.BidderID, w.Bid.BidID, w.CampaignID, w.ContractVersion, int64(w.Bid.Price))
		}
		tx, err := f.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil { return Result{}, err }
		defer tx.Rollback()
		res, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM adtech_budget.record_claimed_auction_decision($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)", recordArgs...), r)
		if err != nil { return Result{}, fmt.Errorf("record claimed decision: %w", err) }
		if err := tx.Commit(); err != nil { return Result{}, fmt.Errorf("claimed decision commit uncertain: %w", err) }
		if err := ctx.Err(); err != nil { return Result{}, err }
		return res, nil
	}, true, nil
}
