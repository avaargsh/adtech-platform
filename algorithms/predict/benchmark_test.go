package predict

import (
	"math"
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
	if got.Artifact != reversed.Artifact || !reflect.DeepEqual(got.Aggregate, reversed.Aggregate) || !reflect.DeepEqual(got.Holdouts[0], reversed.Holdouts[2]) ||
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

func TestAggregateHoldoutMetricsUsesPopulationDeviation(t *testing.T) {
	holds := []HoldoutReport{
		{CTR: CalibrationTask{Raw: Metrics{AUC: .5, LogLoss: .9, Brier: .3, Calibration: Calibration{ECE: .09}}, Calibrated: Metrics{AUC: .5, LogLoss: .8, Brier: .25, Calibration: Calibration{ECE: .08}}}, CVR: CalibrationTask{Raw: Metrics{AUC: .4, LogLoss: .9, Brier: .3, Calibration: Calibration{ECE: .09}}, Calibrated: Metrics{AUC: .4, LogLoss: .8, Brier: .25, Calibration: Calibration{ECE: .08}}}},
		{CTR: CalibrationTask{Raw: Metrics{AUC: .7, LogLoss: .7, Brier: .2, Calibration: Calibration{ECE: .06}}, Calibrated: Metrics{AUC: .7, LogLoss: .7, Brier: .20, Calibration: Calibration{ECE: .06}}}, CVR: CalibrationTask{Raw: Metrics{AUC: .6, LogLoss: .7, Brier: .2, Calibration: Calibration{ECE: .06}}, Calibrated: Metrics{AUC: .6, LogLoss: .7, Brier: .20, Calibration: Calibration{ECE: .06}}}},
		{CTR: CalibrationTask{Raw: Metrics{AUC: .9, LogLoss: .5, Brier: .1, Calibration: Calibration{ECE: .03}}, Calibrated: Metrics{AUC: .9, LogLoss: .6, Brier: .15, Calibration: Calibration{ECE: .04}}}, CVR: CalibrationTask{Raw: Metrics{AUC: .8, LogLoss: .5, Brier: .1, Calibration: Calibration{ECE: .03}}, Calibrated: Metrics{AUC: .8, LogLoss: .6, Brier: .15, Calibration: Calibration{ECE: .04}}}},
	}
	got := aggregateHoldouts(holds)
	if got.HoldoutCount != 3 {
		t.Fatalf("holdout count = %d", got.HoldoutCount)
	}
	check := func(name string, m MetricAggregate, mean, sd, min, max float64) {
		t.Helper()
		if math.Abs(m.Mean-mean)>1e-12 || math.Abs(m.StdDev-sd)>1e-12 || m.Min!=min || m.Max!=max {
			t.Errorf("%s = %+v", name, m)
		}
	}
	check("CTR raw AUC", got.CTR.Raw.AUC, .7, math.Sqrt(.08/3), .5, .9)
	check("CTR raw LogLoss", got.CTR.Raw.LogLoss, .7, math.Sqrt(.08/3), .5, .9)
	check("CTR raw Brier", got.CTR.Raw.Brier, .2, math.Sqrt(.02/3), .1, .3)
	check("CTR raw ECE", got.CTR.Raw.ECE, .06, math.Sqrt(.0018/3), .03, .09)
	check("CTR calibrated LogLoss", got.CTR.Calibrated.LogLoss, .7, math.Sqrt(.02/3), .6, .8)
	check("CVR raw AUC", got.CVR.Raw.AUC, .6, math.Sqrt(.08/3), .4, .8)
	check("CVR calibrated ECE", got.CVR.Calibrated.ECE, .06, math.Sqrt(.0008/3), .04, .08)
}

