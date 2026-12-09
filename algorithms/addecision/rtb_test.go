package addecision

import (
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/bidpolicy"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestRTBProposalPolicyParity(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000
	a, err := predict.FitRTBCalibratedArtifact(cfg, 101)
	if err != nil {
		t.Fatal(err)
	}
	c := RTBCandidate{
		ID: "model-dsp", Features: simulator.PrebidFeatures{
			Context: simulator.ObservableContext{Device: "mobile", Placement: "banner"},
			FloorMicroCPM: 0,
		},
		ConversionValueNano: 100_000_000_000,
		MaxBidMicroCPM: 100000, RemainingNano: 100000, ShadingBPS: 8500,
	}
	p, err := ProposeRTB(a, c)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Score(c.Features)
	if err != nil {
		t.Fatal(err)
	}
	want, err := bidpolicy.ProposeScoresWithShading(predict.Scores{
		CTR: s.CalibratedCTR, CVR: s.CalibratedCVR, Joint: s.CalibratedJoint,
	}, c.ConversionValueNano, c.MaxBidMicroCPM, c.RemainingNano, 0, c.ShadingBPS)
	if err != nil || p.Decision != want || p.Scores != s ||
		p.ModelSHA256 != a.ModelSHA256 || p.CalibrationSHA256 != a.CalibrationSHA256 ||
		!p.NonBillable || p.Decision.Reason != Eligible || p.Decision.BidMicroCPM != c.MaxBidMicroCPM {
		t.Fatal(p, want, err)
	}
	again, err := ProposeRTB(a, c)
	if err != nil || again != p {
		t.Fatal("nondeterministic proposal", again, err)
	}
	for _, tc := range []struct {
		name string
		change func(*RTBCandidate)
		reason Reason
	}{
		{"floor", func(c *RTBCandidate) { c.Features.FloorMicroCPM = 100001 }, BelowFloor},
		{"budget", func(c *RTBCandidate) { c.RemainingNano = 0 }, InsufficientBudget},
		{"zero", func(c *RTBCandidate) { c.ShadingBPS = 0 }, ZeroValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := c
			tc.change(&b)
			got, err := ProposeRTB(a, b)
			if err != nil || got.Decision.Reason != tc.reason || got.Decision.BidMicroCPM != 0 {
				t.Fatal(got, err)
			}
		})
	}
	b := c
	b.Features.Context.Device = "unknown"
	if got, err := ProposeRTB(a, b); err == nil || got != (RTBProposal{}) {
		t.Fatal("invalid feature accepted", got, err)
	}
	a.CTR.Weights[0]++
	if got, err := ProposeRTB(a, c); err == nil || got != (RTBProposal{}) {
		t.Fatal("tampered artifact accepted", got, err)
	}
}
