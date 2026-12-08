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
	return &WorkerLeaseSupervisor{key: key, renew: renew, initialRevision: revision, ttl: ttl, interval: interval, timeout: timeout}, nil
}

func (s *WorkerLeaseSupervisor) Ready(key WorkerLeaseKey) bool {
	if s == nil || key != s.key {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started && !s.stopped && s.ctx.Err() == nil && time.Now().Before(s.validUntil)
}

// Run immediately confirms a renewal, then renews serially. The caller owns
// the process lifecycle and context. A failed/uncertain renewal, missed local
// deadline or cancellation is terminal; no issue, revoke or retry is implicit.
func (s *WorkerLeaseSupervisor) Run(ctx context.Context) error {
	if s == nil {
		return errors.New("missing lease supervisor")
	}
	s.mu.Lock()
	if s.started || s.renew == nil {
		s.mu.Unlock()
		return errors.New("lease supervisor already used or invalid")
	}
	s.started = true
	s.ctx = ctx
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.stopped = true; s.validUntil = time.Time{}; s.mu.Unlock() }()
	revision := s.initialRevision
	var previous time.Time
	for {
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
		s.validUntil = until
		s.mu.Unlock()
		revision = next
		previous = until
		timer := time.NewTimer(s.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
