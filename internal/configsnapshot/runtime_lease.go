package configsnapshot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// WorkerLeaseKey identifies a controller-issued lease, not a credential.
// A trusted deployment binds worker incarnation to the actual process.
type WorkerLeaseKey struct {
	TenantID   string
	Generation int64
	WorkerID   string
	LeaseID    string
}

func (k WorkerLeaseKey) valid() bool {
	return validID(k.TenantID) && k.Generation > 0 && validID(k.WorkerID) && validID(k.LeaseID)
}

func leaseTTL(ttl time.Duration) (int, error) {
	if ttl < time.Second || ttl > 60*time.Second || ttl%time.Second != 0 {
		return 0, errors.New("worker lease TTL must be 1–60 whole seconds")
	}
	return int(ttl / time.Second), nil
}

// WorkerLeaseController uses only the trusted control-plane mutation role.
// A returned revision is usable only after an acknowledged commit. Never
// automatically repeat a renewal after an ambiguous outcome.
type WorkerLeaseController struct{ db *sql.DB }

func NewWorkerLeaseController(db *sql.DB) (*WorkerLeaseController, error) {
	if db == nil {
		return nil, errors.New("worker lease controller database required")
	}
	return &WorkerLeaseController{db: db}, nil
}

func (c *WorkerLeaseController) mutate(ctx context.Context, key WorkerLeaseKey, query string, expected int64, extra ...any) (int64, error) {
	if c == nil || c.db == nil || !key.valid() || expected <= 0 {
		return 0, errors.New("invalid worker lease mutation")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	tx, err := c.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, fmt.Errorf("begin worker lease mutation: %w", err)
	}
	defer tx.Rollback()
	if err := requireWorkerLeaseRole(ctx, tx, workerLeaseControllerRole); err != nil {
		return 0, err
	}
	args := append([]any{key.TenantID, key.Generation, key.WorkerID, key.LeaseID}, extra...)
	var revision int64
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&revision); err != nil {
		return 0, fmt.Errorf("worker lease mutation: %w", err)
	}
	if revision != expected {
		return 0, errors.New("unexpected worker lease revision")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("worker lease commit outcome uncertain: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return revision, nil
}

func (c *WorkerLeaseController) Issue(ctx context.Context, key WorkerLeaseKey, ttl time.Duration) (int64, error) {
	n, err := leaseTTL(ttl)
	if err != nil {
		return 0, err
	}
	return c.mutate(ctx, key, "SELECT adtech_config.issue_worker_lease($1,$2,$3,$4,$5)", 1, n)
}

func (c *WorkerLeaseController) Renew(ctx context.Context, key WorkerLeaseKey, revision int64, ttl time.Duration) (int64, error) {
	n, err := leaseTTL(ttl)
	if err != nil {
		return 0, err
	}
	if revision <= 0 || revision == 1<<63-1 {
		return 0, errors.New("invalid worker lease revision")
	}
	return c.mutate(ctx, key, "SELECT adtech_config.renew_worker_lease($1,$2,$3,$4,$5,$6)", revision+1, revision, n)
}

func (c *WorkerLeaseController) Revoke(ctx context.Context, key WorkerLeaseKey, revision int64) (int64, error) {
	if revision <= 0 || revision == 1<<63-1 {
		return 0, errors.New("invalid worker lease revision")
	}
	return c.mutate(ctx, key, "SELECT adtech_config.revoke_worker_lease($1,$2,$3,$4,$5)", revision+1, revision)
}

// WorkerLeaseReader observes current lease state through a separate role.
// Live is not a source-side serving grant and can become stale immediately.
type WorkerLeaseReader struct{ db *sql.DB }

func NewWorkerLeaseReader(db *sql.DB) (*WorkerLeaseReader, error) {
	if db == nil {
		return nil, errors.New("worker lease reader database required")
	}
	return &WorkerLeaseReader{db: db}, nil
}

func (r *WorkerLeaseReader) Live(ctx context.Context, key WorkerLeaseKey) (bool, error) {
	if r == nil || r.db == nil || !key.valid() {
		return false, errors.New("invalid worker lease lookup")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("begin worker lease read: %w", err)
	}
	defer tx.Rollback()
	if err := requireWorkerLeaseRole(ctx, tx, workerLeaseReaderRole); err != nil {
		return false, err
	}
	var live bool
	if err := tx.QueryRowContext(ctx, "SELECT adtech_config.worker_lease_live($1,$2,$3,$4)", key.TenantID, key.Generation, key.WorkerID, key.LeaseID).Scan(&live); err != nil {
		return false, fmt.Errorf("worker lease read: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("worker lease read commit: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return live, nil
}
