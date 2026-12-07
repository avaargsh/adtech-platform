package predict

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestRTBBenchmarkFrozenHoldouts(t *testing.T) {
	source := rtbFixture(t)
	a, err := BenchmarkRTB(source, simulator.Fixed, []uint64{43, 44})
	if err != nil {
		t.Fatal(err)
	}
	b, err := BenchmarkRTB(source, simulator.Fixed, []uint64{44, 43})
	if err != nil {
		t.Fatal(err)
	}
	if a.Version != RTBBenchmarkVersion || a.FeatureSchema != RTBFeatureSchema || a.DatasetVersion != simulator.ContextDatasetVersion || a.SourceSHA256 == "" || a.ScenarioSHA256 != source.ScenarioSHA256 {
		t.Fatal("missing RTB provenance")
	}
	if a.Fit != b.Fit || !reflect.DeepEqual(a.Holdouts[0], b.Holdouts[1]) || !reflect.DeepEqual(a.Holdouts[1], b.Holdouts[0]) || a.Aggregate != b.Aggregate {
		t.Fatal("changing seed order changed fitted models or evaluation")
	}
	c, err := BenchmarkRTB(source, simulator.Fixed, []uint64{45, 46})
	if err != nil {
		t.Fatal(err)
	}
	if a.Fit != c.Fit || reflect.DeepEqual(a.Holdouts, c.Holdouts) {
		t.Fatal("independent holdouts contaminated fitting or identical outputs")
	}
	if a.Aggregate.HoldoutCount != 2 {
		t.Fatal("wrong holdout count")
	}
	for _, h := range a.Holdouts {
		cfg := source.Config
		cfg.Seed = h.Seed
		ds, err := simulator.BuildDataset(cfg, simulator.Fixed)
		if err != nil {
			t.Fatal(err)
		}
		if h.SourceSHA256 != ds.SourceSHA256 || h.ScenarioSHA256 != ds.ScenarioSHA256 || !reflect.DeepEqual(h.Splits, ds.Splits) {
			t.Fatal("holdout lineage mismatch")
		}
		obs, clicks := 0, 0
		for _, s := range h.Splits {
			obs += s.Impressions
			clicks += s.Clicks
		}
		for i, item := range []RTBMetricComparison{h.CTR, h.CVR, h.JointConversion} {
			n := obs
			if i == 1 {
				n = clicks
			}
			if item.Raw.N != n || item.Calibrated.N != n || item.Constant.N != n || item.Constant.AUC != 0.5 || math.IsNaN(item.Calibrated.LogLoss) {
				t.Fatal("incorrect observed metric denominator", i, n)
			}
			if i < 2 && math.Abs(item.Raw.AUC-item.Calibrated.AUC) > 1e-10 {
				t.Fatal("positive slope changed ranking")
			}
		}
	}
	ds, err := simulator.BuildDatasetFromReport(source, simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fit.CTR.CalibrationN != ds.Splits[1].Impressions || a.Fit.CVR.CalibrationN != ds.Splits[1].Clicks || a.Fit.CTR.TrainN != ds.Splits[0].Impressions || a.Fit.CVR.TrainN != ds.Splits[0].Clicks {
		t.Fatal("fitting used wrong partition")
	}
	raw, err := RunRTB(source, simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fit.CTR.Model != raw.CTR.Model || a.Fit.CVR.Model != raw.CVR.Model {
		t.Fatal("benchmark differs from existing LR training")
	}
}

func TestRTBBenchmarkFitIsolation(t *testing.T) {
	ds, err := simulator.BuildDatasetFromReport(rtbFixture(t), simulator.Fixed)
	if err != nil {
		t.Fatal(err)
	}
	a, err := fitRTBModels(ds.Rows)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ds.Rows {
		row := &ds.Rows[i]
		if row.Split == "test" {
			row.Context = nil // even malformed test rows must not enter fitting
		}
	}
	b, err := fitRTBModels(ds.Rows)
	if err != nil || a != b {
		t.Fatal("source test rows affected fitting", err)
	}
	for i := range ds.Rows {
		row := &ds.Rows[i]
		if row.Split == "validation" && row.ConversionGivenClick != nil {
			v := !*row.ConversionGivenClick
			row.ConversionGivenClick = &v
			row.ConversionGivenImpression = &v
		}
	}
	c, err := fitRTBModels(ds.Rows)
	if err != nil {
		t.Fatal(err)
	}
	if a.CTR.Model != c.CTR.Model || a.CVR.Model != c.CVR.Model || a.CTR.Calibration != c.CTR.Calibration || a.CVR.Calibration == c.CVR.Calibration {
		t.Fatal("validation leaked into LR or failed to drive calibration")
	}
}

func TestRTBBenchmarkRejectsInvalidInputs(t *testing.T) {
	source := rtbFixture(t)
	for _, seeds := range [][]uint64{nil, {43}, {43, 43}, {source.Config.Seed, 43}, {1, 2, 3, 4, 5, 6, 7, 8, 9}} {
		if r, err := BenchmarkRTB(source, simulator.Fixed, seeds); err == nil || !reflect.DeepEqual(r, RTBBenchmarkReport{}) {
			t.Fatal("invalid seeds accepted", seeds)
		}
	}
	if r, err := BenchmarkRTB(source, "unknown", []uint64{43, 44}); err == nil || !reflect.DeepEqual(r, RTBBenchmarkReport{}) {
		t.Fatal("invalid strategy accepted")
	}
	bad := source
	bad.ScenarioSHA256 = "tampered"
	if r, err := BenchmarkRTB(bad, simulator.Fixed, []uint64{43, 44}); err == nil || !reflect.DeepEqual(r, RTBBenchmarkReport{}) {
		t.Fatal("tampered source accepted")
	}
	cfg := source.Config
	cfg.BudgetNano = 0
	bad, err := simulator.Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := BenchmarkRTB(bad, simulator.Fixed, []uint64{43, 44}); err == nil || !reflect.DeepEqual(r, RTBBenchmarkReport{}) {
		t.Fatal("empty labels accepted")
	}
}
