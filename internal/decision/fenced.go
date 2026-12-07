package decision

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/lib/pq"
)

// SourceEpoch is an asserted copy of independently verified control evidence.
// Source-local CAS only; it does not prove cross-database atomic activation.
type SourceEpoch struct {
	Tenant, Runtime, Snapshot, OperationID string
	Canonical []byte
	Generation, Expected int64
	Workers []string
}

type EpochProjector struct { db *sql.DB }

func NewEpochProjector(db *sql.DB) (*EpochProjector, error) {
	if db == nil { return nil, errors.New("source projector database required") }
	return &EpochProjector{db}, nil
}

// Project is explicit and restricted; workers cannot advance their own epoch.
func (p *EpochProjector) Project(ctx context.Context, e SourceEpoch) error {
	if p == nil || p.db == nil || !validID(e.Tenant) || !validRuntimeDigest(e.Runtime) || !validID(e.OperationID) || len(e.Canonical)==0 || len(e.Canonical)>65536 ||
		e.Generation <= e.Expected || e.Expected < 0 || len(e.Workers) < 1 || len(e.Workers) > 32 {
		return errors.New("invalid source epoch")
	}
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil { return err }
	defer tx.Rollback()
	var generation int64
	err = tx.QueryRowContext(ctx, "SELECT adtech_budget.project_auction_admission_epoch($1,$2,$3,$4,$5,$6,$7,$8)",
		e.Tenant, e.Generation, e.Expected, e.OperationID, e.Runtime, e.Snapshot, e.Canonical, pq.Array(e.Workers)).Scan(&generation)
	if err != nil { return fmt.Errorf("project source epoch: %w", err) }
	if generation != e.Generation { return errors.New("unexpected source epoch") }
	if err := tx.Commit(); err != nil { return fmt.Errorf("source epoch commit uncertain: %w", err) }
	return ctx.Err()
}

// FirstClaim is an opaque, one-shot admission receipt. Do not persist or
// log its private token. A lost claim response or abandoned claim is not
// permission to query demand again. Reclaim is deliberately not implemented.
type FirstClaim struct {
	store *FencedStore
	request Request
	token string
}

// FencedStore only admits new auctions under its fixed generation and
// selected worker. Read of a committed canonical decision is unchanged.
// No automatic upgrade of a legacy Store or implicit source activation.
type FencedStore struct {
	reader *Store
	generation int64
	tenant, runtime, worker string
}

func NewFencedStore(db *sql.DB, tenant string, generation int64, runtime, worker string) (*FencedStore, error) {
	if generation <= 0 || !validID(worker) || !validID(tenant) || !validRuntimeDigest(runtime) { return nil, errors.New("invalid fenced worker") }
	s, err := New(db)
	if err != nil { return nil, err }
	return &FencedStore{reader:s, generation:generation, tenant:tenant, runtime:runtime, worker:worker}, nil
}

func (s *FencedStore) valid(r Request) bool {
	return s != nil && s.reader != nil && r.valid() && r.TenantID == s.tenant && r.ConfigVersion == s.runtime
}

// RequireFencedTrader verifies the actual source schema capability, not just
// role membership. Direct grants, mixed memberships and unsafe login roles
// fail closed before ACK or historical handler construction. Database ACLs
// remain the authority; this is a point-in-time check, not continuous revocation.
func RequireFencedTrader(ctx context.Context, db *sql.DB) error {
	if db == nil { return errors.New("missing fenced trader pool") }
	var restricted bool
	err := db.QueryRowContext(ctx, `SELECT
		session_user=current_user
		AND pg_has_role(current_user,'adtech_budget_fenced_trader','USAGE')
		AND NOT EXISTS (
			SELECT 1 FROM pg_roles r WHERE r.rolname=current_user
			AND (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_roles r WHERE r.rolname NOT IN (current_user,'adtech_budget_fenced_trader')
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
				'adtech_budget.read_auction_decision(text,text,text,text,bigint,text)'::regprocedure,
				'adtech_budget.claim_first_auction(text,text,text,text,bigint,text,bigint,text,text)'::regprocedure,
				'adtech_budget.record_claimed_auction(text,text,text,text,bigint,text,bigint,text,text,text,text,text,text,bigint)'::regprocedure,
				'adtech_budget.reserve_canonical_candidate(text,text,text,text,text,bigint,text,text,text)'::regprocedure
			)))
		)
		AND NOT EXISTS (
			SELECT 1 FROM pg_class t WHERE t.relnamespace='adtech_budget'::regnamespace
			AND t.relkind IN ('r','p','v','m','f','S')
			AND CASE WHEN t.relkind='S' THEN has_sequence_privilege(current_user,t.oid,'USAGE,SELECT,UPDATE')
			ELSE has_table_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
			OR has_any_column_privilege(current_user,t.oid,'SELECT,INSERT,UPDATE,REFERENCES') END
		)`).Scan(&restricted)
	if err != nil || !restricted { return errors.New("restricted fenced trader role required") }
	return ctx.Err()
}

func (s *FencedStore) Read(ctx context.Context, r Request) (Result, bool, error) {
	if !s.valid(r) { return Result{}, false, errors.New("invalid fenced decision request") }
	return s.reader.Read(ctx, r)
}

// Claim returns nil without error on confirmed existing claim/decision.
// The caller must not start a new auction unless it receives a new claim.
func (s *FencedStore) Claim(ctx context.Context, r Request) (*FirstClaim, error) {
	if !s.valid(r) {
		return nil, errors.New("invalid first auction request")
	}
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil { return nil, err }
	token := hex.EncodeToString(entropy[:])
	tx, err := s.reader.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil { return nil, err }
	defer tx.Rollback()
	a := append(args(r), s.generation, s.worker, token)
	var accepted bool
	if err := tx.QueryRowContext(ctx, "SELECT adtech_budget.claim_first_auction($1,$2,$3,$4,$5,$6,$7,$8,$9)", a...).Scan(&accepted); err != nil {
		return nil, fmt.Errorf("claim auction: %w", err)
	}
	if err := tx.Commit(); err != nil { return nil, fmt.Errorf("claim commit outcome uncertain: %w", err) }
	if err := ctx.Err(); err != nil { return nil, err }
	if !accepted { return nil, nil }
	return &FirstClaim{store:s, request:r, token:token}, nil
}

// Commit revalidates source epoch and exact claim in a second transaction.
// Never fall back to legacy Record on any failure, including stale epoch.
func (s *FencedStore) Commit(ctx context.Context, c *FirstClaim, w *Winner) (Result, error) {
	if s == nil || s.reader == nil || c == nil || c.store != s || len(c.token) != 64 ||
		!c.request.valid() || (w != nil && !w.valid(c.request)) || strings.TrimSpace(c.token) != c.token {
		return Result{}, errors.New("invalid claimed decision")
	}
	a := append(args(c.request), s.generation, s.worker, c.token)
	if w == nil { a = append(a, nil,nil,nil,nil,nil) } else {
		a = append(a,w.Bid.BidderID,w.Bid.BidID,w.CampaignID,w.ContractVersion,int64(w.Bid.Price))
	}
	tx, err := s.reader.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil { return Result{}, err }
	defer tx.Rollback()
	result, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM adtech_budget.record_claimed_auction($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)", a...), c.request)
	if err != nil { return Result{}, fmt.Errorf("commit claimed decision: %w", err) }
	if err := tx.Commit(); err != nil { return Result{}, fmt.Errorf("claimed decision commit outcome uncertain: %w", err) }
	if err := ctx.Err(); err != nil { return Result{}, err }
	return result, nil
}
