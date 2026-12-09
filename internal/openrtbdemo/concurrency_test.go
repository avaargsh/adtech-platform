package openrtbdemo

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demand"
)

type gatedBidder struct {
	entered chan struct{}
	release chan struct{}
}

func (b *gatedBidder) Bid(ctx context.Context, _ demand.Request) (demand.Quote, bool, error) {
	select {
	case b.entered <- struct{}{}:
	case <-ctx.Done():
		return demand.Quote{}, false, ctx.Err()
	}
	select {
	case <-b.release:
		return demand.Quote{BidID: "bid-1", Currency: "USD", Price: 2000000}, true, nil
	case <-ctx.Done():
		return demand.Quote{}, false, ctx.Err()
	}
}

func TestConcurrentFixtureAdmission(t *testing.T) {
	c := config(Scenario{AdapterID: "a", Seat: "seat-a"})
	c.RequestCeiling = 5 * time.Second
	c.BidTimeout = 4 * time.Second
	c.MaxConcurrentBids = 1
	f, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	// A synchronization-controlled bidder makes admission and the shared
	// demand slot observable without relying on sleeps or changing public APIs.
	b := &gatedBidder{entered: make(chan struct{}, 2), release: make(chan struct{}, 2)}
	f.engine, err = demand.New(1, c.BidTimeout, []demand.Adapter{{ID: "a", Bidder: b}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data := []byte(strings.Replace(request, `"tmax":500`, `"tmax":5000`, 1))
	if _, err := f.Run(ctx, []byte(`{"test":0}`)); !errors.Is(err, ErrRequest) {
		t.Fatal(err)
	}
	select {
	case <-b.entered:
		t.Fatal("invalid request reached bidder")
	default:
	}
	type outcome struct {
		result Result
		err    error
	}
	done := make(chan outcome, 2)
	start := func() {
		r, err := f.Run(ctx, data)
		done <- outcome{r, err}
	}
	waitEntry := func() {
		t.Helper()
		select {
		case <-b.entered:
		case <-ctx.Done():
			t.Fatal("bidder never entered", ctx.Err())
		}
	}
	go start()
	waitEntry()
	go start()
	for len(f.inFlight) != 2 {
		if ctx.Err() != nil {
			t.Fatal("second auction never admitted")
		}
		runtime.Gosched()
	}
	if r, err := f.Run(ctx, data); !errors.Is(err, ErrBusy) || r != (Result{}) {
		t.Fatal("third auction must fail admission", r, err)
	}
	select {
	case <-b.entered:
		t.Fatal("second bid bypassed shared slot")
	default:
	}
	b.release <- struct{}{}
	waitEntry()
	b.release <- struct{}{}
	for i := 0; i < 2; i++ {
		select {
		case x := <-done:
			if x.err != nil || x.result.Winner == nil || x.result.TimedOut || !x.result.NonBillable {
				t.Fatal(x)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(f.inFlight) != 0 {
		t.Fatal("admission leak")
	}
}

func TestFixtureRequestTmax(t *testing.T) {
	c := config(Scenario{AdapterID: "a", Seat: "seat-a", Quote: quote("bid-1", 2000000), Delay: time.Second})
	f, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Replace(request, `"tmax":500`, `"tmax":10`, 1))
	if r, err := f.Run(context.Background(), data); !errors.Is(err, context.DeadlineExceeded) || r != (Result{}) {
		t.Fatal("request deadline yielded candidate or wrong error", r, err)
	}
}
