package openrtbdemo

import (
	"context"
	"testing"
	"time"
)

func TestObservedAuctionTrace(t *testing.T) {
	f, err := New(config(
		Scenario{AdapterID: "b", Seat: "seat-b", Quote: quote("b1", 2300000)},
		Scenario{AdapterID: "a", Seat: "seat-a", Quote: quote("a1", 1500000)},
		Scenario{AdapterID: "c", Seat: "seat-c", Quote: quote("c1", 999999)},
		Scenario{AdapterID: "d", Seat: "seat-d"},
	))
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunWithTrace(context.Background(), []byte(request))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Auction.NonBillable || got.Auction.AuctionID != "auction-1" ||
		got.FloorMicroCPM != 1000000 || got.Auction.Winner == nil ||
		got.Auction.Winner.AdapterID != "b" || got.Reason != "FIRST_PRICE_WINNER" ||
		len(got.EligibleBids) != 2 || got.EligibleBids[0].AdapterID != "a" ||
		got.EligibleBids[0].PriceMicroCPM != 1500000 ||
		got.EligibleBids[1] != *got.Auction.Winner || got.ElapsedNanos < 0 {
		t.Fatalf("unexpected trace: %+v", got)
	}
}

func TestObservedAuctionTraceNoFillAndInvalid(t *testing.T) {
	f, err := New(config(Scenario{AdapterID: "a", Seat: "seat-a", Quote: quote("a1", 999999)}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunWithTrace(context.Background(), []byte(request))
	if err != nil || got.Reason != "NO_ELIGIBLE_BID_OBSERVED" ||
		got.Auction.Status != "NO_FILL" || got.EligibleBids == nil || len(got.EligibleBids) != 0 {
		t.Fatalf("unexpected no-fill: %+v, %v", got, err)
	}
	bad, err := f.RunWithTrace(context.Background(), []byte("invalid"))
	if err == nil || bad.Auction.NonBillable || bad.EligibleBids != nil {
		t.Fatal("invalid request returned evidence")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if bad, err := f.RunWithTrace(ctx, []byte(request)); err == nil || bad.EligibleBids != nil {
		t.Fatal("cancelled request returned evidence")
	}
}

func TestObservedAuctionTraceTimeout(t *testing.T) {
	c := config(Scenario{AdapterID: "slow", Seat: "seat-slow", Quote: quote("slow1", 2000000), Delay: time.Second})
	c.BidTimeout = 10 * time.Millisecond
	f, err := New(c)
	if err != nil { t.Fatal(err) }
	got, err := f.RunWithTrace(context.Background(), []byte(request))
	if err != nil || !got.Auction.TimedOut || got.Auction.Winner != nil ||
		got.Reason != "PARTIAL_TIMEOUT_NO_ELIGIBLE_BID" || len(got.EligibleBids) != 0 {
		t.Fatalf("unexpected timeout trace: %+v, %v", got, err)
	}
}
