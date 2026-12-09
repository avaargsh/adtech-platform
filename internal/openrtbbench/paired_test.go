package openrtbbench

import (
	"context"
	"errors"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestPairedBenchmark(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000
	a, err := predict.FitRTBCalibratedArtifact(cfg, 101)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := predict.EncodeRTBCalibratedArtifact(a)
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Requests: 20, Warmup: 2, Workers: 2, DSPs: 3, Admission: 2, Slots: 6,
		TmaxMS: 1000, BidTimeoutMS: 900, DeadlineMS: 10000}
	r, err := RunPaired(context.Background(), c, raw, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != PairVersion || r.ModelSHA256 != a.ModelSHA256 ||
		r.CalibrationSHA256 != a.CalibrationSHA256 || len(r.Pairs) != 2 ||
		r.Pairs[0].First != "fixed" || r.Pairs[1].First != "model" ||
		r.Device != "mobile" || r.WinnerPriceMicroCPM != 1000002 {
		t.Fatal(r)
	}
	for _, p := range r.Pairs {
		if !p.Comparable || p.Fixed.Config != c || p.Model.Config != c ||
			p.Fixed.Candidate.Count != c.Requests || p.Model.Candidate.Count != c.Requests ||
			p.Fixed.ElapsedNS <= 0 || p.Model.ElapsedNS <= 0 {
			t.Fatal(p)
		}
	}
	for _, n := range []int{0, MaxPairs + 1} {
		if _, err := RunPaired(context.Background(), c, raw, n); err == nil {
			t.Fatal("invalid pair count accepted")
		}
	}
	c.NoBid = true
	if _, err := RunPaired(context.Background(), c, raw, 1); err == nil {
		t.Fatal("invalid no-bid comparison accepted")
	}
	c.NoBid = false
	a.CTR.Weights[0]++
	if _, err := RunPaired(context.Background(), c, []byte("{}"), 1); err == nil {
		t.Fatal("invalid artifact accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunPaired(ctx, c, raw, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
