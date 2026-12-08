package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BudgetAblationVersion            = "budget-ablation/v1"
	FineContextSurplusPaced Strategy = "fine-context-surplus-paced-v1"
	ConditionalSurplusPaced Strategy = "conditional-surplus-paced-v1"
)

type BudgetAblationConfig struct {
	MarketSHA256  string `json:"market_sha256"`
	Groups        int    `json:"market_groups"`
	Quantiles     int    `json:"quantiles_per_group"`
	CostWeightBPS int64  `json:"cost_weight_bps"`
	FeedbackGain  int64  `json:"feedback_gain"`
}

type BudgetAblationMetrics struct {
	UtilizationBPS int64    `json:"budget_utilization_bps"`
	CPANano        *float64 `json:"cpa_nano"`
	ROAS           *float64 `json:"roas"`
}

type BudgetAblationStage struct {
	Config  BudgetAblationConfig  `json:"config"`
	Result  SurplusPolicyResult   `json:"result"`
	Metrics BudgetAblationMetrics `json:"metrics"`
}

type BudgetAblationReport struct {
	Version             string                `json:"version"`
	Stages              []BudgetAblationStage `json:"stages"`
	AdjacentComparisons []SpendComparison     `json:"adjacent_comparisons"`
}

type budgetAblationMarkets struct {
	coarseSHA, fineSHA string
	fine               []MarketGroup
}

func ablationDigest(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// Fit exactly the same historical context groups at two grid resolutions
// before touching the evaluation seed. The conditional market is already
// frozen by the parent experiment and uses the same 20-quantile grid.
func fitBudgetAblationMarkets(train []fixture) (budgetAblationMarkets, error) {
	coarse, err := fitMarket(train)
	if err != nil {
		return budgetAblationMarkets{}, err
	}
	fine, err := fitMarketWithQuantiles(train, conditionalQuantiles[:])
	if err != nil {
		return budgetAblationMarkets{}, err
	}
	c, ferr := ablationDigest(coarse)
	if ferr != nil {
		return budgetAblationMarkets{}, ferr
	}
	f, ferr := ablationDigest(fine)
	if ferr != nil {
		return budgetAblationMarkets{}, ferr
	}
	return budgetAblationMarkets{coarseSHA: c, fineSHA: f, fine: fine}, nil
}

func ablationMetrics(s Summary, budget int64) BudgetAblationMetrics {
	m := BudgetAblationMetrics{UtilizationBPS: feedbackRatioBPS(s.SpendNano, budget)}
	if s.Conversions > 0 {
		v := float64(s.SpendNano) / float64(s.Conversions)
		m.CPANano = &v
	}
	if s.SpendNano > 0 {
		v := float64(s.ValueNano) / float64(s.SpendNano)
		m.ROAS = &v
	}
	return m
}

func summarizeFineContext(cfg Config, scenario []fixture, market []MarketGroup, values []auction.Price) (SurplusPolicyResult, error) {
	if len(scenario) != len(values) {
		return SurplusPolicyResult{}, fmt.Errorf("ablation request/value mismatch")
	}
	return summarizeSurplusPolicyWithSpend(cfg, scenario, FineContextSurplusPaced, func(input Traffic, prior, _ int64) (SurplusBid, error) {
		g, err := marketGroupForContext(market, input.Context)
		if err != nil {
			return SurplusBid{}, err
		}
		return chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, probabilityScale)
	})
}

// Every adjacent stage changes only one policy factor. Reuse the existing
// scored, selected fixed and feedback results instead of recomputing them.
func summarizeBudgetAblation(cfg Config, scenario []fixture, values []auction.Price, market budgetAblationMarkets, d BudgetWeightedExperiment) (*BudgetAblationReport, error) {
	coarseSHA, err := ablationDigest(d.Baselines.Base.Market)
	if err != nil || coarseSHA != market.coarseSHA {
		return nil, fmt.Errorf("ablation coarse market provenance mismatch")
	}
	fine, err := summarizeFineContext(cfg, scenario, market.fine, values)
	if err != nil {
		return nil, err
	}
	conditional, err := summarizeBudgetWeighted(cfg, scenario, d.Market, values, probabilityScale)
	if err != nil {
		return nil, err
	}
	conditional.Strategy = ConditionalSurplusPaced
	out := &BudgetAblationReport{Version: BudgetAblationVersion}
	add := func(config BudgetAblationConfig, result SurplusPolicyResult) {
		out.Stages = append(out.Stages, BudgetAblationStage{Config: config, Result: result, Metrics: ablationMetrics(result.Summary, cfg.BudgetNano)})
	}
	groupCount := len(market.fine)
	add(BudgetAblationConfig{MarketSHA256: market.coarseSHA, Groups: groupCount, Quantiles: len(marketQuantiles), CostWeightBPS: probabilityScale}, d.Baselines.Evaluation)
	add(BudgetAblationConfig{MarketSHA256: market.fineSHA, Groups: groupCount, Quantiles: len(conditionalQuantiles), CostWeightBPS: probabilityScale}, fine)
	c := BudgetAblationConfig{MarketSHA256: d.MarketSHA256, Groups: len(d.Market), Quantiles: len(conditionalQuantiles), CostWeightBPS: probabilityScale}
	add(c, conditional)
	c.CostWeightBPS = d.SelectedCostWeightBPS
	add(c, d.SelectedEvaluation)
	c.FeedbackGain = d.Feedback.SelectedGain
	add(c, d.Feedback.Evaluation.Result)
	for i := 1; i < len(out.Stages); i++ {
		a, b := out.Stages[i-1].Result, out.Stages[i].Result
		out.AdjacentComparisons = append(out.AdjacentComparisons, compareSpendAgainst(a.Strategy, a.Summary, b.Summary))
	}
	return out, nil
}
