package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

// HistoricalRequest identifies the immutable, normalized decision without
// a caller-selected config version. Tenant authorization is the caller's
// responsibility; this lookup is not a tenant authentication boundary.
type HistoricalRequest struct {
	TenantID     string
	AuctionID    string
	ImpressionID string
	Auction      auction.Request
}

func (r HistoricalRequest) valid() bool {
	for _, id := range []string{r.TenantID, r.AuctionID, r.ImpressionID} {
		if !validID(id) {
			return false
		}
	}
	_, _, err := auction.Clear(r.Auction, nil)
	return err == nil
}

func validRuntimeDigest(version string) bool {
	const prefix = "runtime-sha256:"
	if !strings.HasPrefix(version, prefix) || len(version) != len(prefix)+64 {
		return false
	}
	for _, c := range version[len(prefix):] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// HistoricalReader only needs the dedicated V0.3 read_decision_runtime
// function. It cannot reserve, record a decision, authorize or bill.
type HistoricalReader struct {
	db *sql.DB
}

func NewHistoricalReader(db *sql.DB) (*HistoricalReader, error) {
	if db == nil {
		return nil, errors.New("historical decision database required")
	}
	return &HistoricalReader{db: db}, nil
}

// Lookup returns the committed exact runtime identity for a matching
// request (winner OR explicit no-fill). A successful absence is only an
// observation at this statement's snapshot, not a lock or permission to
// start a new auction. Conflict, legacy identity, and uncertain read are
// errors; callers must never retry under a fallback version on error.
func (r *HistoricalReader) Lookup(ctx context.Context, request HistoricalRequest) (string, bool, error) {
	if r == nil || r.db == nil || !request.valid() {
		return "", false, errors.New("invalid historical decision lookup")
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	var version string
	err := r.db.QueryRowContext(ctx,
		"SELECT runtime_version FROM adtech_budget.read_decision_runtime($1,$2,$3,$4,$5)",
		request.TenantID, request.AuctionID, request.ImpressionID, request.Auction.Currency, int64(request.Auction.Floor),
	).Scan(&version)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", false, ctxErr
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read historical decision: %w", err)
	}
	if !validRuntimeDigest(version) {
		return "", false, errors.New("invalid recorded runtime digest")
	}
	return version, true, nil
}
