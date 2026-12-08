package configsnapshot

import (
	"context"
	"errors"
	"sync"
	"time"
)

// WorkerLeaseRenewer is a trusted controller capability, never a worker login.
type WorkerLeaseRenewer interface {
	Renew(context.Context, WorkerLeaseKey, int64, time.Duration) (int64, error)
}

// BoundedWorkerLeaseRenewer confirms a renewal and supplies a conservative
// process-local observation deadline computed with elapsed time. The deadline
// must not be an absolute timestamp copied from another database.
type BoundedWorkerLeaseRenewer interface {
	RenewBounded(context.Context, WorkerLeaseKey, int64, time.Duration) (int64, time.Time, error)
}

type leaseRenewal func(context.Context, WorkerLeaseKey, int64, time.Duration) (int64, time.Time, error)

// WorkerLeaseSupervisor renews an already-issued lease in a single-use
// lifecycle. Ready is a conservative local observation, never a substitute
// for independent database readback or a source-side transaction fence.
type WorkerLeaseSupervisor struct {
	key                    WorkerLeaseKey
	renew                  leaseRenewal
	initialRevision        int64
	ttl, interval, timeout time.Duration
	mu                     sync.Mutex
	started, stopped       bool
	stopRequested          bool
	stop, done             chan struct{}
	ctx                    context.Context
	validUntil             time.Time
}

func NewWorkerLeaseSupervisor(key WorkerLeaseKey, renewer WorkerLeaseRenewer, revision int64, ttl, interval, timeout time.Duration) (*WorkerLeaseSupervisor, error) {
	if renewer == nil {
		return nil, errors.New("missing lease renewal authority")
	}
	return newWorkerLeaseSupervisor(key, func(ctx context.Context, k WorkerLeaseKey, revision int64, ttl time.Duration) (int64, time.Time, error) {
		start := time.Now()
		next, err := renewer.Renew(ctx, k, revision, ttl)
		return next, start.Add(ttl), err
	}, revision, ttl, interval, timeout)
}

// NewBoundedWorkerLeaseSupervisor uses the same single-use renewal loop but
// permits a trusted handoff to shorten the local observation window.
func NewBoundedWorkerLeaseSupervisor(key WorkerLeaseKey, renewer BoundedWorkerLeaseRenewer, revision int64, ttl, interval, timeout time.Duration) (*WorkerLeaseSupervisor, error) {
	if renewer == nil {
		return nil, errors.New("missing bounded lease renewal authority")
	}
	return newWorkerLeaseSupervisor(key, renewer.RenewBounded, revision, ttl, interval, timeout)
}

func newWorkerLeaseSupervisor(key WorkerLeaseKey, renew leaseRenewal, revision int64, ttl, interval, timeout time.Duration) (*WorkerLeaseSupervisor, error) {
	if !key.valid() || renew == nil || revision <= 0 || revision == 1<<63-1 {
		return nil, errors.New("invalid lease supervisor identity")
	}
	if _, err := leaseTTL(ttl); err != nil {
		return nil, err
	}
	if interval <= 0 || interval > ttl/3 || timeout <= 0 || timeout > interval {
		return nil, errors.New("invalid lease renewal cadence")
	}
	return &WorkerLeaseSupervisor{key: key, renew: renew, initialRevision: revision, ttl: ttl, interval: interval, timeout: timeout, stop: make(chan struct{}), done: make(chan struct{})}, nil
}

// Owns identifies this immutable local lifecycle, not a database grant.
func (s *WorkerLeaseSupervisor) Owns(key WorkerLeaseKey) bool {
	return s != nil && s.renew != nil && key == s.key
}

func (s *WorkerLeaseSupervisor) Ready(key WorkerLeaseKey) bool {
	if !s.Owns(key) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started && !s.stopped && !s.stopRequested && s.ctx.Err() == nil && time.Now().Before(s.validUntil)
}

// Stop permanently prevents further local renewals and waits for Run to
// exit. A renewal already admitted to the loop is allowed to finish within
// its existing deadline: a graceful stop must not itself create an ambiguous
// cross-database mutation. No database revision or revocation is inferred.
// Waiting cancellation never reopens the supervisor or cancels the admitted
// renewal. Independent cancellation of Run may still interrupt it.
func (s *WorkerLeaseSupervisor) Stop(ctx context.Context) error {
	if s == nil || s.renew == nil {
		return errors.New("missing lease supervisor")
	}
	s.mu.Lock()
	if !s.stopRequested {
		s.stopRequested = true
		s.validUntil = time.Time{}
		close(s.stop)
	}
	if !s.started && !s.stopped {
		s.stopped = true
		close(s.done)
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run immediately confirms a renewal, then renews serially. The caller owns
// the process lifecycle and context. A failed/uncertain renewal, missed local
// deadline or cancellation is terminal; no issue, revoke or retry is implicit.
func (s *WorkerLeaseSupervisor) Run(ctx context.Context) error {
	if s == nil {
		return errors.New("missing lease supervisor")
	}
	s.mu.Lock()
	if s.started || s.stopped || s.stopRequested || s.renew == nil {
		s.mu.Unlock()
		return errors.New("lease supervisor already used or invalid")
	}
	s.started = true
	s.ctx = ctx
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.stopped = true
		s.validUntil = time.Time{}
		close(s.done)
		s.mu.Unlock()
	}()
	revision := s.initialRevision
	var previous time.Time
	for {
		// Admit one renewal under the same lock as Stop. A stop that wins
		// this boundary prevents the mutation; otherwise Stop joins Run.
		s.mu.Lock()
		stopping := s.stopRequested
		s.mu.Unlock()
		if stopping {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		start := time.Now()
		if !previous.IsZero() && !start.Before(previous) {
			return errors.New("local lease deadline elapsed")
		}
		if revision == 1<<63-1 {
			return errors.New("lease revision exhausted")
		}
		bounded, cancel := context.WithTimeout(ctx, s.timeout)
		next, until, err := s.renew(bounded, s.key, revision, s.ttl)
		late := bounded.Err()
		cancel()
		if err != nil {
			return err
		}
		if late != nil {
			return late
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		if cap := start.Add(s.ttl); until.After(cap) {
			until = cap
		}
		if next != revision+1 || !now.Before(until) || (!previous.IsZero() && !now.Before(previous)) {
			return errors.New("invalid or late lease renewal")
		}
		s.mu.Lock()
		if s.stopRequested {
			s.mu.Unlock()
			return nil
		}
		s.validUntil = until
		s.mu.Unlock()
		revision = next
		previous = until
		timer := time.NewTimer(s.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-s.stop:
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}
