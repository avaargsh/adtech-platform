// Package bidding provides offline, bounded expected-value bid proposals.
// A proposal is not a reservation, delivery authorization, or billable charge.
package bidding

import (
	"fmt"
	"math/big"
)

const scale int64 = 10000
const maxValueNano int64 = 1000000000000

// Input uses basis points for probabilities and shading. Micro-CPM is
// numerically equal to nano currency per single impression.
type Input struct {
	CTRBPS, ConditionalCVRBPS, ShadingBPS                   int64
	ValueNano, MaxBidMicroCPM, RemainingNano, FloorMicroCPM int64
}

// Candidate rounds down once, caps by campaign limit and remaining budget,
// and abstains below the floor rather than increasing the proposal.
func Candidate(in Input) (int64, error) {
	for _, v := range []int64{in.CTRBPS, in.ConditionalCVRBPS, in.ShadingBPS} {
		if v < 0 || v > scale {
			return 0, fmt.Errorf("invalid basis points")
		}
	}
	if in.ValueNano <= 0 || in.ValueNano > maxValueNano || in.MaxBidMicroCPM < 0 || in.RemainingNano < 0 || in.FloorMicroCPM < 0 {
		return 0, fmt.Errorf("invalid value or bid constraint")
	}
	// Intermediate products may exceed int64, while the quotient cannot
	// exceed ValueNano because each factor is in [0, scale].
	n := big.NewInt(in.ValueNano)
	for _, v := range []int64{in.CTRBPS, in.ConditionalCVRBPS, in.ShadingBPS} {
		n.Mul(n, big.NewInt(v))
	}
	n.Quo(n, big.NewInt(scale*scale*scale))
	bid := min(n.Int64(), in.MaxBidMicroCPM, in.RemainingNano)
	if bid < in.FloorMicroCPM {
		return 0, nil
	}
	return bid, nil
}
