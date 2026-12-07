package demo

import (
	"context"
	"errors"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// PrepareConfirmedPolicyRuntime constructs a staged runtime for an exact
// desired generation from the durable registered manifest. The controller
// confirmation and source readback must both identify the same projection
// and runtime before credentials are resolved. The final observation rejects
// a generation superseded during preparation, including during resolution.
// All authority pools must target the intended control/source databases.
// This is not a publication lock, durable ACK, effective pointer or serving
// permission: the generation can advance immediately after the final read.
// A later ACK must fence the identity atomically at the control authority.
func PrepareConfirmedPolicyRuntime(ctx context.Context, tenant string, generation int64, registry *configsnapshot.RuntimeRegistryReader, reader *configsnapshot.RegistryReader, verifier *configsnapshot.PolicyVerifier, resolve CredentialResolver) (*PreparedPolicyRuntime, error) {
	if registry == nil || reader == nil || verifier == nil || resolve == nil || generation <= 0 {
		return nil, errors.New("missing confirmed runtime authority")
	}
	check := func(m *configsnapshot.RuntimeManifest, s *configsnapshot.Snapshot) error {
		c, found, err := reader.CurrentProjectionConfirmation(ctx, tenant)
		if err != nil {
			return err
		}
		if !found || c.Generation != generation || c.SnapshotVersion != s.Version() || c.RuntimeVersion != m.Version() || c.RouteCount != len(s.Routes()) {
			return errors.New("current projection confirmation missing or mismatched")
		}
		return nil
	}
	m, s, found, err := registry.BoundRuntime(ctx, tenant, generation)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("registered runtime binding missing")
	}
	if err := check(m, s); err != nil {
		return nil, err
	}
	count, err := verifier.Verify(ctx, m.Version(), s)
	if err != nil {
		return nil, err
	}
	if count != len(s.Routes()) {
		return nil, errors.New("source projection count mismatch")
	}
	p, err := PreparePolicyRuntime(ctx, tenant, m.Version(), m, s, resolve)
	if err != nil {
		return nil, err
	}
	if err := check(m, s); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.confirmedIdentity = &configsnapshot.RuntimeACKTarget{Tenant: tenant, Generation: generation, SnapshotVersion: s.Version(), RuntimeVersion: m.Version()}
	return p, nil
}

// Acknowledge records the exact confirmed preparation identity. The worker
// identifiers are trusted inputs, not authenticated identities. The database
// rejects a superseded generation; the returned receipt is not serving permission.
func (p *PreparedPolicyRuntime) Acknowledge(ctx context.Context, writer *configsnapshot.RuntimeACKWriter, worker, incarnation string) (configsnapshot.RuntimeACKReceipt, error) {
	if p == nil || p.confirmedIdentity == nil || writer == nil {
		return configsnapshot.RuntimeACKReceipt{}, errors.New("missing confirmed preparation or ACK authority")
	}
	target := *p.confirmedIdentity
	target.WorkerID, target.Incarnation = worker, incarnation
	return writer.Record(ctx, target)
}
