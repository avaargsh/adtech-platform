package predict

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestRTBGatedDecisionFrozenSelection(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	a, err := RunRTBGatedDecisionExperiment(cfg, 101, []uint64{701, 702}, 801)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBGatedDecisionExperiment(cfg, 101, []uint64{701, 702}, 802)
	if err != nil {
		t.Fatal(err)
	}
	if a.Version != RTBGatedDecisionVersion || a.Artifact != b.Artifact || !reflect.DeepEqual(a.Gate, b.Gate) || a.Response.GateScenario.Seed == b.Response.GateScenario.Seed || a.Gate.ModelSHA256 != a.Artifact.ModelSHA256 || a.Gate.CalibrationSHA256 != a.Artifact.CalibrationSHA256 {
		t.Fatal("evaluation influenced gate or artifact")
	}
	for _, r := range []RTBGatedDecisionExperiment{a, b} {
		e := r.Market.Evaluation
		if e.Summary.SpendNano+e.Summary.RemainingNano != cfg.BudgetNano || e.Summary.RemainingNano < 0 || e.QuarterSpendNano > cfg.BudgetNano/4 || e.WinMetrics.N == 0 {
			t.Fatal("budget or auction invariant failed")
		}
		if r.Gate.Selected == CalibrationIdentity && !reflect.DeepEqual(r.Response.Identity, r.Response.Selected) {
			t.Fatal("identity fallback changed response metrics")
		}
	}
	score, err := a.Gate.scorer(a.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	f := simulator.PrebidFeatures{Context: simulator.ObservableContext{Placement: "native", Device: "mobile"}, FloorMicroCPM: 300000}
	ctr, cvr, err := score(f)
	if err != nil {
		t.Fatal(err)
	}
	x, err := rtbFeatures(simulator.DatasetRow{Context: &f.Context, FloorMicroCPM: f.FloorMicroCPM})
	if err != nil {
		t.Fatal(err)
	}
	fit := artifactRTBFit(a.Artifact)
	if ctr != int64(math.Floor(gateProbability(a.Gate.Selected, fit.CTR, a.Gate.IsotonicCTR, x)*10000)) || cvr != int64(math.Floor(gateProbability(a.Gate.Selected, fit.CVR, a.Gate.IsotonicCVR, x)*10000)) {
		t.Fatal("auction scorer did not use selected method")
	}
	tampered := a.Gate
	tampered.ModelSHA256 = "bad"
	if _, err := tampered.scorer(a.Artifact); err == nil {
		t.Fatal("unbound gate accepted")
	}
	tampered = a.Gate
	tampered.SHA256 = "bad"
	if _, err := tampered.scorer(a.Artifact); err == nil {
		t.Fatal("tampered gate accepted")
	}
	tampered = a.Gate
	tampered.Selected = CalibrationIdentity
	if a.Gate.Selected == CalibrationIdentity {
		tampered.Selected = CalibrationPlatt
	}
	tampered.SHA256, err = tampered.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tampered.scorer(a.Artifact); err == nil {
		t.Fatal("inconsistent selection accepted after digest recomputation")
	}
}

func TestRTBGatedDecisionRejectsOverlappingSeeds(t *testing.T) {
	cfg := decisionConfig()
	for _, c := range []struct {
		cal  uint64
		sel  []uint64
		eval uint64
	}{
		{42, []uint64{701, 702}, 801}, {101, []uint64{42, 702}, 801}, {101, []uint64{101, 702}, 801}, {101, []uint64{701, 701}, 801}, {101, []uint64{701, 702}, 702}, {101, []uint64{701}, 801}, {101, []uint64{701, 702}, 101},
	} {
		if got, err := RunRTBGatedDecisionExperiment(cfg, c.cal, c.sel, c.eval); err == nil || !reflect.DeepEqual(got, RTBGatedDecisionExperiment{}) {
			t.Fatal("invalid seed accepted", c)
		}
	}
}
