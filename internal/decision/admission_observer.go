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
// observed DSP execution time. The zero value is not an observed state.
type AdmissionObservation struct {
	State            AdmissionState
	SourceGeneration int64
	ClaimGeneration  int64
	ClaimedAt        time.Time
	ClaimRuntime     string
	DecisionRuntime  string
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
	var restricted bool
	err := db.QueryRowContext(ctx, `SELECT
		session_user=current_user
		AND pg_has_role(current_user,'adtech_budget_admission_observer','USAGE')
		AND NOT EXISTS (
			SELECT 1 FROM pg_roles r WHERE r.rolname=current_user
			AND (NOT r.rolcanlogin OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_roles r WHERE r.rolname NOT IN (current_user,'adtech_budget_admission_observer')
			AND pg_has_role(session_user,r.oid,'MEMBER')
		)
		AND has_schema_privilege(current_user,'adtech_budget','USAGE')
		AND NOT has_schema_privilege(current_user,'adtech_budget','CREATE')
		AND NOT has_schema_privilege(current_user,'adtech_budget','USAGE WITH GRANT OPTION')
		AND NOT EXISTS (
			SELECT 1 FROM pg_proc p WHERE p.pronamespace='adtech_budget'::regnamespace
			AND (has_function_privilege(current_user,p.oid,'EXECUTE WITH GRANT OPTION') OR
			has_function_privilege(current_user,p.oid,'EXECUTE') IS DISTINCT FROM
			(p.oid IN (
				'adtech_budget.observe_auction_admission(text,text,text,text,bigint)'::regprocedure,
				'adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer)'::regprocedure
			)))
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_budget'::regnamespace
			AND t.relkind IN ('r','p','v','m','f','S')
			AND CASE WHEN t.relkind='S' THEN has_sequence_privilege(current_user,t.oid,'USAGE,SELECT,UPDATE')
			ELSE has_table_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
			OR has_any_column_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END
		)`).Scan(&restricted)
	if err != nil {
		return nil, errors.New("restricted admission observer role verification failed")
	}
	if !restricted {
		return nil, errors.New("restricted admission observer role required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &AdmissionObserver{db: db, tenant: tenant}, nil
}

func (o AdmissionObservation) valid() bool {
	if o.SourceGeneration < 0 || o.ClaimGeneration < 0 || o.ClaimGeneration > o.SourceGeneration {
		return false
	}
	hasClaim := o.ClaimGeneration > 0
	if hasClaim {
		if o.ClaimedAt.IsZero() || !validRuntimeDigest(o.ClaimRuntime) {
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
		return hasClaim && o.ClaimGeneration < o.SourceGeneration && o.DecisionRuntime == o.ClaimRuntime
	case AdmissionCommittedNoFill, AdmissionCommittedWinner:
		return validID(o.DecisionRuntime) && (!hasClaim || o.DecisionRuntime == o.ClaimRuntime)
	default:
		return false
	}
}

func (o *AdmissionObservation) scanArgs(at *sql.NullTime) []any {
	return []any{&o.State, &o.SourceGeneration, &o.ClaimGeneration, at, &o.ClaimRuntime, &o.DecisionRuntime}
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

const observationColumns = "state,source_generation,claim_generation,claimed_at,claim_runtime,decision_runtime"

// Lookup returns the actual historical decision runtime, if committed. An
// explicit ABSENT is only a snapshot fact, not a safe-retry signal. Currency
// or floor mismatch, missing response, cancellation and outage are errors.
func (o *AdmissionObserver) Lookup(ctx context.Context, auctionID, impressionID string, req auction.Request) (AdmissionObservation, error) {
	if o == nil || o.db == nil || !validObservationRequest(auctionID, impressionID, req) {
		return AdmissionObservation{}, errors.New("invalid admission lookup")
	}
	ctx, cancel := context.WithTimeout(ctx, admissionObservationTimeout)
	defer cancel()
	var got AdmissionObservation
	var at sql.NullTime
	err := o.db.QueryRowContext(ctx, "SELECT "+observationColumns+" FROM adtech_budget.observe_auction_admission($1,$2,$3,$4,$5)",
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
	return got, nil
}

// OldestUnresolved returns at most limit (1..100) unresolved claims at or
// before the inclusive cutoff from one source statement snapshot. Results
// may be truncated; this is a backlog sample, not an exhaustive scan.
// Each operation has a two-second upper deadline. On any error no partial results are returned.
func (o *AdmissionObserver) OldestUnresolved(ctx context.Context, before time.Time, limit int) ([]UnresolvedAdmission, error) {
	if o == nil || o.db == nil || before.IsZero() || limit < 1 || limit > 100 {
		return nil, errors.New("invalid admission backlog query")
	}
	ctx, cancel := context.WithTimeout(ctx, admissionObservationTimeout)
	defer cancel()
	before = before.UTC().Truncate(time.Microsecond)
	rows, err := o.db.QueryContext(ctx, "SELECT auction_id,impression_id,currency,floor_micro_cpm,"+observationColumns+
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
			item.Observation.ClaimedAt.After(before) || len(result) >= limit {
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
	return result, nil
}
