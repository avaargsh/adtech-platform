package simulator

import (
	"fmt"
	"math/bits"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const BudgetFeedbackPaced Strategy = "budget-feedback-market-paced-v1"

// Fixed prior to seeing validation; 0 is the static shadow-price ablation.
var feedbackGains = [...]int64{0, 4, 16, 64, 256, 1024}

type BudgetFeedbackResult struct {
	Result               SurplusPolicyResult `json:"result"`
	MinWeightBPS         int64               `json:"min_weight_bps"`
	MaxWeightBPS         int64               `json:"max_weight_bps"`
	MaxPrefixDeficitNano int64               `json:"max_prefix_deficit_nano"`
}

type BudgetFeedbackCandidate struct {
	Gain    int64   `json:"gain"`
	Summary Summary `json:"summary"`
}

type BudgetFeedbackReport struct {
	ValidationCandidates           []BudgetFeedbackCandidate `json:"validation_candidates"`
	SelectedGain                   int64                     `json:"selected_gain"`
	SelectedValidation             BudgetFeedbackResult      `json:"selected_validation"`
	Evaluation                     BudgetFeedbackResult      `json:"evaluation"`
	SpendComparisonToFixed         SpendComparison           `json:"spend_comparison_to_fixed"`
	SpendComparisonToScoredSurplus SpendComparison           `json:"spend_comparison_to_scored_surplus"`
	SpendComparisonToMarket        SpendComparison           `json:"spend_comparison_to_market"`
}

// Proportional feedback using only the settled-prefix deficit. Relax the
// validation-selected shadow price when behind the linear target; the
// canonical per-request cap handles overspend. No integration or lookahead.
// The 128-bit ratio avoids overflow even for the maximum int64 budget.
func feedbackWeight(base, gain, target, spent int64) int64 {
	if target <= 0 || spent >= target || gain == 0 {
		return base
	}
	hi, lo := bits.Mul64(uint64(target-spent), uint64(probabilityScale))
	gapBPS, _ := bits.Div64(hi, lo, uint64(target))
	relax := min(int64(gapBPS)*gain, probabilityScale)
	return base - (base-probabilityScale)*relax/probabilityScale
}

func summarizeBudgetFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, base, gain int64) (BudgetFeedbackResult, error) {
	if len(scenario) != len(values) || base < probabilityScale || base > MaxCostWeightBPS || gain < 0 || gain > feedbackGains[len(feedbackGains)-1] {
		return BudgetFeedbackResult{}, fmt.Errorf("invalid feedback policy configuration")
	}
	out := BudgetFeedbackResult{MinWeightBPS: base}
	result, err := summarizeSurplusPolicyWithSpend(cfg, scenario, BudgetFeedbackPaced, func(input Traffic, prior, spent int64) (SurplusBid, error) {
		target := prefixBudget(cfg.BudgetNano, int(prior), len(scenario))
		if spent < 0 || spent > target {
			return SurplusBid{}, fmt.Errorf("invalid prior spend")
		}
		w := feedbackWeight(base, gain, target, spent)
		out.MinWeightBPS = min(out.MinWeightBPS, w)
		out.MaxWeightBPS = max(out.MaxWeightBPS, w)
		out.MaxPrefixDeficitNano = max(out.MaxPrefixDeficitNano, target-spent)
		g, err := conditionalMarketGroup(market, input)
		if err != nil {
			return SurplusBid{}, err
		}
		return chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, w)
	})
	if err != nil {
		return BudgetFeedbackResult{}, err
	}
	out.Result = result
	out.MaxPrefixDeficitNano = max(out.MaxPrefixDeficitNano, result.Summary.RemainingNano)
	return out, nil
}

// Compare at a fixed 99%-of-cap attainment threshold, never at a target
// estimated from the holdout. When none attain it, maximize realized
// validation spend; this is an explicit underdelivery fallback, not promotion.
func selectFeedback(candidates []BudgetFeedbackCandidate, budget int64) int {
	attains := func(s Summary) bool { return budget-s.SpendNano <= budget/100 }
	best := 0
	for i, c := range candidates {
		b := candidates[best]
		ca, ba := attains(c.Summary), attains(b.Summary)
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
		if c.Summary.Conversions > b.Summary.Conversions ||
			(c.Summary.Conversions == b.Summary.Conversions && (c.Summary.SpendNano < b.Summary.SpendNano ||
				(c.Summary.SpendNano == b.Summary.SpendNano && c.Gain < b.Gain))) {
			best = i
		}
	}
	return best
}

func fitFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, base int64) (*BudgetFeedbackReport, error) {
	out := &BudgetFeedbackReport{}
	results := make([]BudgetFeedbackResult, 0, len(feedbackGains))
	for _, g := range feedbackGains {
		r, err := summarizeBudgetFeedback(cfg, scenario, market, values, base, g)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
		out.ValidationCandidates = append(out.ValidationCandidates, BudgetFeedbackCandidate{Gain: g, Summary: r.Result.Summary})
	}
	i := selectFeedback(out.ValidationCandidates, cfg.BudgetNano)
	out.SelectedGain = out.ValidationCandidates[i].Gain
	out.SelectedValidation = results[i]
	return out, nil
}
