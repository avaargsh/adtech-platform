// Package bidpolicy proposes offline first-price bids. It does not reserve funds.
package bidpolicy

import "fmt"

const MaxValueNano int64 = 1_000_000_000_000
const probabilityScale int64 = 10_000

type Input struct {
	CTRBPS, CVRBPS                                                    int64 // CVR is conditional on click.
	ConversionValueNano, MaxBidMicroCPM, RemainingNano, FloorMicroCPM int64
}

type Reason string

const (
	Eligible           Reason = "eligible"
	ZeroValue          Reason = "zero_value"
	BelowFloor         Reason = "below_floor"
	InsufficientBudget Reason = "insufficient_budget"
)

type Decision struct {
	ExpectedValueNano int64
	BidMicroCPM       int64
	Reason            Reason
}

// Propose rounds expected value down, applies the bid cap, then rejects bids
// below the floor or above the supplied budget snapshot. One micro-CPM equals
// one nano currency unit per impression. No currency conversion is performed.
func Propose(i Input) (Decision, error) {
	if i.CTRBPS < 0 || i.CTRBPS > probabilityScale || i.CVRBPS < 0 || i.CVRBPS > probabilityScale ||
		i.ConversionValueNano <= 0 || i.ConversionValueNano > MaxValueNano ||
		i.MaxBidMicroCPM <= 0 || i.MaxBidMicroCPM > MaxValueNano || i.RemainingNano < 0 || i.FloorMicroCPM < 0 {
		return Decision{}, fmt.Errorf("invalid offline bid input")
	}
	product := i.CTRBPS * i.CVRBPS
	scale := probabilityScale * probabilityScale
	v := i.ConversionValueNano
	// Split the multiplication to keep all intermediate values within int64.
	expected := (v/scale)*product + (v%scale)*product/scale
	d := Decision{ExpectedValueNano: expected}
	bid := min(expected, i.MaxBidMicroCPM)
	switch {
	case bid == 0:
		d.Reason = ZeroValue
	case bid < i.FloorMicroCPM:
		d.Reason = BelowFloor
	case bid > i.RemainingNano:
		d.Reason = InsufficientBudget
	default:
		d.BidMicroCPM, d.Reason = bid, Eligible
	}
	return d, nil
}
