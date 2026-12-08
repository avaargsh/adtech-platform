package simulator

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BudgetDualVersion          = "budget-dual/v1"
	BudgetDualPaced   Strategy = "budget-dual-paced-v1"
)

type BudgetDualConfig struct {
	StepBPS          int64 `json:"dual_step_bps"`
	IntervalRequests int   `json:"update_interval_requests"`
	MaxStepBPS       int64 `json:"max_step_bps"`
	DeadbandBPS      int64 `json:"window_error_deadband_bps"`
}

func (c BudgetDualConfig) validate() error {
	if c.StepBPS < 0 || c.StepBPS > MaxCostWeightBPS || c.IntervalRequests < 10 || c.IntervalRequests > 250 || c.MaxStepBPS <= 0 || c.MaxStepBPS > MaxCostWeightBPS-probabilityScale || c.DeadbandBPS < 0 || c.DeadbandBPS > probabilityScale {
		return fmt.Errorf("invalid dual pacing config")
	}
	return nil
}

// signedBlockError returns the settled block's overspend ratio in BPS,
// clipped to [-1,1]. A zero target gives no update. Inputs are nonnegative
// deltas of monotonic prefix spend/target, not absolute cumulative values.
func signedBlockError(target, spent int64) int64 {
	if target == 0 {
		return 0
	}
	if spent >= target {
		return feedbackRatioBPS(min(spent-target, target), target)
	}
	return -feedbackRatioBPS(target-spent, target)
}

// Each independent replay owns its controller. The signed settled window
// error can be positive even under the canonical cumulative prefix cap,
// when the policy catches up a preceding deficit. No unsettled event or
// future market observation enters the update.
type dualController struct {
	config     BudgetDualConfig
	current    int64
	lastTarget int64
	lastSpent  int64
}

func (d *dualController) weight(prior, target, spent int64) int64 {
	c := d.config
	if prior == 0 || prior%int64(c.IntervalRequests) != 0 {
		return d.current
	}
	errBPS := signedBlockError(target-d.lastTarget, spent-d.lastSpent)
	d.lastTarget, d.lastSpent = target, spent
	magnitude := max(max(errBPS, -errBPS)-c.DeadbandBPS, 0)
	step := min(magnitude*c.StepBPS/probabilityScale, c.MaxStepBPS)
	if errBPS < 0 {
		step = -step
	}
	d.current = max(probabilityScale, min(MaxCostWeightBPS, d.current+step))
	return d.current
}

func summarizeDualBudgetFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, anchor int64, c BudgetDualConfig) (BudgetFeedbackResult, error) {
	if err := c.validate(); err != nil {
		return BudgetFeedbackResult{}, err
	}
	if anchor < probabilityScale || anchor > MaxCostWeightBPS {
		return BudgetFeedbackResult{}, fmt.Errorf("invalid dual pacing anchor")
	}
	d := dualController{config: c, current: anchor}
	return summarizeBudgetFeedbackPolicy(cfg, scenario, market, values, MaxCostWeightBPS, BudgetDualPaced, d.weight)
}

type BudgetDualCandidate struct {
	Config           BudgetDualConfig `json:"config"`
	Summary          Summary          `json:"summary"`
	WeightChanges    int              `json:"weight_changes"`
	MaxWeightStepBPS int64            `json:"max_weight_step_bps"`
}

type BudgetDualReport struct {
	Version                        string                `json:"version"`
	ValidationCandidates           []BudgetDualCandidate `json:"validation_candidates"`
	SelectedConfig                 BudgetDualConfig      `json:"selected_config"`
	SelectedValidation             BudgetFeedbackResult  `json:"selected_validation"`
	Evaluation                     BudgetFeedbackResult  `json:"evaluation"`
	EvaluationMetrics              BudgetAblationMetrics `json:"evaluation_metrics"`
	SpendComparisonToStability     SpendComparison       `json:"spend_comparison_to_stability"`
	SpendComparisonToFeedback      SpendComparison       `json:"spend_comparison_to_feedback"`
	SpendComparisonToFixed         SpendComparison       `json:"spend_comparison_to_fixed"`
	SpendComparisonToMarket        SpendComparison       `json:"spend_comparison_to_market"`
	SpendComparisonToScoredSurplus SpendComparison       `json:"spend_comparison_to_scored_surplus"`
}

func dualConfigs() []BudgetDualConfig {
	// Static reference, then a predeclared step/interval grid. Neither
	// market nor holdout results determine this grid or its tie order.
	out := []BudgetDualConfig{{IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}}
	for _, interval := range []int{25, 50, 100} {
		for _, step := range []int64{20000, 80000, 320000} {
			out = append(out, BudgetDualConfig{StepBPS: step, IntervalRequests: interval, MaxStepBPS: 20000, DeadbandBPS: 5})
		}
	}
	return out
}

func fitDualFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, anchor int64) (*BudgetDualReport, error) {
	out := &BudgetDualReport{Version: BudgetDualVersion}
	var results []BudgetFeedbackResult
	// Reuse the stability policy's exact ranking over common evidence.
	// Controller-specific config and acceptance audit are not ranking inputs.
	var ranks []BudgetStableCandidate
	for _, c := range dualConfigs() {
		r, err := summarizeDualBudgetFeedback(cfg, scenario, market, values, anchor, c)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
		out.ValidationCandidates = append(out.ValidationCandidates, BudgetDualCandidate{Config: c, Summary: r.Result.Summary, WeightChanges: r.WeightChanges, MaxWeightStepBPS: r.MaxWeightStepBPS})
		ranks = append(ranks, BudgetStableCandidate{Summary: r.Result.Summary, WeightChanges: r.WeightChanges, MaxWeightStepBPS: r.MaxWeightStepBPS})
	}
	i := selectStableCandidate(ranks, cfg.BudgetNano)
	out.SelectedConfig = out.ValidationCandidates[i].Config
	out.SelectedValidation = results[i]
	return out, nil
}
