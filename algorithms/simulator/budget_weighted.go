package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BudgetWeightedExperimentVersion          = "budget-weighted-market/v1"
	BudgetWeightedPaced             Strategy = "budget-weighted-market-paced-v1"
	MaxCostWeightBPS                int64    = 1_280_000 // 128x; safe under the synthetic value ceiling.
)

// All grids are fixed before seeing validation or evaluation outcomes.
var floorBandStarts = [...]auction.Price{0, 300_000, 500_000, 700_000}
var conditionalQuantiles = [...]int{5, 10, 15, 20, 25, 30, 35, 40, 45, 50, 55, 60, 65, 70, 75, 80, 85, 90, 95, 100}
var costWeights = [...]int64{10_000, 20_000, 40_000, 80_000, 120_000, 160_000, 240_000, 320_000, 480_000, 640_000, 960_000, 1_280_000}

type ConditionalMarketGroup struct {
	FloorMin          auction.Price `json:"floor_min_micro_cpm"`
	FloorMaxExclusive auction.Price `json:"floor_max_exclusive_micro_cpm,omitempty"`
	MarketGroup
}

type BudgetWeightCandidate struct {
	CostWeightBPS int64   `json:"cost_weight_bps"`
	Summary       Summary `json:"summary"`
}

type BudgetWeightedExperiment struct {
	Version                        string                   `json:"version"`
	Training                       ExperimentSource         `json:"training"`
	Validation                     ExperimentSource         `json:"validation"`
	Evaluation                     ExperimentSource         `json:"evaluation"`
	MarketSHA256                   string                   `json:"conditional_market_sha256"`
	Market                         []ConditionalMarketGroup `json:"conditional_market"`
	ValidationCandidates           []BudgetWeightCandidate  `json:"validation_candidates"`
	SelectedCostWeightBPS          int64                    `json:"selected_cost_weight_bps"`
	SelectedValidation             SurplusPolicyResult      `json:"selected_validation"`
	SelectedEvaluation             SurplusPolicyResult      `json:"selected_evaluation"`
	Baselines                      MarketSurplusExperiment  `json:"baselines"`
	SpendComparisonToScoredSurplus SpendComparison          `json:"spend_comparison_to_scored_surplus"`
	SpendComparisonToMarket        SpendComparison          `json:"spend_comparison_to_market"`
	Feedback                       *BudgetFeedbackReport    `json:"feedback,omitempty"`
	Ablation                       *BudgetAblationReport    `json:"ablation,omitempty"`
	Stability                      *BudgetStabilityReport   `json:"stability,omitempty"`
	Dual                           *BudgetDualReport        `json:"dual,omitempty"`
	Stress                         *BudgetStressReport      `json:"stress,omitempty"`
}

func floorBand(floor auction.Price) int {
	if floor < 0 || int64(floor) > MaxConversionValueNano {
		return -1
	}
	for i := len(floorBandStarts) - 1; i >= 0; i-- {
		if floor >= floorBandStarts[i] {
			return i
		}
	}
	return -1
}

func fitConditionalMarket(scenario []fixture) ([]ConditionalMarketGroup, error) {
	groups := make([]ConditionalMarketGroup, 0, len(placements)*len(devices)*len(floorBandStarts))
	for _, p := range placements {
		for _, d := range devices {
			for i, lower := range floorBandStarts {
				group := ConditionalMarketGroup{FloorMin: lower, MarketGroup: MarketGroup{Context: ObservableContext{Placement: p, Device: d}}}
				if i+1 < len(floorBandStarts) {
					group.FloorMaxExclusive = floorBandStarts[i+1]
				}
				groups = append(groups, group)
			}
		}
	}
	prices := make([][]auction.Price, len(groups))
	for _, f := range scenario {
		input := f.Traffic
		band := floorBand(input.FloorMicroCPM)
		if input.Context == nil || input.Context.group() < 0 || band < 0 {
			return nil, fmt.Errorf("invalid conditional market features")
		}
		index := input.Context.group()*len(floorBandStarts) + band
		threshold, err := winningThreshold(input)
		if err != nil {
			return nil, err
		}
		prices[index] = append(prices[index], threshold)
	}
	for i, values := range prices {
		if len(values) < minGroupObservations {
			return nil, fmt.Errorf("insufficient conditional market observations for %+v floor band %d", groups[i].Context, groups[i].FloorMin)
		}
		groups[i].Observations = len(values)
		groups[i].Points = empiricalMarketPoints(values, conditionalQuantiles[:])
	}
	return groups, nil
}

func conditionalMarketGroup(market []ConditionalMarketGroup, input Traffic) (MarketGroup, error) {
	band := floorBand(input.FloorMicroCPM)
	if input.Context == nil || input.Context.group() < 0 || band < 0 {
		return MarketGroup{}, fmt.Errorf("invalid conditional market context")
	}
	index := input.Context.group()*len(floorBandStarts) + band
	if index >= len(market) {
		return MarketGroup{}, fmt.Errorf("missing conditional market group")
	}
	g := market[index]
	if g.Context != *input.Context || g.FloorMin != floorBandStarts[band] ||
		(band+1 < len(floorBandStarts) && g.FloorMaxExclusive != floorBandStarts[band+1]) ||
		(band+1 == len(floorBandStarts) && g.FloorMaxExclusive != 0) {
		return MarketGroup{}, fmt.Errorf("conditional market group mismatch")
	}
	return g.MarketGroup, nil
}

// Score exactly once per request and reuse those frozen prebid values across
// validation candidates. The callback never sees market prices or labels.
func scoreScenario(cfg Config, scenario []fixture, scorer ResponseScorer) ([]auction.Price, error) {
	values := make([]auction.Price, len(scenario))
	for i, f := range scenario {
		v, err := scoredValue(cfg, f.Traffic, scorer)
		if err != nil {
			return nil, err
		}
		values[i] = v
	}
	return values, nil
}

func summarizeBudgetWeighted(cfg Config, scenario []fixture, market []ConditionalMarketGroup, values []auction.Price, weight int64) (SurplusPolicyResult, error) {
	if len(scenario) != len(values) {
		return SurplusPolicyResult{}, fmt.Errorf("request/value count mismatch")
	}
	index := 0
	return summarizeSurplusPolicy(cfg, scenario, BudgetWeightedPaced, func(input Traffic) (SurplusBid, error) {
		g, err := conditionalMarketGroup(market, input)
		if err != nil {
			return SurplusBid{}, err
		}
		v := values[index]
		index++
		return chooseWeightedSurplusBidAtFloor(int64(v), g, input.FloorMicroCPM, weight)
	})
}

func selectCostWeight(candidates []BudgetWeightCandidate) int {
	best := 0
	for i, c := range candidates {
		b := candidates[best]
		if c.Summary.Conversions > b.Summary.Conversions ||
			(c.Summary.Conversions == b.Summary.Conversions && (c.Summary.SpendNano < b.Summary.SpendNano ||
				(c.Summary.SpendNano == b.Summary.SpendNano && c.CostWeightBPS < b.CostWeightBPS))) {
			best = i
		}
	}
	return best
}

// RunBudgetWeightedExperiment fits the conditional market on the training
// prefix only. It selects a fixed cost multiplier on validation then freezes
// it for holdout. The original canonical auction and hard per-prefix budget
// gates remain the sole synthetic admission path. No adaptive control loop,
// online traffic or financial authority is implied by the selected multiplier.
func RunBudgetWeightedExperiment(cfg Config, validationSeed, evaluationSeed uint64, scorer ResponseScorer) (BudgetWeightedExperiment, error) {
	return runBudgetWeightedExperiment(cfg, validationSeed, evaluationSeed, scorer, false, false)
}

func RunBudgetFeedbackExperiment(cfg Config, validationSeed, evaluationSeed uint64, scorer ResponseScorer) (BudgetWeightedExperiment, error) {
	return runBudgetWeightedExperiment(cfg, validationSeed, evaluationSeed, scorer, true, false)
}

// RunBudgetFeedbackStressExperiment fits only the ordinary training and
// validation scenarios before evaluating a fixed stress suite on the holdout.
func RunBudgetFeedbackStressExperiment(cfg Config, validationSeed, evaluationSeed uint64, scorer ResponseScorer) (BudgetWeightedExperiment, error) {
	return runBudgetWeightedExperiment(cfg, validationSeed, evaluationSeed, scorer, true, true)
}

func runBudgetWeightedExperiment(cfg Config, validationSeed, evaluationSeed uint64, scorer ResponseScorer, feedback, stress bool) (BudgetWeightedExperiment, error) {
	if err := cfg.validate(); err != nil {
		return BudgetWeightedExperiment{}, err
	}
	if cfg.ScenarioVersion != ContextVersion || scorer == nil || cfg.Seed == validationSeed || cfg.Seed == evaluationSeed || validationSeed == evaluationSeed {
		return BudgetWeightedExperiment{}, fmt.Errorf("budget-weighted experiment requires v2, frozen scorer and distinct seeds")
	}
	train, _, trainDigest, err := scenarioForConfig(cfg)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	count := cfg.Requests * 3 / 5
	market, err := fitConditionalMarket(train[:count])
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	raw, err := json.Marshal(market)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	sum := sha256.Sum256(raw)
	validationCfg := cfg
	validationCfg.Seed = validationSeed
	validation, _, validationDigest, err := scenarioForConfig(validationCfg)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	if validationDigest == trainDigest {
		return BudgetWeightedExperiment{}, fmt.Errorf("validation scenario overlaps training")
	}
	values, err := scoreScenario(validationCfg, validation, scorer)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	out := BudgetWeightedExperiment{Version: BudgetWeightedExperimentVersion,
		Training:     ExperimentSource{Seed: cfg.Seed, ScenarioSHA256: trainDigest, Split: "train", Rows: count},
		Validation:   ExperimentSource{Seed: validationSeed, ScenarioSHA256: validationDigest, Split: "all", Rows: cfg.Requests},
		MarketSHA256: hex.EncodeToString(sum[:]), Market: market}
	results := make([]SurplusPolicyResult, 0, len(costWeights))
	for _, weight := range costWeights {
		result, err := summarizeBudgetWeighted(validationCfg, validation, market, values, weight)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
		out.ValidationCandidates = append(out.ValidationCandidates, BudgetWeightCandidate{CostWeightBPS: weight, Summary: result.Summary})
		results = append(results, result)
	}
	best := selectCostWeight(out.ValidationCandidates)
	out.SelectedCostWeightBPS = out.ValidationCandidates[best].CostWeightBPS
	out.SelectedValidation = results[best]
	if feedback {
		out.Feedback, err = fitFeedback(validationCfg, validation, market, values, out.SelectedCostWeightBPS)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
		out.Stability, err = fitStableFeedback(validationCfg, validation, market, values, out.SelectedCostWeightBPS, out.Feedback.SelectedValidation)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
		out.Dual, err = fitDualFeedback(validationCfg, validation, market, values, out.SelectedCostWeightBPS)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
	}
	var ablationMarkets budgetAblationMarkets
	if feedback {
		ablationMarkets, err = fitBudgetAblationMarkets(train[:count])
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
	}
	// Nothing from this point can change market, fitting, selected weight or gain.
	evaluationCfg := cfg
	evaluationCfg.Seed = evaluationSeed
	evaluation, _, evaluationDigest, err := scenarioForConfig(evaluationCfg)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	if evaluationDigest == trainDigest || evaluationDigest == validationDigest {
		return BudgetWeightedExperiment{}, fmt.Errorf("evaluation scenario overlaps fitting data")
	}
	out.Evaluation = ExperimentSource{Seed: evaluationSeed, ScenarioSHA256: evaluationDigest, Split: "all", Rows: cfg.Requests}
	values, err = scoreScenario(evaluationCfg, evaluation, scorer)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	out.SelectedEvaluation, err = summarizeBudgetWeighted(evaluationCfg, evaluation, market, values, out.SelectedCostWeightBPS)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	out.Baselines, err = RunScoredMarketSurplusExperiment(cfg, validationSeed, evaluationSeed, scorer)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	if out.Baselines.Base.Training != out.Training || out.Baselines.Base.Validation != out.Validation || out.Baselines.Base.Evaluation != out.Evaluation {
		return BudgetWeightedExperiment{}, fmt.Errorf("baseline scenario provenance mismatch")
	}
	baseline, err := findMarketPolicy(out.Baselines.Base.Results, MarketPaced)
	if err != nil {
		return BudgetWeightedExperiment{}, err
	}
	out.SpendComparisonToScoredSurplus = compareSpendAgainst(ScoredMarketSurplusPaced, out.Baselines.Evaluation.Summary, out.SelectedEvaluation.Summary)
	out.SpendComparisonToMarket = compareSpendAgainst(MarketPaced, baseline.Summary, out.SelectedEvaluation.Summary)
	if out.Feedback != nil {
		f := out.Feedback
		f.Evaluation, err = summarizeBudgetFeedback(evaluationCfg, evaluation, market, values, out.SelectedCostWeightBPS, f.SelectedGain)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
		feedbackSummary := f.Evaluation.Result.Summary
		f.SpendComparisonToFixed = compareSpendAgainst(BudgetWeightedPaced, out.SelectedEvaluation.Summary, feedbackSummary)
		f.SpendComparisonToMarket = compareSpendAgainst(MarketPaced, baseline.Summary, feedbackSummary)
		f.SpendComparisonToScoredSurplus = compareSpendAgainst(ScoredMarketSurplusPaced, out.Baselines.Evaluation.Summary, feedbackSummary)
		stable := out.Stability
		stable.Evaluation, err = summarizeStableBudgetFeedback(evaluationCfg, evaluation, market, values, out.SelectedCostWeightBPS, stable.SelectedConfig)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
		ss := stable.Evaluation.Result.Summary
		stable.EvaluationMetrics = ablationMetrics(ss, evaluationCfg.BudgetNano)
		stable.EvaluationAssessment = assessStableFeedback(f.Evaluation, stable.Evaluation)
		stable.SpendComparisonToFeedback = compareSpendAgainst(BudgetFeedbackPaced, feedbackSummary, ss)
		stable.SpendComparisonToFixed = compareSpendAgainst(BudgetWeightedPaced, out.SelectedEvaluation.Summary, ss)
		stable.SpendComparisonToMarket = compareSpendAgainst(MarketPaced, baseline.Summary, ss)
		stable.SpendComparisonToScoredSurplus = compareSpendAgainst(ScoredMarketSurplusPaced, out.Baselines.Evaluation.Summary, ss)
		dual := out.Dual
		dual.Evaluation, err = summarizeDualBudgetFeedback(evaluationCfg, evaluation, market, values, out.SelectedCostWeightBPS, dual.SelectedConfig)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
		ds := dual.Evaluation.Result.Summary
		dual.EvaluationMetrics = ablationMetrics(ds, evaluationCfg.BudgetNano)
		dual.SpendComparisonToStability = compareSpendAgainst(BudgetStableFeedbackPaced, ss, ds)
		dual.SpendComparisonToFeedback = compareSpendAgainst(BudgetFeedbackPaced, feedbackSummary, ds)
		dual.SpendComparisonToFixed = compareSpendAgainst(BudgetWeightedPaced, out.SelectedEvaluation.Summary, ds)
		dual.SpendComparisonToMarket = compareSpendAgainst(MarketPaced, baseline.Summary, ds)
		dual.SpendComparisonToScoredSurplus = compareSpendAgainst(ScoredMarketSurplusPaced, out.Baselines.Evaluation.Summary, ds)
		if stress {
			out.Stress, err = summarizeBudgetStress(evaluationCfg, evaluation, values, out)
			if err != nil {
				return BudgetWeightedExperiment{}, err
			}
		}
		out.Ablation, err = summarizeBudgetAblation(evaluationCfg, evaluation, values, ablationMarkets, out)
		if err != nil {
			return BudgetWeightedExperiment{}, err
		}
	}
	return out, nil
}
