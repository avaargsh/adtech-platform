package addecision

import (
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
	"github.com/avaargsh/adtech-platform/algorithms/predict"
)

func calibratedFixture(t *testing.T) predict.CalibratedArtifact {
	t.Helper()
	ds, err := contextdata.Generate(contextdata.DefaultConfig())
	if err != nil { t.Fatal(err) }
	report, err := predict.Run(ds)
	if err != nil { t.Fatal(err) }
	cal, err := predict.Calibrate(ds)
	if err != nil { t.Fatal(err) }
	a, err := predict.NewCalibratedArtifact(report, cal)
	if err != nil { t.Fatal(err) }
	return a
}

func TestProposeUsesCalibratedProbabilities(t *testing.T) {
	a := calibratedFixture(t)
	c := Candidate{ID: "ad-1", Context: predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"},
		ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 1_000_000_000_000,
		RemainingNano: 1_000_000_000_000, FloorMicroCPM: 1, ShadingBPS: 10000}
	got, err := Propose(a, c)
	if err != nil { t.Fatal(err) }
	if !got.Scores.Calibrated || got.Decision.Reason != Eligible || got.Decision.BidMicroCPM <= 0 {
		t.Fatal("expected eligible calibrated proposal", got)
	}
	wantCTR := int64(got.Scores.CalibratedCTR * 10000)
	wantCVR := int64(got.Scores.CalibratedCVR * 10000)
	if got.CTRBPS != wantCTR || got.CVRBPS != wantCVR {
		t.Fatal("probabilities were not rounded down to basis points", got)
	}
}

func TestRankStableAndEligibilityFirst(t *testing.T) {
	a := calibratedFixture(t)
	base := Candidate{Context: predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"},
		ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 1_000_000_000_000,
		RemainingNano: 1_000_000_000_000, FloorMicroCPM: 1, ShadingBPS: 10000}
	items := []Candidate{
		{ID: "z-small", Context: base.Context, ConversionValueNano: 100_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000},
		{ID: "blocked", Context: base.Context, ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: 0, FloorMicroCPM: 1, ShadingBPS: 10000},
		{ID: "a-large", Context: base.Context, ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000},
		{ID: "b-large", Context: base.Context, ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000},
	}
	got, err := Rank(a, items)
	if err != nil { t.Fatal(err) }
	if len(got) != 4 || got[0].Candidate.ID != "a-large" || got[1].Candidate.ID != "b-large" ||
		got[2].Candidate.ID != "z-small" || got[3].Candidate.ID != "blocked" ||
		got[3].Decision.Reason != InsufficientBudget {
		t.Fatalf("unexpected deterministic rank: %+v", got)
	}
	again, err := Rank(a, items)
	if err != nil || len(again) != len(got) { t.Fatal("rank replay failed", err) }
	for i := range got {
		if got[i].Candidate.ID != again[i].Candidate.ID || got[i].Decision != again[i].Decision {
			t.Fatal("ranking is not deterministic")
		}
	}
}

func TestShadingAndFloorAreConservative(t *testing.T) {
	a := calibratedFixture(t)
	base := Candidate{ID: "shade", Context: predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"},
		ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: 1_000_000_000_000,
		RemainingNano: 1_000_000_000_000, FloorMicroCPM: 1, ShadingBPS: 5000}
	shaded, err := Propose(a, base)
	if err != nil || shaded.Decision.Reason != Eligible { t.Fatal(shaded, err) }
	base.FloorMicroCPM = shaded.Decision.BidMicroCPM + 1
	blocked, err := Propose(a, base)
	if err != nil || blocked.Decision.Reason != BelowFloor || blocked.Decision.BidMicroCPM != 0 {
		t.Fatal("floor must not raise bid", blocked, err)
	}
}

func TestRankRejectsInvalidCandidatesWithoutPartialResult(t *testing.T) {
	a := calibratedFixture(t)
	base := Candidate{ID: "one", Context: predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"},
		ConversionValueNano: 1000, MaxBidMicroCPM: 1000, RemainingNano: 1000, FloorMicroCPM: 1, ShadingBPS: 10000}
	for _, items := range [][]Candidate{
		nil,
		{base, base},
		{{ID: "", Context: base.Context, ConversionValueNano: 1000, MaxBidMicroCPM: 1000, RemainingNano: 1000, ShadingBPS: 10000}},
		{{ID: "bad", Context: base.Context, ConversionValueNano: 0, MaxBidMicroCPM: 1000, RemainingNano: 1000, ShadingBPS: 10000}},
		{{ID: "bad", Context: predict.Context{Device: "other", Placement: "feed", Category: "grocery"}, ConversionValueNano: 1000, MaxBidMicroCPM: 1000, RemainingNano: 1000, ShadingBPS: 10000}},
	} {
		got, err := Rank(a, items)
		if err == nil || got != nil { t.Fatal("invalid candidate accepted", got, err) }
	}
}
