package demo

import (
	"context"
	"errors"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// leaseAdmission is immutable after construction. A gate is dedicated to
// one generation and lease identity. New generation => new gate.
type leaseAdmission struct {
	key        configsnapshot.WorkerLeaseKey
	read       func(context.Context, configsnapshot.WorkerLeaseKey) (bool, error)
	ready      func(configsnapshot.WorkerLeaseKey) bool
	supervisor *configsnapshot.WorkerLeaseSupervisor
}

// NewLeasedSourceFencedEffectiveAuctionGate opts into an additional live
// control lease read before adopting or admitting the source-fenced handler.
// Trusted deployment supplies the exact lease identity; it is not a secret,
// authenticated heartbeat or source transaction credential. History-first
// replay stays independent; existing non-leased preview path is unchanged.
func NewLeasedSourceFencedEffectiveAuctionGate(key configsnapshot.WorkerLeaseKey, registry *configsnapshot.RuntimeRegistryReader, reader *configsnapshot.WorkerLeaseReader, timeout time.Duration) (*EffectiveAuctionGate, error) {
	if reader == nil || key.Generation <= 0 {
		return nil, errors.New("missing worker lease authority")
	}
	for _, id := range []string{key.TenantID, key.WorkerID, key.LeaseID} {
		if len(id) < 1 || len(id) > 128 {
			return nil, errors.New("invalid worker lease identity")
		}
		for _, c := range id {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == ':' || c == '-') {
				return nil, errors.New("invalid worker lease identity")
			}
		}
	}
	g, err := NewSourceFencedEffectiveAuctionGate(key.TenantID, key.WorkerID, registry, timeout)
	if err != nil {
		return nil, err
	}
	g.lease = &leaseAdmission{key: key, read: reader.Live}
	return g, nil
}

// NewSupervisedSourceFencedEffectiveAuctionGate additionally requires the
// local supervisor to remain ready. The supervisor is run by the trusted
// controller lifecycle, not by the HTTP handler. No renewal credentials
// are passed to the request path. The independent database read is mandatory.
func NewSupervisedSourceFencedEffectiveAuctionGate(key configsnapshot.WorkerLeaseKey, registry *configsnapshot.RuntimeRegistryReader, reader *configsnapshot.WorkerLeaseReader, supervisor *configsnapshot.WorkerLeaseSupervisor, timeout time.Duration) (*EffectiveAuctionGate, error) {
	if !supervisor.Owns(key) {
		return nil, errors.New("missing or mismatched local lease supervisor")
	}
	g, err := NewLeasedSourceFencedEffectiveAuctionGate(key, registry, reader, timeout)
	if err != nil {
		return nil, err
	}
	g.lease.ready = supervisor.Ready
	g.lease.supervisor = supervisor
	return g, nil
}

func (g *EffectiveAuctionGate) requireLiveLease(ctx context.Context, s *StagedWorkerRuntime) error {
	if g.lease == nil {
		return ctx.Err()
	}
	l := g.lease
	if !g.sourceFenced || s == nil || l.read == nil || l.key.TenantID != s.identity.tenant || l.key.Generation != s.identity.generation || l.key.WorkerID != s.worker {
		return errors.New("worker lease identity mismatch")
	}
	if l.ready != nil && !l.ready(l.key) {
		return errors.New("local worker lease supervisor not ready")
	}
	bounded, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	live, err := l.read(bounded, l.key)
	if err != nil {
		return err
	}
	if err := bounded.Err(); err != nil {
		return err
	}
	if !live {
		return errors.New("worker lease not live")
	}
	// The supervisor may have stopped while the independent read was in flight.
	if l.ready != nil && !l.ready(l.key) {
		return errors.New("local worker lease supervisor stopped")
	}
	return nil
}
