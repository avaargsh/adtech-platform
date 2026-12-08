package predict

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/simulator"
)

func TestRTBBudgetIndependentHoldoutIsolation(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	a, err := RunRTBBudgetExperiment(cfg, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBBudgetExperiment(cfg, 101, 303)
	if err != nil {
		t.Fatal(err)
	}
	x, y := a.Decision, b.Decision
	if a.Artifact != b.Artifact || x.MarketSHA256 != y.MarketSHA256 ||
		!reflect.DeepEqual(x.Market, y.Market) ||
		!reflect.DeepEqual(x.ValidationCandidates, y.ValidationCandidates) ||
		x.SelectedCostWeightBPS != y.SelectedCostWeightBPS ||
		!reflect.DeepEqual(x.SelectedValidation, y.SelectedValidation) || x.Evaluation.ScenarioSHA256 == y.Evaluation.ScenarioSHA256 {
		t.Fatal("evaluation seed affected frozen policy")
	}
	for _, r := range []RTBBudgetExperiment{a, b} {
		d := r.Decision
		if r.Version != RTBBudgetExperimentVersion || d.Version != simulator.BudgetWeightedExperimentVersion || len(d.ValidationCandidates) != 12 || len(d.Market) != 24 {
			t.Fatal("invalid report")
		}
		for _, candidate := range d.ValidationCandidates {
			if candidate.Summary.SpendNano > cfg.BudgetNano || candidate.Summary.SpendNano+candidate.Summary.RemainingNano != cfg.BudgetNano || candidate.Summary.Conversions > d.SelectedValidation.Summary.Conversions {
				t.Fatal("invalid validation selection or budget")
			}
		}
		for _, e := range []simulator.SurplusPolicyResult{d.SelectedValidation, d.SelectedEvaluation} {
			if e.Strategy != simulator.BudgetWeightedPaced || e.Summary.SpendNano+e.Summary.RemainingNano != cfg.BudgetNano || e.Summary.RemainingNano < 0 || e.QuarterSpendNano > cfg.BudgetNano/4 || e.WinMetrics.Wins != e.Summary.Wins {
				t.Fatal("invalid replay or pacing")
			}
		}
		for _, c := range []simulator.SpendComparison{d.SpendComparisonToScoredSurplus, d.SpendComparisonToMarket} {
			if c.Comparable != (c.ConversionDelta != nil) {
				t.Fatal("matched-spend gate bypassed")
			}
		}
	}
	again, err := RunRTBBudgetExperiment(cfg, 101, 202)
	if err != nil || !reflect.DeepEqual(a, again) {
		t.Fatal("nonreproducible budget experiment", err)
	}
}

func TestRTBBudgetRejectsInvalidSeeds(t *testing.T) {
	cfg := decisionConfig()
	for _, s := range [][2]uint64{{42, 202}, {101, 42}, {101, 101}} {
		if r, err := RunRTBBudgetExperiment(cfg, s[0], s[1]); err == nil || !reflect.DeepEqual(r, RTBBudgetExperiment{}) {
			t.Fatal("overlapping seeds accepted")
		}
	}
}

func TestGatedBudgetFeedbackIsolation(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	a, err := RunRTBGatedBudgetExperiment(cfg, 101, []uint64{701, 702}, 703, 801)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBGatedBudgetExperiment(cfg, 101, []uint64{701, 702}, 703, 802)
	if err != nil {
		t.Fatal(err)
	}
	x, y := a.Decision, b.Decision
	if a.Version != RTBGatedBudgetVersion || a.Artifact != b.Artifact || !reflect.DeepEqual(a.Gate, b.Gate) || x.MarketSHA256 != y.MarketSHA256 || !reflect.DeepEqual(x.ValidationCandidates, y.ValidationCandidates) || x.SelectedCostWeightBPS != y.SelectedCostWeightBPS || x.Feedback == nil || y.Feedback == nil ||
		!reflect.DeepEqual(x.Feedback.ValidationCandidates, y.Feedback.ValidationCandidates) || x.Feedback.SelectedGain != y.Feedback.SelectedGain || !reflect.DeepEqual(x.Feedback.SelectedValidation, y.Feedback.SelectedValidation) || x.Evaluation.ScenarioSHA256 == y.Evaluation.ScenarioSHA256 {
		t.Fatal("holdout affected frozen gate, policy or controller")
	}
	for _, r := range []RTBGatedBudgetExperiment{a, b} {
		d := r.Decision
		f := d.Feedback
		if f.ValidationCandidates[0].Gain != 0 || f.ValidationCandidates[0].Summary != d.SelectedValidation.Summary {
			t.Fatal("zero gain differs from static policy")
		}
		if d.Validation.Seed != 703 || r.Artifact.Calibration.Seed != 101 || len(f.ValidationCandidates) != 6 || f.Evaluation.Result.Strategy != simulator.BudgetFeedbackPaced {
			t.Fatal("invalid provenance")
		}
		for _, e := range []simulator.BudgetFeedbackResult{f.SelectedValidation, f.Evaluation} {
			if e.Result.Summary.RemainingNano < 0 || e.Result.Summary.SpendNano+e.Result.Summary.RemainingNano != cfg.BudgetNano || e.Result.QuarterSpendNano > cfg.BudgetNano/4 || e.MinWeightBPS < 10000 || e.MaxWeightBPS > d.SelectedCostWeightBPS || e.MaxPrefixDeficitNano < e.Result.Summary.RemainingNano {
				t.Fatal("invalid feedback budget result")
			}
		}
		for _, c := range []simulator.SpendComparison{f.SpendComparisonToFixed, f.SpendComparisonToMarket, f.SpendComparisonToScoredSurplus} {
			if c.Comparable != (c.ConversionDelta != nil) {
				t.Fatal("matched spend gate bypass")
			}
		}
	}
}
func TestGatedBudgetRejectsPolicySeedOverlap(t *testing.T) {
	cfg := decisionConfig()
	for _, policy := range []uint64{42, 101, 701, 702, 801} {
		if r, err := RunRTBGatedBudgetExperiment(cfg, 101, []uint64{701, 702}, policy, 801); err == nil || !reflect.DeepEqual(r, RTBGatedBudgetExperiment{}) {
			t.Fatal("accepted overlapping policy seed", policy)
		}
	}
}
