package configsnapshot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// WorkerLeaseEvidence is one committed control observation. Remaining is
// floored to milliseconds at the control database's clock sample, NOT at
// receipt, and is not a TTL to start on the source database. No evidence
// grants source admission, identifies an authenticated process, or proves
// that the control lease has not since been revoked.
type WorkerLeaseEvidence struct {
	Key                                                    WorkerLeaseKey
	Revision                                               int64
	SnapshotVersion, RuntimeVersion, ActivationOperationID string
	Remaining                                              time.Duration
}

// WorkerLeaseEvidenceReader has a separate function-only control role.
// It cannot mutate a lease, provision another role, or project a source grant.
type WorkerLeaseEvidenceReader struct{ db *sql.DB }

func NewWorkerLeaseEvidenceReader(db *sql.DB) (*WorkerLeaseEvidenceReader, error) {
	if db == nil {
		return nil, errors.New("worker lease evidence database required")
	}
	return &WorkerLeaseEvidenceReader{db: db}, nil
}

// Read returns a zero observation with found=false for a non-live identity.
// It never caches or refreshes the evidence and fails closed on ambiguity.
func (r *WorkerLeaseEvidenceReader) Read(ctx context.Context, key WorkerLeaseKey) (WorkerLeaseEvidence, bool, error) {
	if r == nil || r.db == nil || !key.valid() {
		return WorkerLeaseEvidence{}, false, errors.New("invalid worker lease evidence lookup")
	}
	if err := ctx.Err(); err != nil {
		return WorkerLeaseEvidence{}, false, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return WorkerLeaseEvidence{}, false, fmt.Errorf("begin worker lease evidence read: %w", err)
	}
	defer tx.Rollback()
	if err := requireWorkerLeaseRole(ctx, tx, workerLeaseEvidenceRole); err != nil {
		return WorkerLeaseEvidence{}, false, err
	}
	var got WorkerLeaseEvidence
	var remaining int64
	err = tx.QueryRowContext(ctx, "SELECT tenant_id,generation,worker_id,lease_id,revision,snapshot_version,runtime_version,activation_operation_id,remaining_ms FROM adtech_config.read_worker_lease_evidence($1,$2,$3,$4)", key.TenantID, key.Generation, key.WorkerID, key.LeaseID).Scan(&got.Key.TenantID, &got.Key.Generation, &got.Key.WorkerID, &got.Key.LeaseID, &got.Revision, &got.SnapshotVersion, &got.RuntimeVersion, &got.ActivationOperationID, &remaining)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return WorkerLeaseEvidence{}, false, fmt.Errorf("read worker lease evidence: %w", err)
	}
	if found {
		if got.Key != key || got.Revision <= 0 || !validVersion(got.SnapshotVersion) || !validRuntimeTarget(got.RuntimeVersion) || !validID(got.ActivationOperationID) || remaining < 1 || remaining > 60000 {
			return WorkerLeaseEvidence{}, false, errors.New("invalid persisted worker lease evidence")
		}
		got.Remaining = time.Duration(remaining) * time.Millisecond
	}
	if err := ctx.Err(); err != nil {
		return WorkerLeaseEvidence{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return WorkerLeaseEvidence{}, false, fmt.Errorf("worker lease evidence read commit: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return WorkerLeaseEvidence{}, false, err
	}
	if !found {
		return WorkerLeaseEvidence{}, false, nil
	}
	return got, true, nil
}
