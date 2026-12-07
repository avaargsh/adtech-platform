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
