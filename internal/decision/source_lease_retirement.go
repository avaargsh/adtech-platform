package decision

import (
	"context"
	"errors"
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// WorkerLeaseRetirement describes an explicit operator action, not an
// inference from supervisor readiness or a receipt of an earlier renewal.
// SourceRevision and ControlRevision are independently reconciled CAS values.
type WorkerLeaseRetirement struct {
	Key                             configsnapshot.WorkerLeaseKey
	SourceRevision, ControlRevision int64
	SourceOperationID               string
}

func (r WorkerLeaseRetirement) Validate() error {
	if !validLeaseKey(r.Key) || r.SourceRevision < 0 || r.ControlRevision <= 0 ||
		r.ControlRevision == 1<<63-1 || !validID(r.SourceOperationID) {
		return errors.New("invalid worker lease retirement")
	}
	return nil
}

// WorkerLeaseRetirementResult reports acknowledged stages only. A zero
// ControlRevision after an error means unconfirmed, NOT proof of rollback.
// The source receipt is historical evidence of an irreversible tombstone.
type WorkerLeaseRetirementResult struct {
	SourceReceipt   SourceLeaseReceipt
	ControlRevision int64
}

// WorkerLeaseRetirer is an operator-only two-database retirement operation.
// It has no issuing, activation, local admission or stale-claim authority.
// The controller must first quiesce the local Worker (or explicitly attest
// that it is gone); the existing source CAS is the durable write fence.
type WorkerLeaseRetirer struct {
	source  *SourceWorkerLeaseProjector
	control *configsnapshot.WorkerLeaseController
}

func NewWorkerLeaseRetirer(source *SourceWorkerLeaseProjector, control *configsnapshot.WorkerLeaseController) (*WorkerLeaseRetirer, error) {
	if source == nil || control == nil {
		return nil, errors.New("separate source and control retirement capabilities required")
	}
	return &WorkerLeaseRetirer{source: source, control: control}, nil
}

func (r *WorkerLeaseRetirer) validate(req WorkerLeaseRetirement) error {
	if r == nil || r.source == nil || r.control == nil {
		return errors.New("missing worker lease retirer")
	}
	return req.Validate()
}

func exactRetirementReceipt(req WorkerLeaseRetirement, got SourceLeaseReceipt) bool {
	return got.Key == req.Key && got.OperationID == req.SourceOperationID && got.Kind == "REVOKE" &&
		got.ExpectedRevision == req.SourceRevision && got.Revision == req.SourceRevision && got.Deadline.IsZero()
}

// Retire commits the source tombstone first, then independently confirms
// the exact receipt before attempting the control CAS. No database lock
// spans the handoff, no retry happens on an error, and no liveness probe
// serves as evidence of a revocation. An ambiguous source reply must be
// reconciled through Finish, or exact source operation replay by an operator.
func (r *WorkerLeaseRetirer) Retire(ctx context.Context, req WorkerLeaseRetirement) (WorkerLeaseRetirementResult, error) {
	if err := r.validate(req); err != nil {
		return WorkerLeaseRetirementResult{}, err
	}
	got, err := r.source.Revoke(ctx, req.Key, req.SourceRevision, req.SourceOperationID)
	if err != nil {
		return WorkerLeaseRetirementResult{}, fmt.Errorf("source retirement not confirmed: %w", err)
	}
	if !exactRetirementReceipt(req, got) {
		return WorkerLeaseRetirementResult{}, errors.New("unexpected source retirement receipt")
	}
	return r.Finish(ctx, req)
}

// Finish is an explicit recovery action after the source operation may
// have committed, including process restart. It never repeats a source
// mutation. Only an independently read exact REVOKE receipt permits the
// control CAS; an absent, mismatched or PROJECT receipt is insufficient.
// The caller must reconcile an uncertain control outcome before another
// attempt. Control9 has no durable operation receipt for control revoke.
func (r *WorkerLeaseRetirer) Finish(ctx context.Context, req WorkerLeaseRetirement) (WorkerLeaseRetirementResult, error) {
	if err := r.validate(req); err != nil {
		return WorkerLeaseRetirementResult{}, err
	}
	got, found, err := r.source.Receipt(ctx, req.Key, req.SourceOperationID)
	if err != nil {
		return WorkerLeaseRetirementResult{}, fmt.Errorf("source retirement receipt not confirmed: %w", err)
	}
	if !found || !exactRetirementReceipt(req, got) {
		return WorkerLeaseRetirementResult{}, errors.New("exact source retirement receipt required")
	}
	out := WorkerLeaseRetirementResult{SourceReceipt: got}
	next, err := r.control.Revoke(ctx, req.Key, req.ControlRevision)
	if err != nil {
		return out, fmt.Errorf("source retired; control retirement not confirmed: %w", err)
	}
	if next != req.ControlRevision+1 {
		return out, errors.New("source retired; unexpected control retirement revision")
	}
	out.ControlRevision = next
	return out, nil
}
