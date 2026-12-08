package simulator

import (
	"fmt"
	"math"
	"sort"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	MarketExperimentVersion          = "market-quantile-bidding/v1"
	MarketPaced             Strategy = "market-quantile-paced-v1"
)

var marketQuantiles = [...]int{10, 25, 50, 75, 90, 100}

type MarketPoint struct {
	Quantile int           `json:"quantile_percent"`
	Price    auction.Price `json:"price_micro_cpm"`
	Wins     int           `json:"historical_wins_at_price"`
}

type MarketGroup struct {
	Context      ObservableContext `json:"context"`
	Observations int               `json:"observations"`
	Points       []MarketPoint     `json:"points"`
}

type MarketValidationCandidate struct {
	Quantile int     `json:"quantile_percent"`
	Summary  Summary `json:"summary"`
}

type MarketPolicyResult struct {
	Strategy         Strategy `json:"strategy"`
	Summary          Summary  `json:"summary"`
	QuarterSpendNano int64    `json:"quarter_spend_nano"`
}

type SpendComparison struct {
	Reference       Strategy `json:"reference"`
	SpendDeltaNano  int64    `json:"spend_delta_nano"`
	ToleranceNano   int64    `json:"tolerance_nano"`
	Comparable      bool     `json:"comparable"`
	ConversionDelta *int     `json:"conversion_delta,omitempty"`
}

type MarketExperiment struct {
	Version              string                      `json:"version"`
	TrainingConfig       Config                      `json:"training_config"`
	Config               Config                      `json:"evaluation_config"`
	Training             ExperimentSource            `json:"training"`
	Validation           ExperimentSource            `json:"validation"`
	Evaluation           ExperimentSource            `json:"evaluation"`
	Model                BidModel                    `json:"model"`
	Market               []MarketGroup               `json:"historical_market"`
	ValidationCandidates []MarketValidationCandidate `json:"validation_candidates"`
	SelectedQuantile     int                         `json:"selected_quantile_percent"`
	Results              []MarketPolicyResult        `json:"results"`
	SpendComparison      SpendComparison             `json:"spend_comparison"`
}

// winningThreshold is the minimum positive normalized focal bid that clears
// the synthetic request. Equal-price identity ties follow auction.Clear.
// This is historical offline evidence, never an online feature.
func winningThreshold(t Traffic) (auction.Price, error) {
	if t.FloorMicroCPM < 0 {
		return 0, fmt.Errorf("negative historical floor")
	}
	threshold := max(auction.Price(1), t.FloorMicroCPM)
	seen := make(map[string]bool, len(t.Market))
	for _, m := range t.Market {
		if m.BidderID == "" {
			continue
		}
		// All synthetic market bids share the request's bid ID. Clear
		// rejects a duplicate even if its price would be filtered.
		if m.BidderID == CampaignID || seen[m.BidderID] {
			return 0, fmt.Errorf("duplicate historical bid identity")
		}
		seen[m.BidderID] = true
		if m.MicroCPM <= 0 || m.MicroCPM < t.FloorMicroCPM {
			continue
		}
		p := m.MicroCPM
		if m.BidderID < CampaignID {
			if p == math.MaxInt64 {
				return 0, fmt.Errorf("unreachable historical price threshold")
			}
			p++
		}
		threshold = max(threshold, p)
	}
	return threshold, nil
}

func fitMarket(scenario []fixture) ([]MarketGroup, error) {
	return fitMarketWithQuantiles(scenario, marketQuantiles[:])
}

func fitMarketWithQuantiles(scenario []fixture, quantiles []int) ([]MarketGroup, error) {
	groups := make([]MarketGroup, 0, len(placements)*len(devices))
	for _, p := range placements {
		for _, d := range devices {
			groups = append(groups, MarketGroup{Context: ObservableContext{Placement: p, Device: d}})
		}
	}
	prices := make([][]auction.Price, len(groups))
	for _, f := range scenario {
		c := f.Traffic.Context
		if c == nil || c.group() < 0 {
			return nil, fmt.Errorf("missing or invalid historical context")
		}
		price, err := winningThreshold(f.Traffic)
		if err != nil {
			return nil, err
		}
		prices[c.group()] = append(prices[c.group()], price)
	}
	for i, values := range prices {
		if len(values) < minGroupObservations {
			return nil, fmt.Errorf("insufficient historical market observations for %+v", groups[i].Context)
		}
		groups[i].Observations = len(values)
		groups[i].Points = empiricalMarketPoints(values, quantiles)
	}
	return groups, nil
}

// empiricalMarketPoints is shared by the original context-only CDF
// and the floor-conditioned market. The quantile grid is fixed by contract.
func empiricalMarketPoints(values []auction.Price, quantiles []int) []MarketPoint {
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	points := make([]MarketPoint, 0, len(quantiles))
	for _, q := range quantiles {
		price := values[(q*len(values)+99)/100-1]
		wins := sort.Search(len(values), func(i int) bool { return values[i] > price })
		points = append(points, MarketPoint{Quantile: q, Price: price, Wins: wins})
	}
	return points
}

func evaluateMarket(cfg Config, scenario []fixture, model BidModel, market []MarketGroup, q int) (Result, error) {
	return evaluatePolicy(cfg, MarketPaced, scenario, func(input Traffic) (auction.Price, error) {
		value, err := model.candidate(input.Context, cfg.ConversionValueNano)
		if err != nil {
			return 0, err
		}
		i := input.Context.group()
		if i >= len(market) || market[i].Context != *input.Context {
			return 0, fmt.Errorf("unsupported historical market context")
		}
		for _, point := range market[i].Points {
			if point.Quantile == q {
				return min(value, point.Price), nil
			}
		}
		return 0, fmt.Errorf("unknown market quantile %d", q)
	}, true)
}

func chooseMarketQuantile(candidates []MarketValidationCandidate) int {
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.Summary.Conversions > best.Summary.Conversions || c.Summary.Conversions == best.Summary.Conversions && (c.Summary.SpendNano < best.Summary.SpendNano || c.Summary.SpendNano == best.Summary.SpendNano && c.Quantile < best.Quantile) {
			best = c
		}
	}
	return best.Quantile
}

func compareSpend(reference, selected Summary) SpendComparison {
	hi, lo := max(reference.SpendNano, selected.SpendNano), min(reference.SpendNano, selected.SpendNano)
	r := SpendComparison{Reference: PacedValue, SpendDeltaNano: selected.SpendNano - reference.SpendNano, ToleranceNano: hi / 100}
	r.Comparable = lo > 0 && hi-lo <= r.ToleranceNano
	if r.Comparable {
		delta := selected.Conversions - reference.Conversions
		r.ConversionDelta = &delta
	}
	return r
}

func policySummary(cfg Config, r Result) MarketPolicyResult {
	n := cfg.Requests / 4
	var spent int64
	if n > 0 {
		spent = cfg.BudgetNano - r.Decisions[n-1].RemainingNano
	}
	return MarketPolicyResult{Strategy: r.Strategy, Summary: r.Summary, QuarterSpendNano: spent}
}

// RunMarketExperiment fits observed response rates and historical market
// quantiles on the same training prefix. Validation chooses the quantile
// at the common budget cap by conversions, then lower spend, then lower
// quantile. Only the frozen selected policy reaches the independent holdout.
// Fully observed competitor prices are synthetic fixture evidence.
func RunMarketExperiment(cfg Config, validationSeed, evaluationSeed uint64) (MarketExperiment, error) {
	if err := cfg.validate(); err != nil {
		return MarketExperiment{}, err
	}
	if cfg.ScenarioVersion != ContextVersion {
		return MarketExperiment{}, fmt.Errorf("market experiment requires %s", ContextVersion)
	}
	if cfg.Seed == validationSeed || cfg.Seed == evaluationSeed || validationSeed == evaluationSeed {
		return MarketExperiment{}, fmt.Errorf("training, validation and evaluation seeds must be distinct")
	}
	trainCfg, ds, model, err := prepareBidTraining(cfg)
	if err != nil {
		return MarketExperiment{}, err
	}
	train, _, trainDigest, err := scenarioForConfig(trainCfg)
	if err != nil {
		return MarketExperiment{}, err
	}
	if trainDigest != ds.ScenarioSHA256 {
		return MarketExperiment{}, fmt.Errorf("training scenario digest mismatch")
	}
	count := cfg.Requests * 3 / 5
	market, err := fitMarket(train[:count])
	if err != nil {
		return MarketExperiment{}, err
	}
	validCfg := cfg
	validCfg.Seed = validationSeed
	validation, _, validDigest, err := scenarioForConfig(validCfg)
	if err != nil {
		return MarketExperiment{}, err
	}
	if validDigest == trainDigest {
		return MarketExperiment{}, fmt.Errorf("validation scenario is not distinct")
	}
	r := MarketExperiment{Version: MarketExperimentVersion, TrainingConfig: trainCfg,
		Training:   ExperimentSource{Seed: cfg.Seed, ScenarioSHA256: trainDigest, Split: "train", Rows: count},
		Validation: ExperimentSource{Seed: validationSeed, ScenarioSHA256: validDigest, Split: "all", Rows: cfg.Requests}, Model: model, Market: market}
	for _, q := range marketQuantiles {
		result, err := evaluateMarket(validCfg, validation, model, market, q)
		if err != nil {
			return MarketExperiment{}, err
		}
		r.ValidationCandidates = append(r.ValidationCandidates, MarketValidationCandidate{Quantile: q, Summary: result.Summary})
	}
	r.SelectedQuantile = chooseMarketQuantile(r.ValidationCandidates)
	evalCfg := cfg
	evalCfg.Seed = evaluationSeed
	holdout, _, digest, err := scenarioForConfig(evalCfg)
	if err != nil {
		return MarketExperiment{}, err
	}
	if digest == trainDigest || digest == validDigest {
		return MarketExperiment{}, fmt.Errorf("evaluation scenario is not distinct")
	}
	r.Config = evalCfg
	r.Evaluation = ExperimentSource{Seed: evaluationSeed, ScenarioSHA256: digest, Split: "all", Rows: cfg.Requests}
	fixed, err := evaluate(evalCfg, Fixed, holdout)
	if err != nil {
		return MarketExperiment{}, err
	}
	paced, err := evaluateModel(evalCfg, PacedValue, holdout, model, true)
	if err != nil {
		return MarketExperiment{}, err
	}
	selected, err := evaluateMarket(evalCfg, holdout, model, market, r.SelectedQuantile)
	if err != nil {
		return MarketExperiment{}, err
	}
	r.Results = []MarketPolicyResult{policySummary(evalCfg, fixed), policySummary(evalCfg, paced), policySummary(evalCfg, selected)}
	r.SpendComparison = compareSpend(paced.Summary, selected.Summary)
	return r, nil
}
