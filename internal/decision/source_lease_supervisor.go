package decision

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// NewProjectedWorkerLeaseSupervisor is the trusted controller lifecycle for
// an already-issued AND source-projected incarnation. It confirms each next
// control revision and its corresponding source receipt before updating local
// readiness. It never issues, revokes, retries or enables enforcement.
// Only the controller lifecycle owns these separate restricted capabilities;
// worker processes receive no mutation credentials.
func NewProjectedWorkerLeaseSupervisor(
	key configsnapshot.WorkerLeaseKey,
	login string,
	control *configsnapshot.WorkerLeaseController,
	evidence *configsnapshot.WorkerLeaseEvidenceReader,
	projector *SourceWorkerLeaseProjector,
	revision int64,
	ttl, interval, timeout time.Duration,
) (*configsnapshot.WorkerLeaseSupervisor, error) {
	if !validLeaseKey(key) || !validID(login) || len(login) > 63 || control == nil || evidence == nil || projector == nil {
		return nil, errors.New("invalid projected lease supervisor identity or authority")
	}
	// Source projection subtracts one second from control evidence. Reserve
	// another second for the process-local elapsed-time observation; do not
	// configure a cadence that cannot fit even within this ideal window.
	if ttl < 3*time.Second || ttl > 60*time.Second || interval <= 0 || interval > ttl/3 ||
		timeout <= 0 || timeout > interval || interval+timeout >= ttl-2*time.Second {
		return nil, errors.New("invalid projected lease renewal cadence")
	}
	r := &projectedLeaseRenewer{key: key, login: login, control: control, evidence: evidence, projector: projector}
	return configsnapshot.NewBoundedWorkerLeaseSupervisor(key, r, revision, ttl, interval, timeout)
}

// ProjectedWorkerLeaseRenewalOperationID is stable for the exact target
// revision, including after restart. It names a historical receipt, never
// authorizes retry or establishes present liveness. IDs exclude NUL.
func ProjectedWorkerLeaseRenewalOperationID(key configsnapshot.WorkerLeaseKey, revision int64) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s\x00%s\x00%d", key.TenantID, key.Generation, key.WorkerID, key.LeaseID, revision)))
	return fmt.Sprintf("renew-%x", digest)
}

type projectedLeaseRenewer struct {
	key       configsnapshot.WorkerLeaseKey
	login     string
	control   *configsnapshot.WorkerLeaseController
	evidence  *configsnapshot.WorkerLeaseEvidenceReader
	projector *SourceWorkerLeaseProjector
}

func (r *projectedLeaseRenewer) RenewBounded(ctx context.Context, key configsnapshot.WorkerLeaseKey, revision int64, ttl time.Duration) (int64, time.Time, error) {
	if key != r.key || revision <= 0 || revision == 1<<63-1 {
		return 0, time.Time{}, errors.New("projected renewal identity or revision mismatch")
	}
	op := ProjectedWorkerLeaseRenewalOperationID(key, revision+1)
	// No source transaction or lock spans the control mutation/read.
	next, err := r.control.Renew(ctx, key, revision, ttl)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("control renewal %s not confirmed: %w", op, err)
	}
	if next != revision+1 {
		return 0, time.Time{}, fmt.Errorf("unexpected control renewal revision for %s", op)
	}
	start := time.Now()
	obs, err := r.projector.Observe(ctx, r.evidence, key, r.login, revision)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("control revision %d confirmed; source observation %s failed: %w", next, op, err)
	}
	// A concurrent controller may have advanced beyond our CAS. Observe
	// permits gaps for manual reconciliation, but a supervisor must not.
	if obs.evidence.Revision != next {
		return 0, time.Time{}, fmt.Errorf("control revision changed during projected renewal %s", op)
	}
	// start precedes the source challenge; the database independently
	// subtracts 1s from remaining, and we subtract an additional 1s locally.
	// This is a bounded observation under healthy clocks, never an authority
	// or a conversion of the receipt's source wall-clock deadline.
	until := start.Add(obs.evidence.Remaining - 2*time.Second)
	if !time.Now().Before(until) {
		return 0, time.Time{}, fmt.Errorf("insufficient remaining lifetime for projected renewal %s", op)
	}
	receipt, err := r.projector.Apply(ctx, obs, op)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("control revision %d confirmed; source renewal %s not confirmed: %w", next, op, err)
	}
	if receipt.Key != key || receipt.OperationID != op || receipt.Kind != "PROJECT" ||
		receipt.ExpectedRevision != revision || receipt.Revision != next || receipt.Deadline.IsZero() ||
		!time.Now().Before(until) || ctx.Err() != nil {
		return 0, time.Time{}, fmt.Errorf("source renewal %s invalid or late", op)
	}
	return next, until, nil
}
