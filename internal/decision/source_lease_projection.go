package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// SourceWorkerLeaseProjector uses a separate restricted source capability.
// This slice installs projection state and historical receipts, not serving
// authority. Neither a worker nor an epoch projector may use this capability.
type SourceWorkerLeaseProjector struct{ db *sql.DB }

func NewSourceWorkerLeaseProjector(db *sql.DB) (*SourceWorkerLeaseProjector, error) {
	if db == nil {
		return nil, errors.New("source lease projector database required")
	}
	return &SourceWorkerLeaseProjector{db}, nil
}

func validLeaseKey(k configsnapshot.WorkerLeaseKey) bool {
	return validID(k.TenantID) && k.Generation > 0 && validID(k.WorkerID) && validID(k.LeaseID)
}

func (p *SourceWorkerLeaseProjector) transaction(ctx context.Context, readonly bool) (*sql.Tx, error) {
	if p == nil || p.db == nil {
		return nil, errors.New("missing source lease projector")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: readonly})
	if err != nil {
		return nil, err
	}
	if err := requireSourceRole(ctx, tx, sourceLeaseProjector); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func commitSourceLease(ctx context.Context, tx *sql.Tx) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("source lease transaction outcome uncertain: %w", err)
	}
	return ctx.Err()
}

// SourceLeaseObservation is an opaque single-use attempt. Keep it only
// for an exact operation retry, never use it as a local TTL or grant.
type SourceLeaseObservation struct {
	key       configsnapshot.WorkerLeaseKey
	login     string
	expected  int64
	challenge string
	evidence  configsnapshot.WorkerLeaseEvidence
}

// Observe commits a new source challenge BEFORE an independent control
// read. No source lock spans the control read. A failed/ambiguous or
// non-live read returns no observation; there is no automatic retry.
func (p *SourceWorkerLeaseProjector) Observe(ctx context.Context, reader *configsnapshot.WorkerLeaseEvidenceReader, key configsnapshot.WorkerLeaseKey, login string, expected int64) (SourceLeaseObservation, error) {
	if reader == nil || !validLeaseKey(key) || !validID(login) || len(login) > 63 || expected < 0 {
		return SourceLeaseObservation{}, errors.New("invalid source lease observation")
	}
	tx, err := p.transaction(ctx, false)
	if err != nil {
		return SourceLeaseObservation{}, err
	}
	defer tx.Rollback()
	var token string
	err = tx.QueryRowContext(ctx, "SELECT adtech_budget.begin_source_worker_lease_observation($1,$2,$3,$4,$5,$6)", key.TenantID, key.Generation, key.WorkerID, key.LeaseID, login, expected).Scan(&token)
	if err != nil {
		return SourceLeaseObservation{}, fmt.Errorf("begin source lease observation: %w", err)
	}
	if err := commitSourceLease(ctx, tx); err != nil {
		return SourceLeaseObservation{}, err
	}
	e, found, err := reader.Read(ctx, key)
	if err != nil {
		return SourceLeaseObservation{}, err
	}
	if !found || e.Key != key || e.Revision <= expected || e.Remaining <= time.Second || e.Remaining > 60*time.Second || e.Remaining%time.Millisecond != 0 {
		return SourceLeaseObservation{}, errors.New("no newer usable control lease evidence")
	}
	return SourceLeaseObservation{key: key, login: login, expected: expected, challenge: token, evidence: e}, nil
}

// SourceLeaseReceipt identifies an immutable committed operation, not
// current liveness. Deadline belongs to the original SOURCE DB clock;
// it is zero for revocation and must not be used as a process timer.
type SourceLeaseReceipt struct {
	Key                        configsnapshot.WorkerLeaseKey
	OperationID, Kind          string
	ExpectedRevision, Revision int64
	Deadline                   time.Time
}

func (p *SourceWorkerLeaseProjector) Apply(ctx context.Context, o SourceLeaseObservation, operation string) (SourceLeaseReceipt, error) {
	if !validLeaseKey(o.key) || o.challenge == "" || !validID(o.login) || o.expected < 0 || o.evidence.Key != o.key || o.evidence.Revision <= o.expected ||
		o.evidence.Remaining <= time.Second || o.evidence.Remaining > 60*time.Second || o.evidence.Remaining%time.Millisecond != 0 || !validID(operation) {
		return SourceLeaseReceipt{}, errors.New("invalid source lease observation or operation")
	}
	tx, err := p.transaction(ctx, false)
	if err != nil {
		return SourceLeaseReceipt{}, err
	}
	defer tx.Rollback()
	var deadline time.Time
	e := o.evidence
	err = tx.QueryRowContext(ctx, "SELECT adtech_budget.project_source_worker_lease($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)",
		o.key.TenantID, o.key.Generation, o.key.WorkerID, o.key.LeaseID, o.login, o.expected, o.challenge, operation, e.Revision, e.SnapshotVersion, e.RuntimeVersion, e.ActivationOperationID, e.Remaining/time.Millisecond).Scan(&deadline)
	if err != nil {
		return SourceLeaseReceipt{}, fmt.Errorf("project source lease: %w", err)
	}
	if deadline.IsZero() {
		return SourceLeaseReceipt{}, errors.New("invalid source lease receipt")
	}
	if err := commitSourceLease(ctx, tx); err != nil {
		return SourceLeaseReceipt{}, err
	}
	return SourceLeaseReceipt{o.key, operation, "PROJECT", o.expected, e.Revision, deadline}, nil
}

// Revoke is terminal in the source projection even if no grant was ever
// installed. Projecting control revocation is an explicit separate step;
// this method does not mutate the control database.
func (p *SourceWorkerLeaseProjector) Revoke(ctx context.Context, key configsnapshot.WorkerLeaseKey, expected int64, operation string) (SourceLeaseReceipt, error) {
	if !validLeaseKey(key) || expected < 0 || !validID(operation) {
		return SourceLeaseReceipt{}, errors.New("invalid source lease revocation")
	}
	tx, err := p.transaction(ctx, false)
	if err != nil {
		return SourceLeaseReceipt{}, err
	}
	defer tx.Rollback()
	var revision int64
	if err := tx.QueryRowContext(ctx, "SELECT adtech_budget.revoke_source_worker_lease($1,$2,$3,$4,$5,$6)", key.TenantID, key.Generation, key.WorkerID, key.LeaseID, expected, operation).Scan(&revision); err != nil {
		return SourceLeaseReceipt{}, fmt.Errorf("revoke source lease: %w", err)
	}
	if revision != expected {
		return SourceLeaseReceipt{}, errors.New("unexpected source lease revision")
	}
	if err := commitSourceLease(ctx, tx); err != nil {
		return SourceLeaseReceipt{}, err
	}
	return SourceLeaseReceipt{Key: key, OperationID: operation, Kind: "REVOKE", ExpectedRevision: expected, Revision: revision}, nil
}

// Receipt recovers an exact operation result after process restart or a
// lost reply; absence is not permission to renew or serve.
func (p *SourceWorkerLeaseProjector) Receipt(ctx context.Context, key configsnapshot.WorkerLeaseKey, operation string) (SourceLeaseReceipt, bool, error) {
	if !validLeaseKey(key) || !validID(operation) {
		return SourceLeaseReceipt{}, false, errors.New("invalid source lease receipt lookup")
	}
	tx, err := p.transaction(ctx, true)
	if err != nil {
		return SourceLeaseReceipt{}, false, err
	}
	defer tx.Rollback()
	got := SourceLeaseReceipt{Key: key, OperationID: operation}
	var deadline sql.NullTime
	err = tx.QueryRowContext(ctx, "SELECT kind,expected_revision,revision,deadline FROM adtech_budget.read_source_worker_lease_receipt($1,$2,$3,$4,$5)", key.TenantID, key.Generation, key.WorkerID, key.LeaseID, operation).Scan(&got.Kind, &got.ExpectedRevision, &got.Revision, &deadline)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return SourceLeaseReceipt{}, false, fmt.Errorf("read source lease receipt: %w", err)
	}
	if found {
		if got.ExpectedRevision < 0 || !((got.Kind == "PROJECT" && got.Revision > got.ExpectedRevision && deadline.Valid && !deadline.Time.IsZero()) ||
			(got.Kind == "REVOKE" && got.Revision == got.ExpectedRevision && !deadline.Valid)) {
			return SourceLeaseReceipt{}, false, errors.New("invalid source lease receipt")
		}
		got.Deadline = deadline.Time
	}
	if err := commitSourceLease(ctx, tx); err != nil {
		return SourceLeaseReceipt{}, false, err
	}
	if !found {
		return SourceLeaseReceipt{}, false, nil
	}
	return got, true, nil
}

// SourceLeaseEnabler has only the monotonic tenant cutover capability.
// A lost reply is unknown; retry only the identical generation/operation.
type SourceLeaseEnabler struct{ db *sql.DB }

func NewSourceLeaseEnabler(db *sql.DB) (*SourceLeaseEnabler, error) {
	if db == nil {
		return nil, errors.New("source lease enabler database required")
	}
	return &SourceLeaseEnabler{db: db}, nil
}
func (e *SourceLeaseEnabler) Enable(ctx context.Context, tenant string, generation int64, operation string) error {
	if e == nil || e.db == nil || !validID(tenant) || generation <= 0 || !validID(operation) {
		return errors.New("invalid source lease enable")
	}
	tx, err := e.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := requireSourceRole(ctx, tx, sourceLeaseEnabler); err != nil {
		return err
	}
	var got int64
	if err := tx.QueryRowContext(ctx, "SELECT adtech_budget.enable_source_worker_lease_enforcement($1,$2,$3)", tenant, generation, operation).Scan(&got); err != nil {
		return fmt.Errorf("enable source lease enforcement: %w", err)
	}
	if got != generation {
		return errors.New("unexpected source lease enable receipt")
	}
	return commitSourceLease(ctx, tx)
}
