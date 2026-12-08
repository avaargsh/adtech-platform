package simulator

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BudgetStabilityVersion             = "budget-stability/v1"
	BudgetStableFeedbackPaced Strategy = "budget-stable-feedback-paced-v1"
)

type BudgetStableConfig struct {
	Gain             int64 `json:"gain"`
	IntervalRequests int   `json:"update_interval_requests"`
	MaxStepBPS       int64 `json:"max_step_bps"`
	DeadbandBPS      int64 `json:"deficit_deadband_bps"`
}

func (c BudgetStableConfig) validate() error {
	if c.Gain < 0 || c.Gain > 1024 || c.IntervalRequests < 10 || c.IntervalRequests > 250 || c.MaxStepBPS <= 0 || c.MaxStepBPS > MaxCostWeightBPS-probabilityScale || c.DeadbandBPS < 0 || c.DeadbandBPS > probabilityScale {
		return fmt.Errorf("invalid stable feedback config")
	}
	return nil
}

// BudgetStabilityAssessment is a conservative offline acceptance audit,
// separate from candidate ranking. A false Passed is never a promotion
// signal; in particular a static reference cannot strictly improve churn.
type BudgetStabilityAssessment struct {
	ReferenceAttained99Percent  bool `json:"reference_attained_99_percent"`
	CandidateAttained99Percent  bool `json:"candidate_attained_99_percent"`
	ComparableSpend             bool `json:"comparable_spend"`
	Retains95PercentConversions bool `json:"retains_95_percent_conversions"`
	ReducedWeightChanges        bool `json:"reduced_weight_changes"`
	ReducedMaxWeightStep        bool `json:"reduced_max_weight_step"`
	Passed                      bool `json:"passed"`
}

func assessStableFeedback(reference, candidate BudgetFeedbackResult) BudgetStabilityAssessment {
	comparison := compareSpendAgainst(BudgetFeedbackPaced, reference.Result.Summary, candidate.Result.Summary)
	conversions := reference.Result.Summary.Conversions
	out := BudgetStabilityAssessment{
		ReferenceAttained99Percent:  reference.Attained99Percent,
		CandidateAttained99Percent:  candidate.Attained99Percent,
		ComparableSpend:             comparison.Comparable,
		Retains95PercentConversions: candidate.Result.Summary.Conversions >= conversions-conversions/20,
		ReducedWeightChanges:        candidate.WeightChanges < reference.WeightChanges,
		ReducedMaxWeightStep:        candidate.MaxWeightStepBPS < reference.MaxWeightStepBPS,
	}
	out.Passed = out.ReferenceAttained99Percent && out.CandidateAttained99Percent && out.ComparableSpend &&
		out.Retains95PercentConversions && out.ReducedWeightChanges && out.ReducedMaxWeightStep
	return out
}

type BudgetStableCandidate struct {
	Config           BudgetStableConfig        `json:"config"`
	Summary          Summary                   `json:"summary"`
	WeightChanges    int                       `json:"weight_changes"`
	MaxWeightStepBPS int64                     `json:"max_weight_step_bps"`
	Assessment       BudgetStabilityAssessment `json:"assessment"`
}

type BudgetStabilityReport struct {
	Version                        string                    `json:"version"`
	ValidationCandidates           []BudgetStableCandidate   `json:"validation_candidates"`
	SelectedConfig                 BudgetStableConfig        `json:"selected_config"`
	SelectedValidation             BudgetFeedbackResult      `json:"selected_validation"`
	ValidationAssessment           BudgetStabilityAssessment `json:"validation_assessment"`
	EvaluationAssessment           BudgetStabilityAssessment `json:"evaluation_assessment"`
	Evaluation                     BudgetFeedbackResult      `json:"evaluation"`
	EvaluationMetrics              BudgetAblationMetrics     `json:"evaluation_metrics"`
	SpendComparisonToFeedback      SpendComparison           `json:"spend_comparison_to_feedback"`
	SpendComparisonToFixed         SpendComparison           `json:"spend_comparison_to_fixed"`
	SpendComparisonToMarket        SpendComparison           `json:"spend_comparison_to_market"`
	SpendComparisonToScoredSurplus SpendComparison           `json:"spend_comparison_to_scored_surplus"`
}

// Only a completed block can change the held multiplier. At a boundary,
// use the cumulative settled-prefix deficit, subtract an error deadband,
// and clamp the requested change in either direction. This is a sampled
// proportional controller, not a sliding-window estimator or PID.
func stableWeight(base int64, c BudgetStableConfig, prior, target, spent, current int64) int64 {
	if prior == 0 || c.Gain == 0 {
		return base
	}
	if prior%int64(c.IntervalRequests) != 0 {
		return current
	}
	gap := feedbackRatioBPS(target-spent, target)
	relax := min(max(gap-c.DeadbandBPS, 0)*c.Gain, probabilityScale)
	desired := base - (base-probabilityScale)*relax/probabilityScale
	return max(current-c.MaxStepBPS, min(current+c.MaxStepBPS, desired))
}

func summarizeStableBudgetFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, base int64, c BudgetStableConfig) (BudgetFeedbackResult, error) {
	if err := c.validate(); err != nil {
		return BudgetFeedbackResult{}, err
	}
	// Local state belongs to this one independent strategy replay.
	current := base
	return summarizeBudgetFeedbackPolicy(cfg, scenario, market, values, base, BudgetStableFeedbackPaced, func(prior, target, spent int64) int64 {
		current = stableWeight(base, c, prior, target, spent, current)
		return current
	})
}

func stableConfigs() []BudgetStableConfig {
	// The grid and tie order are fixed before validation. Gain 0 is the
	// static policy and is always a candidate, never a forced fallback.
	out := []BudgetStableConfig{{Gain: 0, IntervalRequests: 10, MaxStepBPS: 20000, DeadbandBPS: 5}}
	for _, i := range []int{10, 25, 50} {
		for _, s := range []int64{20000, 80000} {
			for _, g := range []int64{64, 256} {
				out = append(out, BudgetStableConfig{Gain: g, IntervalRequests: i, MaxStepBPS: s, DeadbandBPS: 5})
			}
		}
	}
	return out
}

// Same budget-attainment priority as the previous controller. Among
// attainable candidates use conversions, then minimize measured churn
// and maximum step, then lower realized spend. Exact ties keep grid order.
func selectStableCandidate(candidates []BudgetStableCandidate, budget int64) int {
	best := 0
	for i, c := range candidates {
		b := candidates[best]
		ca, ba := attainedBudget99(c.Summary.SpendNano, budget), attainedBudget99(b.Summary.SpendNano, budget)
		if ca != ba {
			if ca {
				best = i
			}
			continue
		}
		if !ca && c.Summary.SpendNano != b.Summary.SpendNano {
			if c.Summary.SpendNano > b.Summary.SpendNano {
				best = i
			}
			continue
		}
		if c.Summary.Conversions != b.Summary.Conversions {
			if c.Summary.Conversions > b.Summary.Conversions {
				best = i
			}
			continue
		}
		if c.WeightChanges != b.WeightChanges {
			if c.WeightChanges < b.WeightChanges {
				best = i
			}
			continue
		}
		if c.MaxWeightStepBPS != b.MaxWeightStepBPS {
			if c.MaxWeightStepBPS < b.MaxWeightStepBPS {
				best = i
			}
			continue
		}
		if c.Summary.SpendNano < b.Summary.SpendNano {
			best = i
		}
	}
	return best
}

func fitStableFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, base int64, reference BudgetFeedbackResult) (*BudgetStabilityReport, error) {
	out := &BudgetStabilityReport{Version: BudgetStabilityVersion}
	var results []BudgetFeedbackResult
	for _, c := range stableConfigs() {
		r, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, base, c)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
		out.ValidationCandidates = append(out.ValidationCandidates, BudgetStableCandidate{Config: c, Summary: r.Result.Summary, WeightChanges: r.WeightChanges, MaxWeightStepBPS: r.MaxWeightStepBPS, Assessment: assessStableFeedback(reference, r)})
	}
	i := selectStableCandidate(out.ValidationCandidates, cfg.BudgetNano)
	out.SelectedConfig = out.ValidationCandidates[i].Config
	out.SelectedValidation = results[i]
	out.ValidationAssessment = out.ValidationCandidates[i].Assessment
	return out, nil
}
