package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

// AdmissionState is a point-in-time observation, never permission to query
// demand, reclaim a claim, reserve funds, or infer DSP execution.
type AdmissionState string

const (
	AdmissionAbsent            AdmissionState = "ABSENT"
	AdmissionUnresolvedCurrent AdmissionState = "UNRESOLVED_CURRENT"
	AdmissionUnresolvedStale   AdmissionState = "UNRESOLVED_STALE"
	AdmissionCommittedNoFill   AdmissionState = "COMMITTED_NO_FILL"
	AdmissionSealedNoDelivery  AdmissionState = "SEALED_NO_DELIVERY"
	AdmissionCommittedWinner   AdmissionState = "COMMITTED_WINNER"
)

// AdmissionObservation describes one source statement snapshot. Zero
// generations mean no source epoch/claim respectively; a legacy committed
// decision can exist without a claim. ClaimedAt is insertion time, not
// observed DSP execution time. Zero ClaimedAt with a positive ClaimGeneration
// means historical insertion time is unknown (pre-schema18 claim). The zero value is not an observed state.
type AdmissionObservation struct {
	State            AdmissionState
	SourceGeneration int64
	ClaimGeneration  int64
	ClaimedAt        time.Time
	ClaimRuntime     string
	DecisionRuntime  string
	ClosedGeneration int64 // nonzero only for a valid immutable stale-claim seal
}

type UnresolvedAdmission struct {
	AuctionID    string
	ImpressionID string
	Auction      auction.Request
	Observation  AdmissionObservation
}

const admissionObservationTimeout = 2 * time.Second

// AdmissionObserver uses a separate restricted source pool and a trusted
// deployment tenant. It is not a tenant-authentication or serving interface.
type AdmissionObserver struct {
	db     *sql.DB
	tenant string
}

func NewAdmissionObserver(ctx context.Context, db *sql.DB, tenant string) (*AdmissionObserver, error) {
	if db == nil || !validID(tenant) {
		return nil, errors.New("invalid admission observer")
	}
	ctx, cancel := context.WithTimeout(ctx, admissionObservationTimeout)
	defer cancel()
	// Fail closed for mixed budget capabilities, including owner and auditor.
	// The SQL grants (verified in PG15/16 integration) are the authority.
	if err := requireSourceRole(ctx, db, sourceAdmissionObserver); err != nil {
		return nil, fmt.Errorf("restricted admission observer role required: %w", err)
	}
	return &AdmissionObserver{db: db, tenant: tenant}, nil
}

// Verify the actual checked-out session before each off-path observation.
// The read-only transaction prevents accidental writes, not concurrent ACL
// changes; the database grants still govern the subsequent function call.
func (o *AdmissionObserver) begin(ctx context.Context) (*sql.Tx, error) {
	tx, err := o.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	if err := requireSourceRole(ctx, tx, sourceAdmissionObserver); err != nil {
		tx.Rollback()
		return nil, fmt.Errorf("restricted admission observer role required: %w", err)
	}
	return tx, nil
}

func (o AdmissionObservation) valid() bool {
	if o.SourceGeneration < 0 || o.ClaimGeneration < 0 || o.ClaimGeneration > o.SourceGeneration ||
		(o.State != AdmissionSealedNoDelivery && o.ClosedGeneration != 0) {
		return false
	}
	hasClaim := o.ClaimGeneration > 0
	if hasClaim {
		if !validRuntimeDigest(o.ClaimRuntime) {
			return false
		}
	} else if !o.ClaimedAt.IsZero() || o.ClaimRuntime != "" {
		return false
	}
	switch o.State {
	case AdmissionAbsent:
		return !hasClaim && o.DecisionRuntime == ""
	case AdmissionUnresolvedCurrent:
		return hasClaim && o.ClaimGeneration == o.SourceGeneration && o.DecisionRuntime == ""
	case AdmissionUnresolvedStale:
		return hasClaim && o.ClaimGeneration < o.SourceGeneration && o.DecisionRuntime == ""
	case AdmissionSealedNoDelivery:
		return hasClaim && o.ClaimGeneration < o.ClosedGeneration && o.ClosedGeneration <= o.SourceGeneration && o.DecisionRuntime == o.ClaimRuntime
	case AdmissionCommittedNoFill, AdmissionCommittedWinner:
		return validID(o.DecisionRuntime) && (!hasClaim || o.DecisionRuntime == o.ClaimRuntime)
	default:
		return false
	}
}

func (o *AdmissionObservation) scanArgs(at *sql.NullTime) []any {
	return []any{&o.State, &o.SourceGeneration, &o.ClaimGeneration, at, &o.ClaimRuntime, &o.DecisionRuntime, &o.ClosedGeneration}
}

func (o *AdmissionObservation) finish(at sql.NullTime) error {
	if at.Valid {
		o.ClaimedAt = at.Time.UTC()
	}
	if !o.valid() {
		return errors.New("inconsistent admission observation")
	}
	return nil
}

func validObservationRequest(auctionID, impressionID string, req auction.Request) bool {
	_, _, err := auction.Clear(req, nil)
	return validID(auctionID) && validID(impressionID) && err == nil
}

const observationColumns = "state,source_generation,claim_generation,claimed_at,claim_runtime,decision_runtime,closed_generation"

// Lookup returns the actual historical decision runtime, if committed. An
// explicit ABSENT is only a snapshot fact, not a safe-retry signal. Currency
// or floor mismatch, missing response, cancellation and outage are errors.
func (o *AdmissionObserver) Lookup(ctx context.Context, auctionID, impressionID string, req auction.Request) (AdmissionObservation, error) {
	if o == nil || o.db == nil || !validObservationRequest(auctionID, impressionID, req) {
		return AdmissionObservation{}, errors.New("invalid admission lookup")
	}
	ctx, cancel := context.WithTimeout(ctx, admissionObservationTimeout)
	defer cancel()
	tx, err := o.begin(ctx)
	if err != nil {
		return AdmissionObservation{}, err
	}
	defer tx.Rollback()
	var got AdmissionObservation
	var at sql.NullTime
	err = tx.QueryRowContext(ctx, "SELECT "+observationColumns+" FROM adtech_budget.observe_auction_admission($1,$2,$3,$4,$5)",
		o.tenant, auctionID, impressionID, req.Currency, int64(req.Floor)).Scan(got.scanArgs(&at)...)
	if ctx.Err() != nil {
		return AdmissionObservation{}, ctx.Err()
	}
	if err != nil {
		return AdmissionObservation{}, fmt.Errorf("observe auction admission: %w", err)
	}
	if err := got.finish(at); err != nil {
		return AdmissionObservation{}, err
	}
	if err := tx.Commit(); err != nil {
		return AdmissionObservation{}, err
	}
	if err := ctx.Err(); err != nil {
		return AdmissionObservation{}, err
	}
	return got, nil
}

// OldestUnresolved returns at most limit (1..100) unresolved claims at or
// before the inclusive cutoff from one source statement snapshot. Results
// exclude pre-schema18 claims with unknown insertion time (use exact Lookup
// or the separate generation-based first-attempt audit). Results may be
// truncated; this is a backlog sample, not an exhaustive scan.
// Each operation has a two-second upper deadline. On any error no partial results are returned.
func (o *AdmissionObserver) OldestUnresolved(ctx context.Context, before time.Time, limit int) ([]UnresolvedAdmission, error) {
	if o == nil || o.db == nil || before.IsZero() || limit < 1 || limit > 100 {
		return nil, errors.New("invalid admission backlog query")
	}
	ctx, cancel := context.WithTimeout(ctx, admissionObservationTimeout)
	defer cancel()
	before = before.UTC().Truncate(time.Microsecond)
	tx, err := o.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT auction_id,impression_id,currency,floor_micro_cpm,"+observationColumns+
		" FROM adtech_budget.list_unresolved_auction_admissions($1,$2,$3) ORDER BY claimed_at,auction_id COLLATE \"C\",impression_id COLLATE \"C\"", o.tenant, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list unresolved auction admissions: %w", err)
	}
	defer rows.Close()
	result := make([]UnresolvedAdmission, 0, limit)
	for rows.Next() {
		var item UnresolvedAdmission
		var at sql.NullTime
		a := []any{&item.AuctionID, &item.ImpressionID, &item.Auction.Currency, &item.Auction.Floor}
		if err := rows.Scan(append(a, item.Observation.scanArgs(&at)...)...); err != nil {
			return nil, fmt.Errorf("scan unresolved admission: %w", err)
		}
		if err := item.Observation.finish(at); err != nil {
			return nil, err
		}
		if !validObservationRequest(item.AuctionID, item.ImpressionID, item.Auction) ||
			(item.Observation.State != AdmissionUnresolvedCurrent && item.Observation.State != AdmissionUnresolvedStale) ||
			item.Observation.ClaimedAt.IsZero() || item.Observation.ClaimedAt.After(before) || len(result) >= limit {
			return nil, errors.New("inconsistent admission backlog")
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read admission backlog: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
