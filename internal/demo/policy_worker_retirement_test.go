package demo

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

type retirementRenewFunc func(context.Context, configsnapshot.WorkerLeaseKey, int64, time.Duration) (int64, error)

func (f retirementRenewFunc) Renew(c context.Context, k configsnapshot.WorkerLeaseKey, r int64, ttl time.Duration) (int64, error) {
	return f(c, k, r, ttl)
}

func TestQuiesceSupervisedWorkerDrainsBeforeStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := configsnapshot.WorkerLeaseKey{TenantID: "retire", Generation: 1, WorkerID: "worker", LeaseID: "lease"}
	s, err := configsnapshot.NewWorkerLeaseSupervisor(key, retirementRenewFunc(func(_ context.Context, _ configsnapshot.WorkerLeaseKey, r int64, _ time.Duration) (int64, error) {
		return r + 1, nil
	}), 1, 9*time.Second, 2*time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	for !s.Ready(key) {
		select {
		case <-ctx.Done():
			t.Fatal("supervisor not ready")
		case <-time.After(time.Millisecond):
		}
	}
	receipt := configsnapshot.RuntimeActivation{Generation: 1, SnapshotVersion: "snapshot", RuntimeVersion: "runtime", WorkerIDs: []string{key.WorkerID}}
	gate := &EffectiveAuctionGate{tenant: key.TenantID, worker: key.WorkerID, sourceFenced: true, timeout: time.Second,
		read: func(context.Context, string) (configsnapshot.RuntimeActivation, bool, error) {
			return receipt, true, nil
		},
		lease: &leaseAdmission{key: key, supervisor: s, ready: s.Ready, read: func(context.Context, configsnapshot.WorkerLeaseKey) (bool, error) { return true, nil }}}
	entered, release := make(chan struct{}), make(chan struct{})
	stage := &StagedWorkerRuntime{identity: preparedConfirmation{tenant: key.TenantID, generation: 1, snapshotVersion: "snapshot", runtimeVersion: "runtime"}, worker: key.WorkerID, leaseID: key.LeaseID, sourceFenced: true, handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
			w.WriteHeader(200)
		case <-r.Context().Done():
			w.WriteHeader(500)
		}
	})}
	if err := gate.Adopt(ctx, stage); err != nil {
		t.Fatal(err)
	}
	send := func() int {
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/auction", nil).WithContext(ctx))
		return w.Code
	}
	finished := make(chan int, 1)
	go func() { finished <- send() }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("handler not entered")
	}
	wait, stop := context.WithCancel(ctx)
	stop()
	if err := QuiesceSupervisedWorker(wait, gate); !errors.Is(err, context.Canceled) {
		t.Fatalf("drain cancellation: %v", err)
	}
	if draining, n := gate.DrainStatus(); !draining || n != 1 || !s.Ready(key) {
		t.Fatal("retirement stopped renewal before pinned request drained")
	}
	if code := send(); code != 503 {
		t.Fatalf("draining gate admitted fresh request: %d", code)
	}
	quiesced := make(chan error, 1)
	go func() { quiesced <- QuiesceSupervisedWorker(ctx, gate) }()
	select {
	case err := <-quiesced:
		t.Fatalf("quiescence completed before pinned request: %v", err)
	default:
	}
	close(release)
	select {
	case code := <-finished:
		if code != 200 {
			t.Fatalf("pinned request was canceled: %d", code)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-quiesced; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if draining, n := gate.DrainStatus(); !draining || n != 0 || s.Ready(key) || s.Run(ctx) == nil {
		t.Fatal("quiesced gate or supervisor remained available")
	}
}
