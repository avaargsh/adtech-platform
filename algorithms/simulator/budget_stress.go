package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const BudgetStressVersion = "budget-stress/v1"

// StressSpec changes only held-out fixtures or the controller's measurement
// input. The linear per-request cap is never changed. Shock indices use
// zero-based [start,end) positions after any traffic reordering.
type StressSpec struct {
	Name                  string `json:"name"`
	MarketMultiplierBPS   int64  `json:"market_multiplier_bps"`
	MarketShockStart      int    `json:"market_shock_start"`
	MarketShockEnd        int    `json:"market_shock_end_exclusive"`
	VideoLast             bool   `json:"video_last"`
	FeedbackDelayRequests int    `json:"feedback_delay_requests"`
}

// Fixed stress suite, not tuned on evaluation outcomes. Request count is
// held constant; a video block is a composition/order shift, not QPS.
func budgetStressSpecs(n int) []StressSpec {
	return []StressSpec{
		{Name: "market-price-up-late", MarketMultiplierBPS: 20000, MarketShockStart: n / 2, MarketShockEnd: n},
		{Name: "market-price-up-early", MarketMultiplierBPS: 20000, MarketShockEnd: n / 2},
		{Name: "video-concentrated-late", MarketMultiplierBPS: 10000, VideoLast: true},
		{Name: "feedback-delay-100", MarketMultiplierBPS: 10000, FeedbackDelayRequests: 100},
		{Name: "combined-late-price-and-delay", MarketMultiplierBPS: 20000, MarketShockStart: n / 2, MarketShockEnd: n, FeedbackDelayRequests: 100},
	}
}

// StressObservationCheckpoint aligns with the actual-spend checkpoints in
// Feedback.Trace. ObservedThroughRequests identifies the precise prefix seen.
type StressObservationCheckpoint struct {
	CompletedRequests       int   `json:"completed_requests"`
	ObservedThroughRequests int   `json:"observed_through_requests"`
	ObservedSpendNano       int64 `json:"observed_spend_nano"`
	ObservedTargetNano      int64 `json:"observed_target_nano"`
}

type StressFeedbackResult struct {
	Feedback                    BudgetFeedbackResult          `json:"feedback"`
	MaxUnobservedSpendNano      int64                         `json:"max_unobserved_spend_nano"`
	TerminalUnobservedSpendNano int64                         `json:"terminal_unobserved_spend_nano"`
	ObservationTrace            []StressObservationCheckpoint `json:"observation_trace"`
}

type BudgetStressCase struct {
	Spec                  StressSpec                  `json:"spec"`
	ScenarioSHA256        string                      `json:"scenario_sha256"`
	Fixed                 SurplusPolicyResult         `json:"fixed"`
	Proportional          StressFeedbackResult        `json:"proportional"`
	Bounded               StressFeedbackResult        `json:"bounded"`
	BoundedVsProportional SpendComparison             `json:"bounded_vs_proportional"`
	BoundedVsFixed        SpendComparison             `json:"bounded_vs_fixed"`
	Assessment            BudgetStabilityAssessment   `json:"assessment"`
	DelayCompensation     *BudgetDelayCompensation    `json:"delay_compensation,omitempty"`
	MarketDrift           *BudgetMarketDriftReport    `json:"market_drift,omitempty"`
	CensoredMarket        *BudgetCensoredMarketReport `json:"censored_market,omitempty"`
}

type BudgetStressReport struct {
	Version                string             `json:"version"`
	BaselineScenarioSHA256 string             `json:"baseline_scenario_sha256"`
	FrozenAnchorBPS        int64              `json:"frozen_anchor_bps"`
	FrozenProportionalGain int64              `json:"frozen_proportional_gain"`
	FrozenBoundedConfig    BudgetStableConfig `json:"frozen_bounded_config"`
	Cases                  []BudgetStressCase `json:"cases"`
}

// Copy fixtures and their already-scored values together; latent outcomes
// travel with their original request. No new responses are sampled and no
// scorer is called with post-auction evidence.
func applyBudgetStress(scenario []fixture, values []auction.Price, spec StressSpec) ([]fixture, []auction.Price, string, error) {
	n := len(scenario)
	if n == 0 || n != len(values) || spec.MarketMultiplierBPS < probabilityScale || spec.MarketMultiplierBPS > 2*probabilityScale ||
		spec.MarketShockStart < 0 || spec.MarketShockEnd < spec.MarketShockStart || spec.MarketShockEnd > n ||
		spec.FeedbackDelayRequests < 0 || spec.FeedbackDelayRequests > MaxRequests {
		return nil, nil, "", fmt.Errorf("invalid stress specification")
	}
	order := make([]int, n)
	for i, f := range scenario {
		if f.Traffic.Context == nil || f.Traffic.Context.group() < 0 {
			return nil, nil, "", fmt.Errorf("invalid stress context")
		}
		order[i] = i
	}
	if spec.VideoLast {
		sort.SliceStable(order, func(i, j int) bool {
			return scenario[order[i]].Traffic.Context.Placement != "video" && scenario[order[j]].Traffic.Context.Placement == "video"
		})
	}
	out := make([]fixture, n)
	scored := make([]auction.Price, n)
	for i, index := range order {
		f := scenario[index]
		context := *f.Traffic.Context
		f.Traffic.Context = &context
		f.Traffic.Market = append([]MarketBid(nil), f.Traffic.Market...)
		if i >= spec.MarketShockStart && i < spec.MarketShockEnd {
			for j, bid := range f.Traffic.Market {
				if bid.MicroCPM <= 0 || int64(bid.MicroCPM) > MaxConversionValueNano/2 {
					return nil, nil, "", fmt.Errorf("invalid synthetic competitor price")
				}
				f.Traffic.Market[j].MicroCPM = auction.Price(int64(bid.MicroCPM) * spec.MarketMultiplierBPS / probabilityScale)
			}
		}
		out[i], scored[i] = f, values[index]
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, nil, "", err
	}
	sum := sha256.Sum256(raw)
	return out, scored, hex.EncodeToString(sum[:]), nil
}

// laggedPrefix models an observation delay only. Each callback records
// the actual settled prefix; the controller sees the prefix from D
// completed requests ago. The canonical admission gate sees actual spend.
type laggedPrefix struct {
	delay    int
	prefixes []int64
	maxGap   int64
}

func (l *laggedPrefix) observe(prior, actual int64) int64 {
	l.prefixes = append(l.prefixes, actual)
	observed := l.prefixes[max(0, int(prior)-l.delay)]
	l.maxGap = max(l.maxGap, actual-observed)
	return observed
}

func summarizeStressFeedback(cfg Config, scenario []fixture, values []auction.Price, market []ConditionalMarketGroup, base int64, delay int, strategy Strategy, control func(int64, int64, int64) int64) (StressFeedbackResult, error) {
	if delay < 0 || delay > MaxRequests || control == nil {
		return StressFeedbackResult{}, fmt.Errorf("invalid stress feedback")
	}
	lag := laggedPrefix{delay: delay, prefixes: make([]int64, 0, len(scenario)+1)}
	result, err := summarizeBudgetFeedbackPolicy(cfg, scenario, market, values, base, strategy, func(prior, target, spent int64) int64 {
		return control(prior, target, lag.observe(prior, spent))
	})
	if err != nil {
		return StressFeedbackResult{}, err
	}
	// Before any final measurement drain, the last D requests can still
	// be unobserved. Actual settlement and budget conservation are intact.
	actual := result.Result.Summary.SpendNano
	observed := lag.observe(int64(len(scenario)), actual)
	out := StressFeedbackResult{Feedback: result, MaxUnobservedSpendNano: lag.maxGap, TerminalUnobservedSpendNano: actual - observed}
	for _, checkpoint := range result.Trace {
		through := max(0, checkpoint.CompletedRequests-delay)
		out.ObservationTrace = append(out.ObservationTrace, StressObservationCheckpoint{
			CompletedRequests: checkpoint.CompletedRequests, ObservedThroughRequests: through, ObservedSpendNano: lag.prefixes[through],
			ObservedTargetNano: prefixBudget(cfg.BudgetNano, through, cfg.Requests),
		})
	}
	return out, nil
}

func summarizeBudgetStress(cfg Config, scenario []fixture, values []auction.Price, frozen BudgetWeightedExperiment) (*BudgetStressReport, error) {
	if frozen.Feedback == nil || frozen.Stability == nil || len(scenario) != cfg.Requests {
		return nil, fmt.Errorf("stress requires frozen feedback policies")
	}
	base, gain, bounded := frozen.SelectedCostWeightBPS, frozen.Feedback.SelectedGain, frozen.Stability.SelectedConfig
	if err := bounded.validate(); err != nil {
		return nil, err
	}
	out := &BudgetStressReport{Version: BudgetStressVersion, BaselineScenarioSHA256: frozen.Evaluation.ScenarioSHA256, FrozenAnchorBPS: base, FrozenProportionalGain: gain, FrozenBoundedConfig: bounded}
	for _, spec := range budgetStressSpecs(cfg.Requests) {
		traffic, scores, digest, err := applyBudgetStress(scenario, values, spec)
		if err != nil {
			return nil, err
		}
		c := BudgetStressCase{Spec: spec, ScenarioSHA256: digest}
		c.Fixed, err = summarizeBudgetWeighted(cfg, traffic, frozen.Market, scores, base)
		if err != nil {
			return nil, err
		}
		c.Proportional, err = summarizeStressFeedback(cfg, traffic, scores, frozen.Market, base, spec.FeedbackDelayRequests, BudgetFeedbackPaced, func(_, target, observed int64) int64 {
			return feedbackWeight(base, gain, target, observed)
		})
		if err != nil {
			return nil, err
		}
		current := base
		c.Bounded, err = summarizeStressFeedback(cfg, traffic, scores, frozen.Market, base, spec.FeedbackDelayRequests, BudgetStableFeedbackPaced, func(prior, target, observed int64) int64 {
			current = stableWeight(base, bounded, prior, target, observed, current)
			return current
		})
		if err != nil {
			return nil, err
		}
		ref, stable := c.Proportional.Feedback, c.Bounded.Feedback
		c.BoundedVsProportional = compareSpendAgainst(BudgetFeedbackPaced, ref.Result.Summary, stable.Result.Summary)
		c.BoundedVsFixed = compareSpendAgainst(BudgetWeightedPaced, c.Fixed.Summary, stable.Result.Summary)
		c.Assessment = assessStableFeedback(ref, stable)
		if spec.FeedbackDelayRequests > 0 {
			c.DelayCompensation, err = evaluateDelayCompensation(cfg, traffic, scores, frozen.Market, base, spec.FeedbackDelayRequests, bounded, c.Bounded)
			if err != nil {
				return nil, err
			}
		}
		// Isolate the market change: for delayed cases use the timestamp-
		// aligned controller, not the raw delayed reference.
		marketReference := c.Bounded.Feedback
		if c.DelayCompensation != nil {
			marketReference = c.DelayCompensation.Aligned.Feedback
		}
		c.MarketDrift, err = summarizeAdaptiveMarket(cfg, traffic, scores, frozen.Market, base, bounded, spec.FeedbackDelayRequests, marketReference)
		if err != nil {
			return nil, err
		}
		c.CensoredMarket, err = summarizeCensoredMarket(cfg, traffic, scores, frozen.Market, base, bounded, spec.FeedbackDelayRequests, marketReference, c.MarketDrift.Adaptive)
		if err != nil {
			return nil, err
		}
		out.Cases = append(out.Cases, c)
	}
	return out, nil
}
