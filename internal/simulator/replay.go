// Package simulator implements offline synthetic auction replay, not billing.
package simulator

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

// Scenario contains ordered, pre-generated rounds in a single currency.
// BudgetsNano are simulated billionths of a currency unit per bidder.
type Scenario struct {
	Currency    string
	BudgetsNano map[string]int64
	Rounds      []Round
}

type Round struct {
	ID    string
	Floor auction.Price
	Bids  []auction.Bid
}

type Decision struct {
	RoundID  string
	Filled   bool
	Winner   auction.Bid
	CostNano int64
}

type Result struct {
	Decisions     []Decision
	RemainingNano map[string]int64
}

// Replay assumes each filled synthetic round immediately incurs one impression
// cost. One micro-CPM unit equals one nano-currency unit per impression.
// It never mutates its input or grants actual delivery or billing authority.
// Invalid scenarios return no partial result. Round order is significant.
func Replay(s Scenario) (Result, error) {
	if _, _, err := auction.Clear(auction.Request{Currency: s.Currency}, nil); err != nil {
		return Result{}, err
	}
	remaining := make(map[string]int64, len(s.BudgetsNano))
	for id, amount := range s.BudgetsNano {
		if id == "" || amount < 0 {
			return Result{}, fmt.Errorf("invalid synthetic budget for %q", id)
		}
		remaining[id] = amount
	}
	result := Result{Decisions: make([]Decision, 0, len(s.Rounds)), RemainingNano: remaining}
	seen := make(map[string]bool, len(s.Rounds))
	for _, round := range s.Rounds {
		if round.ID == "" || seen[round.ID] {
			return Result{}, fmt.Errorf("missing or duplicate round ID %q", round.ID)
		}
		seen[round.ID] = true
		req := auction.Request{Currency: s.Currency, Floor: round.Floor}
		// Validate duplicates even when they would be excluded by budget.
		if _, _, err := auction.Clear(req, round.Bids); err != nil {
			return Result{}, fmt.Errorf("round %q: %w", round.ID, err)
		}
		eligible := make([]auction.Bid, 0, len(round.Bids))
		for _, b := range round.Bids {
			balance, ok := remaining[b.BidderID]
			if !ok {
				return Result{}, fmt.Errorf("round %q: unknown bidder %q", round.ID, b.BidderID)
			}
			if b.Price > 0 && int64(b.Price) <= balance {
				eligible = append(eligible, b)
			}
		}
		winner, filled, err := auction.Clear(req, eligible)
		if err != nil {
			return Result{}, fmt.Errorf("round %q: %w", round.ID, err)
		}
		d := Decision{RoundID: round.ID, Filled: filled, Winner: winner}
		if filled {
			d.CostNano = int64(winner.Price)
			remaining[winner.BidderID] -= d.CostNano
		}
		result.Decisions = append(result.Decisions, d)
	}
	return result, nil
}
