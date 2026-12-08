package demo

import (
	"context"
	"errors"
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/decision"
)

// QuiesceSupervisedWorker permanently drains this exact gate before
// requesting its attached supervisor to stop. Keep renewing while entered
// requests drain so a planned retirement does not unnecessarily invalidate
// claims already dispatched to demand. If a wait is canceled, admission
// remains closed and no database revoke is attempted. Explicitly repeat
// the wait with a fresh context or use the operator emergency path.
func QuiesceSupervisedWorker(ctx context.Context, gate *EffectiveAuctionGate) error {
	if gate == nil || !gate.sourceFenced || gate.lease == nil || !gate.lease.supervisor.Owns(gate.lease.key) {
		return errors.New("exact supervised source-fenced gate required")
	}
	if err := gate.Drain(ctx); err != nil {
		return fmt.Errorf("worker drain incomplete: %w", err)
	}
	if err := gate.lease.supervisor.Stop(ctx); err != nil {
		return fmt.Errorf("worker supervisor stop incomplete: %w", err)
	}
	return ctx.Err()
}

// RetireSupervisedWorker is the controller's planned local-to-durable
// retirement. Mutating capabilities belong only to this explicit call;
// neither the request handler nor the gate owns them. Drain and supervisor
// stop precede source revoke, exact source receipt and control revoke.
// Supplied revisions may become stale while draining: never guess or
// automatically retry them. History stays outside the drained gate.
func RetireSupervisedWorker(ctx context.Context, gate *EffectiveAuctionGate, retirer *decision.WorkerLeaseRetirer, req decision.WorkerLeaseRetirement) (decision.WorkerLeaseRetirementResult, error) {
	if err := req.Validate(); err != nil {
		return decision.WorkerLeaseRetirementResult{}, err
	}
	if gate == nil || gate.lease == nil || gate.lease.key != req.Key || retirer == nil {
		return decision.WorkerLeaseRetirementResult{}, errors.New("retirement gate or authority mismatch")
	}
	if err := QuiesceSupervisedWorker(ctx, gate); err != nil {
		return decision.WorkerLeaseRetirementResult{}, err
	}
	return retirer.Retire(ctx, req)
}
