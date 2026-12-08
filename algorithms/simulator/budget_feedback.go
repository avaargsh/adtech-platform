package simulator

import (
	"fmt"
	"math/bits"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const BudgetFeedbackPaced Strategy = "budget-feedback-market-paced-v1"
const feedbackTraceIntervalRequests = 250

// FeedbackCheckpoint samples the settled prefix. NextWeightBPS is the
// multiplier for the next request; it is omitted at the terminal checkpoint.
type FeedbackCheckpoint struct {
	CompletedRequests int    `json:"completed_requests"`
	TargetNano        int64  `json:"target_nano"`
	SpentNano         int64  `json:"spent_nano"`
	DeficitBPS        int64  `json:"deficit_bps"`
	NextWeightBPS     *int64 `json:"next_weight_bps,omitempty"`
}

// Fixed prior to seeing validation; 0 is the static shadow-price ablation.
var feedbackGains = [...]int64{0, 4, 16, 64, 256, 1024}

type BudgetFeedbackResult struct {
	Result                SurplusPolicyResult  `json:"result"`
	MinWeightBPS          int64                `json:"min_weight_bps"`
	MaxWeightBPS          int64                `json:"max_weight_bps"`
	MaxPrefixDeficitNano  int64                `json:"max_prefix_deficit_nano"`
	UtilizationBPS        int64                `json:"budget_utilization_bps"`
	Attained99Percent     bool                 `json:"attained_99_percent"`
	WeightChanges         int                  `json:"weight_changes"`
	MaxWeightStepBPS      int64                `json:"max_weight_step_bps"`
	FloorWeightRequests   int                  `json:"floor_weight_requests"`
	TraceIntervalRequests int                  `json:"trace_interval_requests"`
	Trace                 []FeedbackCheckpoint `json:"trace"`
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
	gapBPS := feedbackRatioBPS(target-spent, target)
	relax := min(gapBPS*gain, probabilityScale)
	return base - (base-probabilityScale)*relax/probabilityScale
}

// The caller proves 0 <= numerator <= denominator; zero budget has no
// utilization/deficit ratio. Multiplication uses a full 128-bit product.
func feedbackRatioBPS(numerator, denominator int64) int64 {
	if denominator == 0 {
		return 0
	}
	hi, lo := bits.Mul64(uint64(numerator), uint64(probabilityScale))
	q, _ := bits.Div64(hi, lo, uint64(denominator))
	return int64(q)
}

func feedbackCheckpoint(completed int, target, spent int64, next *int64) FeedbackCheckpoint {
	return FeedbackCheckpoint{CompletedRequests: completed, TargetNano: target, SpentNano: spent,
		DeficitBPS: feedbackRatioBPS(target-spent, target), NextWeightBPS: next}
}

func attainedBudget99(spent, budget int64) bool {
	return budget > 0 && spent >= 0 && spent <= budget && budget-spent <= budget/100
}

func summarizeBudgetFeedback(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, base, gain int64) (BudgetFeedbackResult, error) {
	if gain < 0 || gain > feedbackGains[len(feedbackGains)-1] {
		return BudgetFeedbackResult{}, fmt.Errorf("invalid feedback gain")
	}
	return summarizeBudgetFeedbackPolicy(cfg, scenario, market, values, base, BudgetFeedbackPaced, func(_, target, spent int64) int64 { return feedbackWeight(base, gain, target, spent) })
}

// Collect exactly the same settled-prefix and canonical auction evidence for
// both the per-request proportional diagnostic and the bounded controller.
func summarizeBudgetFeedbackPolicy(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, base int64, strategy Strategy, weight func(prior, target, spent int64) int64) (BudgetFeedbackResult, error) {
	return summarizeFeedbackWithObservation(cfg, scenario, values, base, strategy, weight, func(input Traffic, _ int64) (MarketGroup, error) {
		return conditionalMarketGroup(market, input)
	}, auctionObservationHooks{})
}

func summarizeFeedbackWithObservation(cfg Config, scenario []fixture, values []auction.Price, base int64, strategy Strategy, weight func(prior, target, spent int64) int64, marketFor func(Traffic, int64) (MarketGroup, error), hooks auctionObservationHooks) (BudgetFeedbackResult, error) {
	if err := cfg.validate(); err != nil {
		return BudgetFeedbackResult{}, err
	}
	if len(scenario) != cfg.Requests || len(scenario) != len(values) || base < probabilityScale || base > MaxCostWeightBPS || weight == nil || marketFor == nil {
		return BudgetFeedbackResult{}, fmt.Errorf("invalid feedback policy configuration")
	}
	out := BudgetFeedbackResult{MinWeightBPS: base, TraceIntervalRequests: feedbackTraceIntervalRequests}
	var previousWeight int64
	result, err := summarizeSurplusPolicyWithObservation(cfg, scenario, strategy, func(input Traffic, prior, spent int64) (SurplusBid, error) {
		target := prefixBudget(cfg.BudgetNano, int(prior), len(scenario))
		if spent < 0 || spent > target {
			return SurplusBid{}, fmt.Errorf("invalid prior spend")
		}
		w := weight(prior, target, spent)
		if w < probabilityScale || w > base {
			return SurplusBid{}, fmt.Errorf("feedback weight outside anchor bounds")
		}
		out.MinWeightBPS = min(out.MinWeightBPS, w)
		out.MaxWeightBPS = max(out.MaxWeightBPS, w)
		out.MaxPrefixDeficitNano = max(out.MaxPrefixDeficitNano, target-spent)
		if w == probabilityScale {
			out.FloorWeightRequests++
		}
		if prior > 0 && w != previousWeight {
			out.WeightChanges++
			out.MaxWeightStepBPS = max(out.MaxWeightStepBPS, max(w-previousWeight, previousWeight-w))
		}
		previousWeight = w
		if prior%feedbackTraceIntervalRequests == 0 {
			// A fresh local copy preserves the exact next weight even when
			// the loop computes a different multiplier on the next request.
			next := w
			out.Trace = append(out.Trace, feedbackCheckpoint(int(prior), target, spent, &next))
		}
		g, err := marketFor(input, prior)
		if err != nil {
			return SurplusBid{}, err
		}
		return chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, w)
	}, hooks)
	if err != nil {
		return BudgetFeedbackResult{}, err
	}
	out.Result = result
	out.MaxPrefixDeficitNano = max(out.MaxPrefixDeficitNano, result.Summary.RemainingNano)
	out.UtilizationBPS = feedbackRatioBPS(result.Summary.SpendNano, cfg.BudgetNano)
	out.Attained99Percent = attainedBudget99(result.Summary.SpendNano, cfg.BudgetNano)
	out.Trace = append(out.Trace, feedbackCheckpoint(cfg.Requests, cfg.BudgetNano, result.Summary.SpendNano, nil))
	return out, nil
}

// Compare at a fixed 99%-of-cap attainment threshold, never at a target
// estimated from the holdout. When none attain it, maximize realized
// validation spend; this is an explicit underdelivery fallback, not promotion.
func selectFeedback(candidates []BudgetFeedbackCandidate, budget int64) int {
	attains := func(s Summary) bool { return attainedBudget99(s.SpendNano, budget) }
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
