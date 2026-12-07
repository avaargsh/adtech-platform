package predict

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/contextdata"
)

func TestFrozenMultiSeedEvaluation(t *testing.T) {
	cfg := contextdata.DefaultConfig()
	seeds := []uint64{cfg.TestSeed, 901, 902}
	got, err := Benchmark(cfg, seeds)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := contextdata.Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cal, err := Calibrate(ds)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Holdouts) != 3 || !reflect.DeepEqual(got.Holdouts[0].CTR, cal.CTR) || !reflect.DeepEqual(got.Holdouts[0].CVR, cal.CVR) {
		t.Fatal("default holdout differs from standalone calibration")
	}
	for i, holdout := range got.Holdouts {
		if holdout.Seed != seeds[i] || holdout.CTR.Raw.N != cfg.TestRows ||
			holdout.CVR.Raw.N <= 0 || holdout.CVR.Raw.N >= cfg.TestRows ||
			holdout.CTR.Parameters != cal.CTR.Parameters || holdout.CVR.Parameters != cal.CVR.Parameters {
			t.Fatalf("invalid holdout or refitted calibration: %+v", holdout)
		}
	}
	reversed, err := Benchmark(cfg, []uint64{902, 901, cfg.TestSeed})
	if err != nil {
		t.Fatal(err)
	}
	if got.Artifact != reversed.Artifact || !reflect.DeepEqual(got.Holdouts[0], reversed.Holdouts[2]) ||
		!reflect.DeepEqual(got.Holdouts[2], reversed.Holdouts[0]) {
		t.Fatal("holdout order affected learned parameters or scores")
	}
}

func TestBenchmarkRejectsInvalidSeeds(t *testing.T) {
	cfg := contextdata.DefaultConfig()
	for _, seeds := range [][]uint64{nil, {cfg.TestSeed}, {cfg.TrainSeed, 901}, {901, cfg.ValidationSeed}, {901, 901}, {1, 2, 3, 4, 5, 6, 7, 8, 9}} {
		got, err := Benchmark(cfg, seeds)
		if err == nil || !reflect.DeepEqual(got, BenchmarkReport{}) {
			t.Fatalf("invalid holdouts accepted or partial report: %v", seeds)
		}
	}
}
