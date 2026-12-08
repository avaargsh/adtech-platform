package campaign

import (
	"context"
	"errors"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// ProjectionRequest names an already desired snapshot and registered runtime.
// None of the four fields may be inferred from a current head.
type ProjectionRequest struct {
	TenantID        string `json:"tenant_id"`
	Generation      int64  `json:"generation"`
	SnapshotVersion string `json:"snapshot_version"`
	RuntimeVersion  string `json:"runtime_version"`
}

// ReconcileProjection returns the exact identity whose source installation
// was verified and confirmation recorded. This historical acknowledgement
// is neither a current-head observation nor activation or financial authority.
func ReconcileProjection(parent context.Context, reconciler *configsnapshot.ProjectionReconciler, registry *configsnapshot.RuntimeRegistryReader, request ProjectionRequest) (ProjectionRequest, error) {
	if parent == nil || reconciler == nil || registry == nil {
		return ProjectionRequest{}, errors.New("missing projection capability")
	}
	if request.TenantID == "" || request.Generation <= 0 || request.SnapshotVersion == "" || request.RuntimeVersion == "" {
		return ProjectionRequest{}, errors.New("incomplete projection identity")
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	if err := reconciler.ReconcileRegistered(ctx, request.TenantID, request.Generation, request.SnapshotVersion, request.RuntimeVersion, registry); err != nil {
		// Binding, installation and confirmation have independent commit boundaries.
		// Never substitute a new target or report raw DB errors.
		return ProjectionRequest{}, errors.New("registered projection reconciliation failed")
	}
	if err := ctx.Err(); err != nil {
		return ProjectionRequest{}, err
	}
	return request, nil
}
