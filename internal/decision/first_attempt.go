package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// FirstAttemptClaimer requires only the source-side claim function, not a
// trading, history reader, delivery or billing identity. The trusted caller
// binds tenant and canonical source database identity. A claim is permanent:
// even a committed claim with no canonical decision is never automatically
// reclaimed. This excludes multiple cooperating first paths, not arbitrary
// calls to the existing trader or exactly-once delivery over a network.
type FirstAttemptClaimer struct {
	db *sql.DB
}

func NewFirstAttemptClaimer(db *sql.DB) (*FirstAttemptClaimer, error) {
	if db == nil {
		return nil, errors.New("first attempt database required")
	}
	return &FirstAttemptClaimer{db: db}, nil
}

// Claim grants first-attempt execution only after explicit commit ACK.
// False means no new permission (existing claim or canonical decision).
// An ambiguous commit, canceled context or DB failure must never be retried
// as permission; history may independently recover a committed decision.
func (c *FirstAttemptClaimer) Claim(ctx context.Context, request HistoricalRequest) (bool, error) {
	if c == nil || c.db == nil || !request.valid() {
		return false, errors.New("invalid first attempt claim")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	tx, err := c.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin first attempt: %w", err)
	}
	defer tx.Rollback()
	var acquired bool
	err = tx.QueryRowContext(ctx,
		"SELECT adtech_budget.claim_first_attempt($1,$2,$3,$4,$5)",
		request.TenantID, request.AuctionID, request.ImpressionID, request.Auction.Currency, int64(request.Auction.Floor),
	).Scan(&acquired)
	if err != nil {
		return false, fmt.Errorf("claim first attempt: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit first attempt: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return acquired, nil
}
