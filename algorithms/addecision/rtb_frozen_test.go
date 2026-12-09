package addecision

import (
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/bidpolicy"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestFrozenRTBProposalPolicyParity(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 5000
	cfg.BudgetNano = 3_000_000_000
	b, err := predict.FitFrozenRTBBundle(cfg, 101, []uint64{701, 702})
	if err != nil {
		t.Fatal(err)
	}
	s, err := predict.NewFrozenRTBScorer(b)
	if err != nil {
		t.Fatal(err)
	}
	c := RTBCandidate{ID: "frozen", Features: simulator.PrebidFeatures{
		Context: simulator.ObservableContext{Device: "mobile", Placement: "banner"}, FloorMicroCPM: 1000000,
	}, ConversionValueNano: 100_000_000_000, MaxBidMicroCPM: 2000000, RemainingNano: 2000000, ShadingBPS: 10000}
	for _, tc := range []struct {
		name string
		edit func(*RTBCandidate)
	}{
		{"eligible", func(c *RTBCandidate) {}},
		{"budget", func(c *RTBCandidate) { c.RemainingNano = 0 }},
		{"floor", func(c *RTBCandidate) { c.Features.FloorMicroCPM = 3000000 }},
		{"zero", func(c *RTBCandidate) { c.ShadingBPS = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := c
			tc.edit(&x)
			score, err := s.Score(x.Features)
			if err != nil {
				t.Fatal(err)
			}
			want, err := bidpolicy.ProposeWithShading(bidpolicy.Input{
				CTRBPS: score.CTRBPS, CVRBPS: score.CVRBPS,
				ConversionValueNano: x.ConversionValueNano, MaxBidMicroCPM: x.MaxBidMicroCPM,
				RemainingNano: x.RemainingNano, FloorMicroCPM: int64(x.Features.FloorMicroCPM),
			}, x.ShadingBPS)
			if err != nil {
				t.Fatal(err)
			}
			p, err := ProposeFrozenRTB(s, x)
			if err != nil || p.Decision != want || p.Candidate != x || !p.NonBillable ||
				p.GateSHA256 != b.Gate.SHA256 || p.CalibrationMethod != b.Gate.Selected ||
				p.ModelSHA256 != b.Artifact.ModelSHA256 || p.CalibrationSHA256 != b.Artifact.CalibrationSHA256 ||
				p.Scores.CalibratedCTR != score.CTR || p.Scores.CalibratedCVR != score.CVR ||
				p.Scores.CalibratedJoint != score.Joint ||
				p.Scores.Calibrated != (b.Gate.Selected != predict.CalibrationIdentity) {
				t.Fatal(p, want, err)
			}
			if replay, err := ProposeFrozenRTB(s, x); err != nil || replay != p {
				t.Fatal("non-deterministic proposal", err)
			}
		})
	}
	if p, err := ProposeFrozenRTB(predict.FrozenRTBScorer{}, c); err == nil || p != (RTBProposal{}) {
		t.Fatal("zero scorer accepted")
	}
	c.ID = ""
	if p, err := ProposeFrozenRTB(s, c); err == nil || p != (RTBProposal{}) {
		t.Fatal("empty ID accepted")
	}
}
