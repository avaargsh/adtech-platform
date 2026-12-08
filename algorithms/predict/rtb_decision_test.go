package predict

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
	"github.com/avaargsh/adtech-platform/internal/auction"
)

func decisionConfig() simulator.Config {
	cfg := simulator.DefaultConfig()
	cfg.ScenarioVersion = simulator.ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000
	return cfg
}

func TestRTBCalibratedArtifactContract(t *testing.T) {
	cfg := decisionConfig()
	a, err := FitRTBCalibratedArtifact(cfg, 101)
	if err != nil {
		t.Fatal(err)
	}
	if a.Training.Rows != 6000 || a.Calibration.Rows != 10000 ||
		a.Training.CTRN != 6000 || a.Calibration.CTRN != 10000 || a.ModelSHA256 == a.CalibrationSHA256 {
		t.Fatal("incorrect model provenance")
	}
	raw, err := EncodeRTBCalibratedArtifact(a)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeRTBCalibratedArtifact(raw)
	if err != nil || a != b {
		t.Fatal("artifact round trip", err)
	}
	if _, err := DecodeCalibratedArtifact(raw); err == nil {
		t.Fatal("RTB artifact accepted as ad-context artifact")
	}
	f := simulator.PrebidFeatures{Context: simulator.ObservableContext{Device: "mobile", Placement: "native"}, FloorMicroCPM: 300000}
	s, err := a.Score(f)
	if err != nil || !s.Calibrated || s.CalibratedJoint != s.CalibratedCTR*s.CalibratedCVR || s.CalibratedJoint <= 0 || s.CalibratedJoint >= 1 {
		t.Fatalf("invalid calibrated score %+v: %v", s, err)
	}
	for _, f := range []simulator.PrebidFeatures{
		{Context: simulator.ObservableContext{Device: "mobile", Placement: "feed"}},
		{Context: simulator.ObservableContext{Device: "unknown", Placement: "native"}},
		{Context: f.Context, FloorMicroCPM: -1},
		{Context: f.Context, FloorMicroCPM: auction.Price(simulator.MaxConversionValueNano + 1)},
	} {
		if got, err := a.Score(f); err == nil || got != (CalibratedScores{}) {
			t.Fatal("invalid context accepted", f)
		}
	}
	for _, mutate := range []func(*RTBCalibratedArtifact){
		func(v *RTBCalibratedArtifact) { v.FeatureSchema = FeatureSchema },
		func(v *RTBCalibratedArtifact) { v.CTR.Weights[0]++ },
		func(v *RTBCalibratedArtifact) { v.Calibration.Seed++ },
		func(v *RTBCalibratedArtifact) { v.CTRCalibration.Intercept++ },
		func(v *RTBCalibratedArtifact) { v.Calibration.Seed = v.Training.Seed },
	} {
		v := a
		mutate(&v)
		invalid, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeRTBCalibratedArtifact(invalid); err == nil {
			t.Fatal("inconsistent artifact accepted")
		}
	}
	for _, raw := range [][]byte{
		bytes.Replace(raw, []byte(`"version":`), []byte(`"unknown":1,"version":`), 1),
		append(append([]byte{}, raw...), []byte("{}")...),
	} {
		if _, err := DecodeRTBCalibratedArtifact(raw); err == nil {
			t.Fatal("noncanonical artifact accepted")
		}
	}
}

func TestRTBCalibrationChangesOnlyCalibrationIdentity(t *testing.T) {
	cfg := decisionConfig()
	a, err := FitRTBCalibratedArtifact(cfg, 101)
	if err != nil {
		t.Fatal(err)
	}
	b, err := FitRTBCalibratedArtifact(cfg, 102)
	if err != nil {
		t.Fatal(err)
	}
	if a.Training != b.Training || a.CTR != b.CTR || a.CVR != b.CVR || a.ModelSHA256 != b.ModelSHA256 ||
		a.CalibrationSHA256 == b.CalibrationSHA256 || a.Calibration.SHA256 == b.Calibration.SHA256 {
		t.Fatal("validation seed affected model or failed to change calibration provenance")
	}
}

func TestRTBDecisionExperimentIndependentHoldouts(t *testing.T) {
	cfg := decisionConfig()
	a, err := RunRTBDecisionExperiment(cfg, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBDecisionExperiment(cfg, 101, 303)
	if err != nil {
		t.Fatal(err)
	}
	if a.Artifact != b.Artifact || a.Holdout.SHA256 == b.Holdout.SHA256 ||
		!reflect.DeepEqual(a.Market.Base.Market, b.Market.Base.Market) ||
		!reflect.DeepEqual(a.Market.Validation, b.Market.Validation) {
		t.Fatal("evaluation changed frozen artifact, market or validation policy")
	}
	again, err := RunRTBDecisionExperiment(cfg, 101, 202)
	if err != nil || !reflect.DeepEqual(a, again) {
		t.Fatal("experiment is not deterministic", err)
	}
	for _, r := range []RTBDecisionExperiment{a, b} {
		e := r.Market.Evaluation
		if r.Version != RTBDecisionExperimentVersion || e.Strategy != simulator.ScoredMarketSurplusPaced ||
			e.Summary.SpendNano+e.Summary.RemainingNano != cfg.BudgetNano ||
			e.Summary.RemainingNano < 0 || e.QuarterSpendNano > cfg.BudgetNano/4 ||
			e.WinMetrics.N == 0 || e.WinMetrics.Wins != e.Summary.Wins || r.Market.GroupSurplusEvaluation == nil ||
			r.Market.SpendComparisonToGroupSurplus == nil {
			t.Fatalf("invalid synthetic replay: %+v", e)
		}
		for _, task := range []struct {
			metrics RTBResponseEvaluation
			n       int
		}{
			{r.CTR, r.Holdout.CTRN}, {r.CVR, r.Holdout.CVRN}, {r.Joint, r.Holdout.CTRN},
		} {
			if task.metrics.Raw.N != task.n || task.metrics.Calibrated.N != task.n {
				t.Fatal("incorrect response metric denominator")
			}
		}
		for _, c := range []simulator.SpendComparison{r.Market.SpendComparisonToMarket, r.Market.SpendComparisonToPaced, *r.Market.SpendComparisonToGroupSurplus} {
			if c.Comparable != (c.ConversionDelta != nil) {
				t.Fatal("conversion delta escaped matched-spend gate")
			}
		}
	}
}

func TestRTBDecisionRejectsInvalidInputs(t *testing.T) {
	cfg := decisionConfig()
	for _, seeds := range [][2]uint64{{42, 202}, {101, 42}, {101, 101}} {
		if got, err := RunRTBDecisionExperiment(cfg, seeds[0], seeds[1]); err == nil || !reflect.DeepEqual(got, RTBDecisionExperiment{}) {
			t.Fatal("overlapping seeds accepted")
		}
	}
	cfg.ScenarioVersion = simulator.Version
	if _, err := FitRTBCalibratedArtifact(cfg, 101); err == nil {
		t.Fatal("wrong scenario version accepted")
	}
	cfg = decisionConfig()
	cfg.Requests = 5
	if _, err := FitRTBCalibratedArtifact(cfg, 101); err == nil {
		t.Fatal("insufficient label classes accepted")
	}
}
