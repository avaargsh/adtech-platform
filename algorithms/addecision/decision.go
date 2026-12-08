// Package addecision joins calibrated offline prediction with bounded bid policy.
// It has no delivery, reservation, billing, or live auction authority.
package addecision

import (
	"fmt"
	"math"
	"sort"

	"github.com/avaargsh/adtech-platform/algorithms/bidpolicy"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

type Reason = bidpolicy.Reason

const (
	Eligible           = bidpolicy.Eligible
	ZeroValue          = bidpolicy.ZeroValue
	BelowFloor         = bidpolicy.BelowFloor
	InsufficientBudget = bidpolicy.InsufficientBudget
)

type Candidate struct {
	ID                  string          `json:"id"`
	Context             predict.Context `json:"context"`
	ConversionValueNano int64           `json:"conversion_value_nano"`
	MaxBidMicroCPM      int64           `json:"max_bid_micro_cpm"`
	RemainingNano       int64           `json:"remaining_nano"`
	FloorMicroCPM       int64           `json:"floor_micro_cpm"`
	ShadingBPS          int64           `json:"shading_bps"`
}

type Proposal struct {
	Candidate Candidate                  `json:"candidate"`
	Scores    predict.CalibratedScores   `json:"scores"`
	CTRBPS    int64                      `json:"ctr_bps"`
	CVRBPS    int64                      `json:"cvr_bps"`
	Decision  bidpolicy.Decision         `json:"decision"`
}

// basisPoints always rounds down, so probability quantization cannot inflate bids.
func basisPoints(p float64) (int64, error) {
	if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
		return 0, fmt.Errorf("invalid calibrated probability")
	}
	return int64(math.Floor(p * 10000)), nil
}

func Propose(a predict.CalibratedArtifact, c Candidate) (Proposal, error) {
	if c.ID == "" {
		return Proposal{}, fmt.Errorf("candidate ID is required")
	}
	s, err := a.Score(c.Context)
	if err != nil {
		return Proposal{}, err
	}
	ctr, err := basisPoints(s.CalibratedCTR)
	if err != nil {
		return Proposal{}, err
	}
	cvr, err := basisPoints(s.CalibratedCVR)
	if err != nil {
		return Proposal{}, err
	}
	modelScores := predict.Scores{CTR: s.CalibratedCTR, CVR: s.CalibratedCVR, Joint: s.CalibratedJoint}
	d, err := bidpolicy.ProposeScoresWithShading(modelScores, c.ConversionValueNano,
		c.MaxBidMicroCPM, c.RemainingNano, c.FloorMicroCPM, c.ShadingBPS)
	if err != nil {
		return Proposal{}, err
	}
	return Proposal{Candidate: c, Scores: s, CTRBPS: ctr, CVRBPS: cvr, Decision: d}, nil
}

// Rank returns every candidate in deterministic order. Eligible proposals sort
// first, then by expected value descending, then candidate ID ascending.
// Budget is only a caller-supplied snapshot; no funds are reserved or mutated.
func Rank(a predict.CalibratedArtifact, candidates []Candidate) ([]Proposal, error) {
	if len(candidates) == 0 || len(candidates) > 1000 {
		return nil, fmt.Errorf("candidate count must be between 1 and 1000")
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]Proposal, 0, len(candidates))
	for _, c := range candidates {
		if c.ID == "" || seen[c.ID] {
			return nil, fmt.Errorf("empty or duplicate candidate ID %q", c.ID)
		}
		seen[c.ID] = true
		p, err := Propose(a, c)
		if err != nil {
			return nil, fmt.Errorf("candidate %q: %w", c.ID, err)
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i], out[j]
		le, re := left.Decision.Reason == Eligible, right.Decision.Reason == Eligible
		if le != re {
			return le
		}
		if left.Decision.ExpectedValueNano != right.Decision.ExpectedValueNano {
			return left.Decision.ExpectedValueNano > right.Decision.ExpectedValueNano
		}
		return left.Candidate.ID < right.Candidate.ID
	})
	return out, nil
}
