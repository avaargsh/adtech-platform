package demo

import (
	"context"
	"errors"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// PrepareRegisteredPolicyRuntime loads a historical runtime from the trusted
// immutable control registry, using an independently trusted tenant and exact
// runtime digest. It never looks up a current or fallback version. The caller
// must authorize this identity and supply its credential resolver. A registry
// entry alone establishes neither source installation nor activation authority.
// The returned object is only a prepared synthetic runtime, not a listener.
func PrepareRegisteredPolicyRuntime(ctx context.Context, tenant, runtimeVersion string, registry *configsnapshot.RuntimeRegistryReader, resolve CredentialResolver) (*PreparedPolicyRuntime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if registry == nil || resolve == nil {
		return nil, errors.New("missing registered runtime authority")
	}
	m, s, found, err := registry.Get(ctx, tenant, runtimeVersion)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// Do not expose driver, connection or stored-document details.
		return nil, errors.New("registered runtime lookup failed")
	}
	if !found {
		return nil, errors.New("registered runtime not found")
	}
	// Get has already restored both canonical documents. Preparation verifies
	// the trusted identity again before invoking the credential resolver.
	return PreparePolicyRuntime(ctx, tenant, runtimeVersion, m, s, resolve)
}
