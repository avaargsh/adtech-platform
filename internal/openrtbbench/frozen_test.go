package openrtbbench

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestFrozenPairedBenchmark(t *testing.T) {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.Seed = 42
	cfg.BudgetNano = 3_000_000_000
	b, err := predict.FitFrozenRTBBundle(cfg, 101, []uint64{701, 702})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := predict.EncodeFrozenRTBBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Requests: 20, Warmup: 2, Workers: 2, DSPs: 3, Admission: 2, Slots: 6,
		TmaxMS: 1000, BidTimeoutMS: 900, DeadlineMS: 10000}
	r, err := RunFrozenPaired(context.Background(), c, raw, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != FrozenPairVersion || r.ModelSHA256 != b.Artifact.ModelSHA256 ||
		r.CalibrationSHA256 != b.Artifact.CalibrationSHA256 || r.GateSHA256 != b.Gate.SHA256 ||
		r.FrozenMethod != b.Gate.Selected || r.BaselineMethod != predict.CalibrationPlatt ||
		r.SameCalibration != (b.Gate.Selected == predict.CalibrationPlatt) ||
		r.WinnerPriceMicroCPM != 1000002 || r.WinnerAdapterID != "dsp-02" ||
		len(r.Pairs) != 2 || r.Pairs[0].First != "platt" || r.Pairs[1].First != "frozen" {
		t.Fatal(r)
	}
	for _, p := range r.Pairs {
		if !p.Comparable || p.Platt.Config != c || p.Frozen.Config != c ||
			!complete(p.Platt) || !complete(p.Frozen) ||
			p.Platt.ElapsedNS <= 0 || p.Frozen.ElapsedNS <= 0 {
			t.Fatal(p)
		}
	}
	base, err := predict.EncodeRTBCalibratedArtifact(b.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	b.Gate.SHA256 = "invalid"
	tampered, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]byte{base, tampered, []byte("{}"), make([]byte, predict.MaxFrozenRTBBundleBytes+1)} {
		if _, err := RunFrozenPaired(context.Background(), c, invalid, 1); err == nil {
			t.Fatal("invalid bundle accepted")
		}
	}
	for _, n := range []int{0, MaxPairs + 1} {
		if _, err := RunFrozenPaired(context.Background(), c, raw, n); err == nil {
			t.Fatal("invalid pair count accepted")
		}
	}
	c.NoBid = true
	if _, err := RunFrozenPaired(context.Background(), c, raw, 1); err == nil {
		t.Fatal("invalid no-bid configuration")
	}
	c.NoBid = false
	c.Requests = MaxRequests/4 + 1
	if _, err := RunFrozenPaired(context.Background(), c, raw, 2); err == nil {
		t.Fatal("aggregate request limit ignored")
	}
	c.Requests = 20
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RunFrozenPaired(ctx, c, raw, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
