package demo

import (
	"context"
	"errors"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
)

// PrepareHistoricalDecisionRuntime restores a committed decision's runtime
// from its normalized request, not a caller-provided digest or a current
// desired pointer. It does not execute an auction, grant delivery, attest
// source installation, activate a runtime, or authorize tenant access.
// Only (nil,false,nil) denotes observed absence. Any error is fail-closed,
// including a present decision whose historical runtime cannot be restored.
// Absence is not permission to start a new auction; a future router must
// handle concurrent first decisions with the existing canonical authority.
func PrepareHistoricalDecisionRuntime(ctx context.Context, request decision.HistoricalRequest, history *decision.HistoricalReader, registry *configsnapshot.RuntimeRegistryReader, resolve CredentialResolver) (*PreparedPolicyRuntime, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if history == nil || registry == nil || resolve == nil {
		return nil, false, errors.New("missing historical decision preparation authority")
	}
	version, found, err := history.Lookup(ctx, request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		return nil, false, errors.New("historical decision lookup failed")
	}
	if !found {
		return nil, false, nil
	}
	prepared, err := PrepareRegisteredPolicyRuntime(ctx, request.TenantID, version, registry, resolve)
	if err != nil {
		return nil, false, err
	}
	return prepared, true, nil
}
