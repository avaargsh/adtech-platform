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
		if r.Version != RTBBudgetExperimentVersion || d.Version != simulator.BudgetWeightedExperimentVersion || d.Ablation != nil || d.Stability != nil || d.Dual != nil || len(d.ValidationCandidates) != 12 || len(d.Market) != 24 {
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

func TestGatedBudgetAblationFrozenRoles(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	a, err := RunRTBGatedBudgetExperiment(cfg, 101, []uint64{701, 702}, 703, 811)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBGatedBudgetExperiment(cfg, 101, []uint64{701, 702}, 703, 812)
	if err != nil {
		t.Fatal(err)
	}
	u, v := a.Decision.Stability, b.Decision.Stability
	if u == nil || v == nil || u.SelectedConfig != v.SelectedConfig || u.ValidationAssessment != v.ValidationAssessment || !reflect.DeepEqual(u.ValidationCandidates, v.ValidationCandidates) || !reflect.DeepEqual(u.SelectedValidation, v.SelectedValidation) {
		t.Fatal("holdout influenced stable policy")
	}
	for _, r := range []*simulator.BudgetStabilityReport{u, v} {
		c := r.SelectedConfig
		e := r.Evaluation
		found := false
		for _, candidate := range r.ValidationCandidates {
			if candidate.Config == c {
				found = candidate.Assessment == r.ValidationAssessment
			}
		}
		if !found || r.EvaluationAssessment.ComparableSpend != r.SpendComparisonToFeedback.Comparable ||
			r.EvaluationAssessment.CandidateAttained99Percent != e.Attained99Percent {
			t.Fatal("assessment provenance mismatch")
		}
		if e.WeightChanges > (cfg.Requests-1)/c.IntervalRequests || e.MaxWeightStepBPS > c.MaxStepBPS || e.Result.Summary.SpendNano+e.Result.Summary.RemainingNano != cfg.BudgetNano || e.Result.Summary.RemainingNano < 0 {
			t.Fatal("stability or budget invariant")
		}
		for _, comparison := range []simulator.SpendComparison{r.SpendComparisonToFeedback, r.SpendComparisonToFixed, r.SpendComparisonToMarket} {
			if comparison.Comparable != (comparison.ConversionDelta != nil) {
				t.Fatal("comparability gate bypassed")
			}
		}
	}
	du, dv := a.Decision.Dual, b.Decision.Dual
	if du == nil || dv == nil || du.Version != simulator.BudgetDualVersion || len(du.ValidationCandidates) != 10 ||
		du.SelectedConfig != dv.SelectedConfig || !reflect.DeepEqual(du.ValidationCandidates, dv.ValidationCandidates) ||
		!reflect.DeepEqual(du.SelectedValidation, dv.SelectedValidation) {
		t.Fatal("holdout influenced dual policy")
	}
	for _, d := range []simulator.BudgetWeightedExperiment{a.Decision, b.Decision} {
		r := d.Dual
		e, c := r.Evaluation, r.SelectedConfig
		if e.Result.Strategy != simulator.BudgetDualPaced || e.WeightChanges > (cfg.Requests-1)/c.IntervalRequests ||
			e.MaxWeightStepBPS > c.MaxStepBPS || e.Result.Summary.SpendNano+e.Result.Summary.RemainingNano != cfg.BudgetNano || e.Result.Summary.RemainingNano < 0 {
			t.Fatal("dual budget or rate constraint")
		}
		found := false
		for _, candidate := range r.ValidationCandidates {
			if candidate.Config == c {
				found = candidate.Summary == r.SelectedValidation.Result.Summary && candidate.WeightChanges == r.SelectedValidation.WeightChanges && candidate.MaxWeightStepBPS == r.SelectedValidation.MaxWeightStepBPS
			}
		}
		if !found || r.ValidationCandidates[0].Config.StepBPS != 0 || r.ValidationCandidates[0].Summary != d.SelectedValidation.Summary {
			t.Fatal("dual selection or static baseline provenance mismatch")
		}
		for _, comparison := range []simulator.SpendComparison{r.SpendComparisonToStability, r.SpendComparisonToFeedback, r.SpendComparisonToFixed, r.SpendComparisonToMarket, r.SpendComparisonToScoredSurplus} {
			if comparison.Comparable != (comparison.ConversionDelta != nil) {
				t.Fatal("dual comparability gate bypassed")
			}
		}
	}
	x, y := a.Decision.Ablation, b.Decision.Ablation
	if x == nil || y == nil || len(x.Stages) != 5 || len(y.Stages) != 5 || len(x.AdjacentComparisons) != 4 || len(y.AdjacentComparisons) != 4 {
		t.Fatal("incomplete ablation")
	}
	for i, s := range x.Stages {
		z := y.Stages[i]
		if s.Config != z.Config {
			t.Fatal("holdout influenced ablation fit", i)
		}
		for _, stage := range []simulator.BudgetAblationStage{s, z} {
			if stage.Result.Summary.SpendNano+stage.Result.Summary.RemainingNano != cfg.BudgetNano || stage.Result.Summary.RemainingNano < 0 || stage.Result.QuarterSpendNano > cfg.BudgetNano/4 {
				t.Fatal("ablation escaped budget cap", i)
			}
			if stage.Metrics.CPANano == nil && stage.Result.Summary.Conversions > 0 || stage.Metrics.ROAS == nil && stage.Result.Summary.SpendNano > 0 {
				t.Fatal("missing efficiency metric", i)
			}
		}
	}
	for _, d := range []simulator.BudgetWeightedExperiment{a.Decision, b.Decision} {
		x := d.Ablation
		if !reflect.DeepEqual(x.Stages[0].Result, d.Baselines.Evaluation) || !reflect.DeepEqual(x.Stages[3].Result, d.SelectedEvaluation) || !reflect.DeepEqual(x.Stages[4].Result, d.Feedback.Evaluation.Result) {
			t.Fatal("ablation diverges from canonical existing results")
		}
		if x.Stages[0].Config.Groups != 6 || x.Stages[1].Config.Groups != 6 || x.Stages[2].Config.Groups != 24 || x.Stages[0].Config.Quantiles != 6 || x.Stages[1].Config.Quantiles != 20 || x.Stages[2].Config.Quantiles != 20 {
			t.Fatal("wrong ablation shape")
		}
		for i, c := range x.AdjacentComparisons {
			if c.Reference != x.Stages[i].Result.Strategy || c.Comparable != (c.ConversionDelta != nil) {
				t.Fatal("adjacent comparison contract")
			}
		}
	}
}

func TestGatedBudgetStressOnlyTouchesHoldout(t *testing.T) {
	cfg := decisionConfig()
	cfg.Requests = 5000
	a, err := RunRTBGatedBudgetStressExperiment(cfg, 101, []uint64{701, 702}, 721, 841)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunRTBGatedBudgetStressExperiment(cfg, 101, []uint64{701, 702}, 721, 842)
	if err != nil {
		t.Fatal(err)
	}
	x, y := a.Decision.Stress, b.Decision.Stress
	if x == nil || y == nil || x.Version != simulator.BudgetStressVersion || len(x.Cases) != 5 || len(y.Cases) != 5 ||
		x.FrozenAnchorBPS != y.FrozenAnchorBPS || x.FrozenBoundedConfig != y.FrozenBoundedConfig ||
		x.FrozenProportionalGain != y.FrozenProportionalGain || x.BaselineScenarioSHA256 == y.BaselineScenarioSHA256 ||
		a.Artifact != b.Artifact || !reflect.DeepEqual(a.Gate, b.Gate) || a.Decision.MarketSHA256 != b.Decision.MarketSHA256 ||
		!reflect.DeepEqual(a.Decision.Stability.ValidationCandidates, b.Decision.Stability.ValidationCandidates) {
		t.Fatal("stress outcomes changed frozen policy")
	}
	for _, d := range []simulator.BudgetWeightedExperiment{a.Decision, b.Decision} {
		s := d.Stress
		if s.FrozenAnchorBPS != d.SelectedCostWeightBPS || s.FrozenBoundedConfig != d.Stability.SelectedConfig ||
			s.FrozenProportionalGain != d.Feedback.SelectedGain || s.BaselineScenarioSHA256 != d.Evaluation.ScenarioSHA256 {
			t.Fatal("incorrect frozen stress provenance")
		}
		for _, c := range s.Cases {
			for _, r := range []simulator.SurplusPolicyResult{c.Fixed, c.Proportional.Feedback.Result, c.Bounded.Feedback.Result} {
				if r.Summary.SpendNano+r.Summary.RemainingNano != cfg.BudgetNano || r.Summary.RemainingNano < 0 || r.QuarterSpendNano > cfg.BudgetNano/4 {
					t.Fatal("stress bypassed hard budget", c.Spec.Name)
				}
			}
			for _, r := range []simulator.StressFeedbackResult{c.Proportional, c.Bounded} {
				if r.MaxUnobservedSpendNano < r.TerminalUnobservedSpendNano || r.MaxUnobservedSpendNano > r.Feedback.Result.Summary.SpendNano ||
					(c.Spec.FeedbackDelayRequests == 0 && r.MaxUnobservedSpendNano != 0) {
					t.Fatal("invalid observation gap", c.Spec.Name)
				}
			}
			if c.Bounded.Feedback.MaxWeightStepBPS > s.FrozenBoundedConfig.MaxStepBPS ||
				c.Bounded.Feedback.WeightChanges > (cfg.Requests-1)/s.FrozenBoundedConfig.IntervalRequests ||
				c.Assessment.ComparableSpend != c.BoundedVsProportional.Comparable ||
				c.BoundedVsProportional.Comparable != (c.BoundedVsProportional.ConversionDelta != nil) {
				t.Fatal("invalid control/evidence", c.Spec.Name)
			}
			if (c.Spec.Name == "feedback-delay-100") != (c.ScenarioSHA256 == s.BaselineScenarioSHA256) {
				t.Fatal("unexpected stress scenario identity", c.Spec.Name)
			}
			if c.Spec.Name == "feedback-delay-100" && !reflect.DeepEqual(c.Fixed, d.SelectedEvaluation) {
				t.Fatal("observation delay affected fixed policy")
			}
			if c.CensoredMarket == nil || c.MarketDrift == nil {
				t.Fatal("missing paired market diagnostics", c.Spec.Name)
			}
			cm := c.CensoredMarket
			cmResult := cm.Adaptive
			if cm.Version != simulator.BudgetCensoredMarketVersion ||
				cm.Config.ObservationDelay != c.Spec.FeedbackDelayRequests ||
				cmResult.Result.Summary.SpendNano+cmResult.Result.Summary.RemainingNano != cfg.BudgetNano ||
				cmResult.Result.Summary.RemainingNano < 0 || cmResult.Result.QuarterSpendNano > cfg.BudgetNano/4 ||
				cmResult.MaxWeightStepBPS > s.FrozenBoundedConfig.MaxStepBPS ||
				cmResult.WeightChanges > (cfg.Requests-1)/s.FrozenBoundedConfig.IntervalRequests ||
				cm.VsFrozen.Comparable != (cm.VsFrozen.ConversionDelta != nil) ||
				cm.VsFullInformation.Comparable != (cm.VsFullInformation.ConversionDelta != nil) ||
				cm.VsFullInformation.Reference != c.MarketDrift.Adaptive.Result.Strategy {
				t.Fatal("censored market escaped bound or comparison gate", c.Spec.Name)
			}
			if (c.DelayCompensation != nil) != (c.Spec.FeedbackDelayRequests > 0) {
				t.Fatal("compensation presence differs from delay", c.Spec.Name)
			}
			if comp := c.DelayCompensation; comp != nil {
				aligned := comp.Aligned.Feedback
				if comp.Version != simulator.BudgetDelayCompensationVersion ||
					aligned.Result.Summary.SpendNano+aligned.Result.Summary.RemainingNano != cfg.BudgetNano ||
					aligned.Result.Summary.RemainingNano < 0 || aligned.Result.QuarterSpendNano > cfg.BudgetNano/4 ||
					aligned.MaxWeightStepBPS > s.FrozenBoundedConfig.MaxStepBPS ||
					aligned.WeightChanges > (cfg.Requests-1)/s.FrozenBoundedConfig.IntervalRequests ||
					comp.AlignedVsDelayed.Comparable != (comp.AlignedVsDelayed.ConversionDelta != nil) ||
					comp.AlignedVsZeroLag.Comparable != (comp.AlignedVsZeroLag.ConversionDelta != nil) {
					t.Fatal("aligned policy escaped bound or comparison gate", c.Spec.Name)
				}
				if c.Spec.Name == "feedback-delay-100" && comp.ZeroLagSummary != d.Stability.Evaluation.Result.Summary {
					t.Fatal("zero-lag reference differs from ordinary bounded")
				}
				if c.Spec.Name == "combined-late-price-and-delay" {
					if comp.ZeroLagSummary != s.Cases[0].Bounded.Feedback.Result.Summary || c.ScenarioSHA256 != s.Cases[0].ScenarioSHA256 {
						t.Fatal("combined delay used wrong zero-lag traffic")
					}
				}
			}
		}
	}
	ordinary, err := RunRTBGatedBudgetExperiment(cfg, 101, []uint64{701, 702}, 721, 841)
	if err != nil || ordinary.Decision.Stress != nil {
		t.Fatal("ordinary mode changed", err)
	}
	a.Decision.Stress = nil
	if !reflect.DeepEqual(a, ordinary) {
		t.Fatal("stress changed baseline report")
	}
}
