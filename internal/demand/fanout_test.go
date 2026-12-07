package demand

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

type stub func(context.Context, Request) (Quote, bool, error)

func (f stub) Bid(ctx context.Context, r Request) (Quote, bool, error) { return f(ctx, r) }
func request() Request {
	return Request{AuctionID: "a", ImpressionID: "i", Auction: auction.Request{Currency: "USD", Floor: 100}}
}
func good(price auction.Price) stub {
	return func(context.Context, Request) (Quote, bool, error) {
		return Quote{BidID: "b", Currency: "USD", Price: price}, true, nil
	}
}
func newEngine(t *testing.T, limit int, timeout time.Duration, adapters []Adapter) *Engine {
	t.Helper()
	e, err := New(limit, timeout, adapters)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func TestCollectsSortedTrustedBiddersAndFilters(t *testing.T) {
	e := newEngine(t, 4, time.Second, []Adapter{{"z", good(200)}, {"a", good(300)}, {"floor", good(99)}, {"empty", stub(func(context.Context, Request) (Quote, bool, error) { return Quote{}, false, nil })}, {"failed", stub(func(context.Context, Request) (Quote, bool, error) { return Quote{}, false, errors.New("failure") })}})
	got, err := e.Query(context.Background(), request())
	if err != nil || got.TimedOut || len(got.Bids) != 2 || got.Bids[0].BidderID != "a" || got.Bids[1].BidderID != "z" {
		t.Fatalf("got %+v %v", got, err)
	}
	win, ok, err := auction.Clear(request().Auction, got.Bids)
	if err != nil || !ok || win.Price != 300 {
		t.Fatalf("winner %+v %v %v", win, ok, err)
	}
}
func TestTimeoutReturnsWithoutWaitingForUncooperativeBidder(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	entered := make(chan struct{})
	slow := stub(func(context.Context, Request) (Quote, bool, error) {
		close(entered)
		<-release
		return Quote{"late", "USD", 999}, true, nil
	})
	e := newEngine(t, 2, 100*time.Millisecond, []Adapter{{"fast", good(200)}, {"slow", slow}})
	result := make(chan Result, 1)
	go func() { r, _ := e.Query(context.Background(), request()); result <- r }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("slow adapter never entered")
	}
	select {
	case r := <-result:
		if !r.TimedOut || len(r.Bids) != 1 || r.Bids[0].BidderID != "fast" {
			t.Fatalf("got %+v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("query waited for blocked adapter")
	}
}
func TestSharedConcurrencyBoundAcrossQueries(t *testing.T) {
	var active, peak atomic.Int32
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	defer close(release)
	s := stub(func(ctx context.Context, _ Request) (Quote, bool, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return Quote{}, false, nil
	})
	e := newEngine(t, 2, time.Second, []Adapter{{"a", s}, {"b", s}, {"c", s}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := e.Query(ctx, request()); done <- err }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("workers did not enter")
		}
	}
	select {
	case <-entered:
		t.Fatal("global limit exceeded")
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	for i := 0; i < 2; i++ {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	}
	if peak.Load() > 2 {
		t.Fatal("global peak exceeded")
	}
}
func TestRejectsBadConfigAndRequest(t *testing.T) {
	for _, a := range [][]Adapter{nil, {{"", good(1)}}, {{"a", nil}}, {{"a", good(1)}, {"a", good(2)}}} {
		if _, err := New(1, time.Second, a); err == nil {
			t.Fatal("bad config accepted")
		}
	}
	e := newEngine(t, 1, time.Second, []Adapter{{"a", good(100)}})
	r := request()
	r.ImpressionID = ""
	if _, err := e.Query(context.Background(), r); err == nil {
		t.Fatal("bad request accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Query(ctx, request()); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
