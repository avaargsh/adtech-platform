package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func bid(id string, price auction.Price) auction.Bid {
	return auction.Bid{BidderID: id, BidID: "bid-" + id, Currency: "USD", Price: price}
}

func TestReplayBudgetAndFallback(t *testing.T) {
	input := Scenario{
		Currency: "USD",
		BudgetsNano: map[string]int64{"a": 150, "b": 200},
		Rounds: []Round{
			{ID: "r1", Floor: 50, Bids: []auction.Bid{bid("b", 90), bid("a", 100)}},
			{ID: "r2", Floor: 50, Bids: []auction.Bid{bid("a", 100), bid("b", 90)}},
			{ID: "r3", Floor: 100, Bids: []auction.Bid{bid("a", 50), bid("b", 90)}},
		},
	}
	got, err := Replay(input)
	if err != nil {
		t.Fatal(err)
	}
	want := Result{
		Decisions: []Decision{
			{RoundID: "r1", Filled: true, Winner: bid("a", 100), CostNano: 100},
			{RoundID: "r2", Filled: true, Winner: bid("b", 90), CostNano: 90},
			{RoundID: "r3"},
		},
		RemainingNano: map[string]int64{"a": 50, "b": 110},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	if input.BudgetsNano["a"] != 150 || input.BudgetsNano["b"] != 200 {
		t.Fatal("input budget was mutated")
	}
	again, err := Replay(input)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("replay differs: %#v, %v", again, err)
	}
}

func TestReplayTieIndependentOfBidOrder(t *testing.T) {
	s := Scenario{Currency: "USD", BudgetsNano: map[string]int64{"a": 100, "b": 100},
		Rounds: []Round{{ID: "r", Bids: []auction.Bid{bid("b", 100), bid("a", 100)}}}}
	first, err := Replay(s)
	if err != nil {
		t.Fatal(err)
	}
	s.Rounds[0].Bids[0], s.Rounds[0].Bids[1] = s.Rounds[0].Bids[1], s.Rounds[0].Bids[0]
	second, err := Replay(s)
	if err != nil || !reflect.DeepEqual(first, second) || first.Decisions[0].Winner.BidderID != "a" {
		t.Fatalf("tie is not deterministic: %#v %#v %v", first, second, err)
	}
}

func TestReplayRejectsMalformedScenario(t *testing.T) {
	for _, tc := range []struct {
		name string
		s Scenario
	}{
		{"invalid currency", Scenario{Currency: "usd"}},
		{"negative budget", Scenario{Currency: "USD", BudgetsNano: map[string]int64{"a": -1}}},
		{"empty bidder", Scenario{Currency: "USD", BudgetsNano: map[string]int64{"": 1}}},
		{"empty round", Scenario{Currency: "USD", Rounds: []Round{{}}}},
		{"duplicate round", Scenario{Currency: "USD", Rounds: []Round{{ID: "r"}, {ID: "r"}}}},
		{"unknown bidder", Scenario{Currency: "USD", Rounds: []Round{{ID: "r", Bids: []auction.Bid{bid("a", 1)}}}}},
		{"duplicate unaffordable bid", Scenario{Currency: "USD", BudgetsNano: map[string]int64{"a": 0}, Rounds: []Round{{ID: "r", Bids: []auction.Bid{bid("a", 1), bid("a", 1)}}}}},
		{"negative floor", Scenario{Currency: "USD", Rounds: []Round{{ID: "r", Floor: -1}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Replay(tc.s)
			if err == nil || !reflect.DeepEqual(got, Result{}) {
				t.Fatalf("expected error and no partial result, got %#v, %v", got, err)
			}
		})
	}
}
