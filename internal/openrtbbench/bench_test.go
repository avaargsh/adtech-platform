package openrtbbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

func TestNearestRank(t *testing.T) {
	if got := percentiles(nil); got != nil {
		t.Fatal(got)
	}
	got := percentiles([]int64{100, 1, 10, 20})
	if got.P50 != 10 || got.P95 != 100 || got.P99 != 100 {
		t.Fatal(got)
	}
}

func TestAccounting(t *testing.T) {
	samples := []sample{
		{kind: candidate, ns: 100}, {kind: candidate, ns: 200, timedOut: true},
		{kind: noFill, ns: 300, timedOut: true}, {kind: busy, ns: 10},
		{kind: contextError, ns: 400}, {kind: requestError, ns: 20},
		{kind: otherError, ns: 30},
	}
	r := summarize(samples, time.Second)
	if r.Attempts != 7 || r.Candidate.Count != 2 || r.NoFill.Count != 1 ||
		r.Busy.Count != 1 || r.ContextError.Count != 1 || r.RequestError.Count != 1 ||
		r.OtherError.Count != 1 || r.TimedOut != 2 || r.OfferedQPS != 7 || r.AcceptedQPS != 3 {
		t.Fatal(r)
	}
	if r.Candidate.Latency.P50 != 100 || r.Busy.Latency.P99 != 10 {
		t.Fatal(r)
	}
	if got := classify(openrtbdemo.Result{}, openrtbdemo.ErrBusy); got != busy {
		t.Fatal(got)
	}
}

func TestRun(t *testing.T) {
	c := Config{Requests: 30, Warmup: 3, Workers: 2, DSPs: 3, Admission: 2, Slots: 6,
		TmaxMS: 1000, BidTimeoutMS: 900, DeadlineMS: 10000}
	for _, noBid := range []bool{false, true} {
		c.NoBid = noBid
		r, err := Run(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		if r.Attempts != 30 || r.Busy.Count != 0 || r.ContextError.Count != 0 ||
			r.RequestError.Count != 0 || r.OtherError.Count != 0 || r.TimedOut != 0 {
			t.Fatal(r)
		}
		if noBid && r.NoFill.Count != 30 || !noBid && r.Candidate.Count != 30 {
			t.Fatal(r)
		}
		if r.ElapsedNS <= 0 || r.AcceptedQPS <= 0 || r.GoVersion == "" || !r.NonBillable {
			t.Fatal(r)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, c); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.Requests = MaxRequests + 1
	if _, err := Run(context.Background(), c); err == nil {
		t.Fatal("accepted excessive sample count")
	}
}
