package predict

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestFrozenBudgetReplay(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	b, err := FitFrozenRTBBundle(cfg, 101, []uint64{701, 702})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeFrozenRTBBundle(b)
	if err != nil {
		t.Fatal(err)
	}
	a, err := RunFrozenRTBBudgetReplay(cfg, raw, 703, 801, false)
	if err != nil {
		t.Fatal(err)
	}
	z, err := RunFrozenRTBBudgetReplay(cfg, raw, 703, 802, false)
	if err != nil {
		t.Fatal(err)
	}
	x, y := a.Decision, z.Decision
	if a.Version != FrozenBudgetReplayVersion || !a.NonBillable ||
		a.ModelSHA256 != b.Artifact.ModelSHA256 || a.CalibrationSHA256 != b.Artifact.CalibrationSHA256 ||
		a.GateSHA256 != b.Gate.SHA256 || a.Method != b.Gate.Selected || a.Config != cfg ||
		x.Validation.Seed != 703 || x.Evaluation.Seed != 801 || y.Evaluation.Seed != 802 ||
		x.MarketSHA256 != y.MarketSHA256 || x.SelectedCostWeightBPS != y.SelectedCostWeightBPS ||
		!reflect.DeepEqual(x.ValidationCandidates, y.ValidationCandidates) ||
		!reflect.DeepEqual(x.SelectedValidation, y.SelectedValidation) ||
		x.Feedback == nil || y.Feedback == nil || x.Stability == nil || y.Stability == nil ||
		x.Dual == nil || y.Dual == nil || x.Stress != nil ||
		x.Feedback.SelectedGain != y.Feedback.SelectedGain ||
		x.Stability.SelectedConfig != y.Stability.SelectedConfig || x.Dual.SelectedConfig != y.Dual.SelectedConfig ||
		!reflect.DeepEqual(x.Feedback.ValidationCandidates, y.Feedback.ValidationCandidates) ||
		!reflect.DeepEqual(x.Stability.ValidationCandidates, y.Stability.ValidationCandidates) ||
		!reflect.DeepEqual(x.Dual.ValidationCandidates, y.Dual.ValidationCandidates) ||
		x.Evaluation.ScenarioSHA256 == y.Evaluation.ScenarioSHA256 {
		t.Fatal("invalid provenance or holdout influenced policy")
	}
	for _, d := range []simulator.BudgetWeightedExperiment{x, y} {
		for _, e := range []simulator.BudgetFeedbackResult{d.Feedback.Evaluation, d.Stability.Evaluation, d.Dual.Evaluation} {
			if e.Result.Summary.SpendNano+e.Result.Summary.RemainingNano != cfg.BudgetNano ||
				e.Result.Summary.RemainingNano < 0 || e.Result.QuarterSpendNano > cfg.BudgetNano/4 ||
				len(e.Trace) == 0 {
				t.Fatal("invalid budget")
			}
			var previous int64
			for _, p := range e.Trace {
				if p.SpentNano < previous || p.SpentNano > p.TargetNano {
					t.Fatal("invalid settled prefix")
				}
				previous = p.SpentNano
			}
			if previous != e.Result.Summary.SpendNano {
				t.Fatal("terminal trace mismatch")
			}
		}
	}
	again, err := RunFrozenRTBBudgetReplay(cfg, raw, 703, 801, false)
	if err != nil {
		t.Fatal(err)
	}
	first, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(again)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("noncanonical replay", err)
	}
	for _, seeds := range [][2]uint64{{42, 801}, {101, 801}, {701, 801}, {703, 702}, {703, 703}} {
		if _, err := RunFrozenRTBBudgetReplay(cfg, raw, seeds[0], seeds[1], false); err == nil {
			t.Fatal("overlapping seeds accepted")
		}
	}
	for _, edit := range []func(*simulator.Config){
		func(c *simulator.Config) { c.Seed++ },
		func(c *simulator.Config) { c.Requests++ },
		func(c *simulator.Config) { c.BudgetNano = 0 },
	} {
		bad := cfg
		edit(&bad)
		if _, err := RunFrozenRTBBudgetReplay(bad, raw, 703, 801, false); err == nil {
			t.Fatal("incompatible config accepted")
		}
	}
	legacy, err := EncodeRTBCalibratedArtifact(b.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunFrozenRTBBudgetReplay(cfg, legacy, 703, 801, false); err == nil {
		t.Fatal("legacy artifact accepted")
	}
}
