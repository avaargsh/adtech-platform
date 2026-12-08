package simulator

import (
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	MarketSurplusExperimentVersion          = "market-surplus-bidding/v1"
	MarketSurplusPaced             Strategy = "market-surplus-paced-v1"
)

type SurplusBid struct {
	Quantile            int           `json:"quantile_percent,omitempty"`
	Price               auction.Price `json:"bid_micro_cpm"`
	WinProbabilityBPS   int64         `json:"win_probability_bps"`
	ExpectedSurplusNano int64         `json:"expected_surplus_nano"`
}

type WinCalibrationBin struct {
	Index           int     `json:"index"`
	N               int     `json:"n"`
	MeanProbability float64 `json:"mean_probability"`
	ObservedWinRate float64 `json:"observed_win_rate"`
}

type WinMetrics struct {
	N       int                 `json:"n"`
	Wins    int                 `json:"wins"`
	Brier   float64             `json:"brier"`
	LogLoss float64             `json:"log_loss"`
	ECE     float64             `json:"ece"`
	Bins    []WinCalibrationBin `json:"bins,omitempty"`
}

type SurplusPolicyResult struct {
	Strategy            Strategy   `json:"strategy"`
	Summary             Summary    `json:"summary"`
	QuarterSpendNano    int64      `json:"quarter_spend_nano"`
	ExpectedSurplusNano int64      `json:"expected_surplus_nano"`
	WinMetrics          WinMetrics `json:"win_metrics"`
}

type MarketSurplusExperiment struct {
	Version                       string               `json:"version"`
	Base                          MarketExperiment     `json:"base_market_experiment"`
	Validation                    SurplusPolicyResult  `json:"validation"`
	Evaluation                    SurplusPolicyResult  `json:"evaluation"`
	SpendComparisonToMarket       SpendComparison      `json:"spend_comparison_to_market"`
	GroupSurplusEvaluation        *SurplusPolicyResult `json:"group_surplus_evaluation,omitempty"`
	SpendComparisonToGroupSurplus *SpendComparison     `json:"spend_comparison_to_group_surplus,omitempty"`
	SpendComparisonToPaced        SpendComparison      `json:"spend_comparison_to_paced"`
}

// chooseSurplusBid maximizes P(win|bid, context) * (expected value - bid)
// over the fixed training-only market quantile grid. It consumes no current
// market, floor, response labels or holdout information.
func chooseSurplusBid(expectedValue int64, group MarketGroup) (SurplusBid, error) {
	return chooseSurplusBidAtFloor(expectedValue, group, 0)
}

func chooseSurplusBidAtFloor(expectedValue int64, group MarketGroup, floor auction.Price) (SurplusBid, error) {
	return chooseWeightedSurplusBidAtFloor(expectedValue, group, floor, probabilityScale)
}

// The shadow price is a bounded multiplier on cost, not a currency amount.
// A weight of one is exactly the original surplus policy.
func chooseWeightedSurplusBidAtFloor(expectedValue int64, group MarketGroup, floor auction.Price, costWeightBPS int64) (SurplusBid, error) {
	if expectedValue < 0 || expectedValue > MaxConversionValueNano || floor < 0 ||
		costWeightBPS < probabilityScale || costWeightBPS > MaxCostWeightBPS {
		return SurplusBid{}, fmt.Errorf("invalid expected conversion value")
	}
	if group.Context.group() < 0 || group.Observations <= 0 || group.Observations > MaxRequests || len(group.Points) == 0 {
		return SurplusBid{}, fmt.Errorf("invalid historical market group")
	}

	var best SurplusBid
	var bestObjective int64
	previousQuantile, previousWins := 0, 0
	previousPrice := auction.Price(0)
	for _, point := range group.Points {
		if point.Quantile <= previousQuantile || point.Quantile > 100 ||
			point.Price <= 0 || int64(point.Price) > MaxConversionValueNano ||
			point.Price < previousPrice || point.Wins < previousWins ||
			point.Wins < 0 || point.Wins > group.Observations {
			return SurplusBid{}, fmt.Errorf("invalid historical market curve")
		}
		previousQuantile, previousPrice, previousWins = point.Quantile, point.Price, point.Wins

		price := int64(point.Price)
		// The ceiling makes price*weight <= 1.28e18 (int64 safe).
		penalty := price * costWeightBPS / probabilityScale
		if expectedValue == 0 || penalty >= expectedValue || point.Wins == 0 || point.Price < floor {
			continue
		}
		// MaxRequests bounds observations at 10,000; this product is at most
		// 1e16 under the configured conversion-value ceiling.
		objective := (expectedValue - penalty) * int64(point.Wins) / int64(group.Observations)
		if objective <= 0 {
			continue
		}
		candidate := SurplusBid{
			Quantile: point.Quantile, Price: point.Price,
			WinProbabilityBPS:   int64(point.Wins) * probabilityScale / int64(group.Observations),
			ExpectedSurplusNano: (expectedValue - price) * int64(point.Wins) / int64(group.Observations),
		}
		if objective > bestObjective ||
			(objective == bestObjective && objective > 0 &&
				(candidate.Price < best.Price || (candidate.Price == best.Price && candidate.Quantile < best.Quantile))) {
			best, bestObjective = candidate, objective
		}
	}
	return best, nil
}

func marketGroupForContext(market []MarketGroup, context *ObservableContext) (MarketGroup, error) {
	if context == nil {
		return MarketGroup{}, fmt.Errorf("missing market context")
	}
	i := context.group()
	if i < 0 || i >= len(market) || market[i].Context != *context {
		return MarketGroup{}, fmt.Errorf("unsupported historical market context")
	}
	return market[i], nil
}

func evaluateSurplus(cfg Config, scenario []fixture, model BidModel, market []MarketGroup) (Result, error) {
	return evaluatePolicy(cfg, MarketSurplusPaced, scenario, func(input Traffic) (auction.Price, error) {
		group, err := marketGroupForContext(market, input.Context)
		if err != nil {
			return 0, err
		}
		value, err := model.candidate(input.Context, cfg.ConversionValueNano)
		if err != nil {
			return 0, err
		}
		selected, err := chooseSurplusBid(int64(value), group)
		if err != nil {
			return 0, err
		}
		return selected.Price, nil
	}, true)
}

// summarizeWinMetrics evaluates the frozen empirical win probabilities only
// for bids admitted by the existing budget and pacing gates.
func summarizeWinMetrics(predictions []int64, outcomes []bool) (WinMetrics, error) {
	if len(predictions) != len(outcomes) {
		return WinMetrics{}, fmt.Errorf("win probability and outcome counts differ")
	}
	if len(predictions) == 0 {
		return WinMetrics{}, nil
	}
	type binAccum struct {
		n, wins     int
		probability float64
	}
	var bins [10]binAccum
	result := WinMetrics{N: len(predictions)}
	for i, bps := range predictions {
		if bps < 0 || bps > probabilityScale {
			return WinMetrics{}, fmt.Errorf("invalid win probability")
		}
		p := float64(bps) / float64(probabilityScale)
		y := 0.0
		if outcomes[i] {
			y = 1
			result.Wins++
		}
		delta := p - y
		result.Brier += delta * delta
		clipped := math.Max(1e-15, math.Min(1-1e-15, p))
		result.LogLoss -= y*math.Log(clipped) + (1-y)*math.Log1p(-clipped)
		bin := int(p * 10)
		if bin > 9 {
			bin = 9
		}
		bins[bin].n++
		bins[bin].probability += p
		if outcomes[i] {
			bins[bin].wins++
		}
	}
	result.Brier /= float64(result.N)
	result.LogLoss /= float64(result.N)
	for i, bin := range bins {
		if bin.n == 0 {
			continue
		}
		mean := bin.probability / float64(bin.n)
		observed := float64(bin.wins) / float64(bin.n)
		result.ECE += float64(bin.n) / float64(result.N) * math.Abs(mean-observed)
		result.Bins = append(result.Bins, WinCalibrationBin{
			Index: i, N: bin.n, MeanProbability: mean, ObservedWinRate: observed,
		})
	}
	return result, nil
}

func summarizeSurplus(cfg Config, scenario []fixture, model BidModel, market []MarketGroup) (SurplusPolicyResult, error) {
	return summarizeSurplusPolicy(cfg, scenario, MarketSurplusPaced, func(input Traffic) (SurplusBid, error) {
		group, err := marketGroupForContext(market, input.Context)
		if err != nil {
			return SurplusBid{}, err
		}
		value, err := model.candidate(input.Context, cfg.ConversionValueNano)
		if err != nil {
			return SurplusBid{}, err
		}
		return chooseSurplusBid(int64(value), group)
	})
}

func summarizeSurplusPolicy(cfg Config, scenario []fixture, strategy Strategy, propose func(Traffic) (SurplusBid, error)) (SurplusPolicyResult, error) {
	return summarizeSurplusPolicyWithSpend(cfg, scenario, strategy, func(input Traffic, _, _ int64) (SurplusBid, error) { return propose(input) })
}

func summarizeSurplusPolicyWithSpend(cfg Config, scenario []fixture, strategy Strategy, propose func(Traffic, int64, int64) (SurplusBid, error)) (SurplusPolicyResult, error) {
	return summarizeSurplusPolicyWithObservation(cfg, scenario, strategy, propose, auctionObservationHooks{})
}

func summarizeSurplusPolicyWithObservation(cfg Config, scenario []fixture, strategy Strategy, propose func(Traffic, int64, int64) (SurplusBid, error), hooks auctionObservationHooks) (SurplusPolicyResult, error) {
	// Save the exact proposal used for clearing; never score again using
	// post-auction evidence or an independently evaluated callback.
	proposals := make([]SurplusBid, 0, len(scenario))
	result, err := evaluatePolicyWithObservation(cfg, strategy, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
		selected, err := propose(input, prior, spent)
		if err != nil {
			return 0, err
		}
		proposals = append(proposals, selected)
		return selected.Price, nil
	}, true, hooks)
	if err != nil {
		return SurplusPolicyResult{}, err
	}
	predictions := make([]int64, 0, len(result.Decisions))
	outcomes := make([]bool, 0, len(result.Decisions))
	var expectedSurplus int64
	for i, decision := range result.Decisions {
		if decision.AdmittedMicroCPM <= 0 {
			continue
		}
		selected := proposals[i]
		if selected.Price != decision.AdmittedMicroCPM {
			return SurplusPolicyResult{}, fmt.Errorf("admitted bid differs from frozen surplus proposal")
		}
		predictions = append(predictions, selected.WinProbabilityBPS)
		outcomes = append(outcomes, decision.WinnerID == CampaignID)
		expectedSurplus += selected.ExpectedSurplusNano
	}
	metrics, err := summarizeWinMetrics(predictions, outcomes)
	if err != nil {
		return SurplusPolicyResult{}, err
	}
	summary := policySummary(cfg, result)
	return SurplusPolicyResult{
		Strategy: result.Strategy, Summary: summary.Summary,
		QuarterSpendNano:    summary.QuarterSpendNano,
		ExpectedSurplusNano: expectedSurplus, WinMetrics: metrics,
	}, nil
}

func compareSpendAgainst(reference Strategy, referenceSummary, selected Summary) SpendComparison {
	hi := max(referenceSummary.SpendNano, selected.SpendNano)
	lo := min(referenceSummary.SpendNano, selected.SpendNano)
	comparison := SpendComparison{
		Reference: reference, SpendDeltaNano: selected.SpendNano - referenceSummary.SpendNano,
		ToleranceNano: hi / 100,
	}
	comparison.Comparable = lo > 0 && hi-lo <= comparison.ToleranceNano
	if comparison.Comparable {
		delta := selected.Conversions - referenceSummary.Conversions
		comparison.ConversionDelta = &delta
	}
	return comparison
}

func findMarketPolicy(results []MarketPolicyResult, strategy Strategy) (MarketPolicyResult, error) {
	for _, result := range results {
		if result.Strategy == strategy {
			return result, nil
		}
	}
	return MarketPolicyResult{}, fmt.Errorf("missing market baseline %q", strategy)
}

// RunMarketSurplusExperiment reuses the frozen train-only response model and
// market curve from RunMarketExperiment. The surplus policy has no validation
// fitted parameter: validation and evaluation are both reporting-only for it.
// The nested market experiment retains the validation-selected quantile policy
// as a baseline, not as an input to the surplus proposal.
func RunMarketSurplusExperiment(cfg Config, validationSeed, evaluationSeed uint64) (MarketSurplusExperiment, error) {
	return runMarketSurplusExperiment(cfg, validationSeed, evaluationSeed, nil)
}

func runMarketSurplusExperiment(cfg Config, validationSeed, evaluationSeed uint64, scorer ResponseScorer) (MarketSurplusExperiment, error) {
	base, err := RunMarketExperiment(cfg, validationSeed, evaluationSeed)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	validationCfg := cfg
	validationCfg.Seed = validationSeed
	validation, _, validationDigest, err := scenarioForConfig(validationCfg)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	if validationDigest != base.Validation.ScenarioSHA256 {
		return MarketSurplusExperiment{}, fmt.Errorf("validation scenario digest mismatch")
	}
	evaluationCfg := cfg
	evaluationCfg.Seed = evaluationSeed
	evaluation, _, evaluationDigest, err := scenarioForConfig(evaluationCfg)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	if evaluationDigest != base.Evaluation.ScenarioSHA256 {
		return MarketSurplusExperiment{}, fmt.Errorf("evaluation scenario digest mismatch")
	}
	summarize := func(c Config, scenario []fixture) (SurplusPolicyResult, error) {
		if scorer == nil {
			return summarizeSurplus(c, scenario, base.Model, base.Market)
		}
		return summarizeScoredSurplus(c, scenario, base.Market, scorer)
	}
	validationResult, err := summarize(validationCfg, validation)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	evaluationResult, err := summarize(evaluationCfg, evaluation)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	marketBaseline, err := findMarketPolicy(base.Results, MarketPaced)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	pacedBaseline, err := findMarketPolicy(base.Results, PacedValue)
	if err != nil {
		return MarketSurplusExperiment{}, err
	}
	out := MarketSurplusExperiment{
		Version: MarketSurplusExperimentVersion, Base: base,
		Validation: validationResult, Evaluation: evaluationResult,
		SpendComparisonToMarket: compareSpendAgainst(MarketPaced, marketBaseline.Summary, evaluationResult.Summary),
		SpendComparisonToPaced:  compareSpendAgainst(PacedValue, pacedBaseline.Summary, evaluationResult.Summary),
	}
	if scorer != nil {
		out.Version = ScoredMarketSurplusExperimentVersion
		group, err := summarizeSurplus(evaluationCfg, evaluation, base.Model, base.Market)
		if err != nil {
			return MarketSurplusExperiment{}, err
		}
		comparison := compareSpendAgainst(MarketSurplusPaced, group.Summary, evaluationResult.Summary)
		out.GroupSurplusEvaluation = &group
		out.SpendComparisonToGroupSurplus = &comparison
	}
	return out, nil
}
