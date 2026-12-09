package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BudgetMarketDriftVersion           = "completed-market-drift/v1"
	BudgetMarketAdaptivePaced Strategy = "budget-market-adaptive-paced-v1"

	marketDriftWindow   = 1000
	marketDriftInterval = 250
	marketDriftMinGroup = 20
	marketDriftBandBPS  = 2000
)

type MarketDriftConfig struct {
	WindowRequests         int   `json:"window_requests"`
	UpdateIntervalRequests int   `json:"update_interval_requests"`
	MinGroupObservations   int   `json:"min_group_observations"`
	MedianBandBPS          int64 `json:"median_band_bps"`
	ObservationDelay       int   `json:"observation_delay_requests"`
}

type MarketDriftGroupEvidence struct {
	GroupIndex           int           `json:"group_index"`
	Observations         int           `json:"observations"`
	FrozenMedianMicroCPM auction.Price `json:"frozen_median_micro_cpm"`
	RecentMedianMicroCPM auction.Price `json:"recent_median_micro_cpm,omitempty"`
	Adapted              bool          `json:"adapted"`
}

type MarketDriftCheckpoint struct {
	CompletedRequests       int                        `json:"completed_requests"`
	ObservedThroughRequests int                        `json:"observed_through_requests"`
	WindowStart             int                        `json:"window_start_inclusive"`
	ActiveMarketSHA256      string                     `json:"active_market_sha256"`
	Groups                  []MarketDriftGroupEvidence `json:"groups"`
}

type BudgetMarketDriftReport struct {
	Version                     string                  `json:"version"`
	ObservationSource           string                  `json:"observation_source"`
	Config                      MarketDriftConfig       `json:"config"`
	Adaptive                    BudgetFeedbackResult    `json:"adaptive"`
	FrozenReference             Strategy                `json:"frozen_reference"`
	AdaptiveVsFrozen            SpendComparison         `json:"adaptive_vs_frozen"`
	FrozenAttained99Percent     bool                    `json:"frozen_attained_99_percent"`
	Recovers99PercentAttainment bool                    `json:"recovers_99_percent_attainment"`
	Retains95PercentConversions bool                    `json:"retains_95_percent_conversions_at_matched_spend"`
	Trace                       []MarketDriftCheckpoint `json:"trace"`
}

type completedMarketObservation struct {
	group int
	price auction.Price
}

// Full-information synthetic exchange feed: even losing/no-bid auctions
// supply the competitor threshold AFTER clearing. An external DSP generally
// cannot observe this. Do not interpret the experiment as a deployable DSP
// feedback contract. No current bid, future fixture or response label enters
// this observer.
type completedMarket struct {
	frozen, active []ConditionalMarketGroup
	config         MarketDriftConfig
	history        []completedMarketObservation
	trace          []MarketDriftCheckpoint
}

func newCompletedMarket(frozen []ConditionalMarketGroup, delay int) (*completedMarket, error) {
	if delay < 0 || delay > MaxRequests || len(frozen) != len(placements)*len(devices)*len(floorBandStarts) {
		return nil, fmt.Errorf("invalid market drift configuration")
	}
	m := &completedMarket{
		frozen: append([]ConditionalMarketGroup(nil), frozen...),
		active: append([]ConditionalMarketGroup(nil), frozen...),
		config: MarketDriftConfig{WindowRequests: marketDriftWindow, UpdateIntervalRequests: marketDriftInterval,
			MinGroupObservations: marketDriftMinGroup, MedianBandBPS: marketDriftBandBPS, ObservationDelay: delay},
	}
	// Frozen point slices are read-only in the simulator; each replacement
	// curve below allocates fresh points and never mutates shared training data.
	for _, g := range frozen {
		if _, err := marketMedian(g.MarketGroup); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func marketMedian(g MarketGroup) (auction.Price, error) {
	for _, p := range g.Points {
		if p.Quantile == 50 && p.Price > 0 && int64(p.Price) <= MaxConversionValueNano {
			return p.Price, nil
		}
	}
	return 0, fmt.Errorf("invalid market median")
}

func (m *completedMarket) observe(t Traffic) error {
	band := floorBand(t.FloorMicroCPM)
	if t.Context == nil || t.Context.group() < 0 || band < 0 {
		return fmt.Errorf("invalid completed market context")
	}
	price, err := winningThreshold(t)
	if err != nil {
		return err
	}
	if int64(price) > MaxConversionValueNano {
		return fmt.Errorf("completed threshold exceeds synthetic price ceiling")
	}
	m.history = append(m.history, completedMarketObservation{group: t.Context.group()*len(floorBandStarts) + band, price: price})
	return nil
}

// Called before the next proposal. All observations come from the evaluator's
// post-clear callback; the delay masks even completed but not yet reported
// requests. Refresh only after a full trailing window is visible.
func (m *completedMarket) marketFor(input Traffic, prior int64) (MarketGroup, error) {
	if prior != int64(len(m.history)) {
		return MarketGroup{}, fmt.Errorf("market observation prefix mismatch")
	}
	through := max(0, int(prior)-m.config.ObservationDelay)
	if through >= m.config.WindowRequests && int(prior)%m.config.UpdateIntervalRequests == 0 {
		if err := m.refresh(int(prior), through); err != nil {
			return MarketGroup{}, err
		}
	}
	return conditionalMarketGroup(m.active, input)
}

func (m *completedMarket) refresh(prior, through int) error {
	start := through - m.config.WindowRequests
	prices := make([][]auction.Price, len(m.frozen))
	for _, o := range m.history[start:through] {
		prices[o.group] = append(prices[o.group], o.price)
	}
	cp := MarketDriftCheckpoint{CompletedRequests: prior, ObservedThroughRequests: through, WindowStart: start}
	for i, samples := range prices {
		frozen := m.frozen[i]
		baseline, err := marketMedian(frozen.MarketGroup)
		if err != nil {
			return err
		}
		ev := MarketDriftGroupEvidence{GroupIndex: i, Observations: len(samples), FrozenMedianMicroCPM: baseline}
		// Insufficient support or a return to the training median band
		// restores the frozen curve, not a stale adapted curve.
		m.active[i] = frozen
		if len(samples) >= m.config.MinGroupObservations {
			points := empiricalMarketPoints(samples, conditionalQuantiles[:])
			recent, err := marketMedian(MarketGroup{Points: points})
			if err != nil {
				return err
			}
			ev.RecentMedianMicroCPM = recent
			delta := max(int64(recent-baseline), int64(baseline-recent))
			if delta*probabilityScale > int64(baseline)*m.config.MedianBandBPS {
				m.active[i].Observations = len(samples)
				m.active[i].Points = points
				ev.Adapted = true
			}
		}
		cp.Groups = append(cp.Groups, ev)
	}
	raw, err := json.Marshal(m.active)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	cp.ActiveMarketSHA256 = hex.EncodeToString(digest[:])
	m.trace = append(m.trace, cp)
	return nil
}

func summarizeAdaptiveMarket(cfg Config, scenario []fixture, values []auction.Price, frozen []ConditionalMarketGroup, base int64, bounded BudgetStableConfig, delay int, reference BudgetFeedbackResult) (*BudgetMarketDriftReport, error) {
	if err := bounded.validate(); err != nil {
		return nil, err
	}
	m, err := newCompletedMarket(frozen, delay)
	if err != nil {
		return nil, err
	}
	current := base
	lag := laggedPrefix{delay: delay, prefixes: make([]int64, 0, len(scenario)+1)}
	adaptive, err := summarizeFeedbackWithObservation(cfg, scenario, values, base, BudgetMarketAdaptivePaced,
		func(prior, _, actual int64) int64 {
			observed := lag.observe(prior, actual)
			target := prefixBudget(cfg.BudgetNano, max(0, int(prior)-delay), cfg.Requests)
			current = stableWeight(base, bounded, prior, target, observed, current)
			return current
		}, m.marketFor, auctionObservationHooks{exchangeMarket: m.observe})
	if err != nil {
		return nil, err
	}
	ref, got := reference.Result.Summary, adaptive.Result.Summary
	comp := compareSpendAgainst(reference.Result.Strategy, ref, got)
	return &BudgetMarketDriftReport{
		Version: BudgetMarketDriftVersion, ObservationSource: "synthetic-exchange-completed-competitor-threshold",
		Config: m.config, Adaptive: adaptive, FrozenReference: reference.Result.Strategy,
		AdaptiveVsFrozen: comp, FrozenAttained99Percent: reference.Attained99Percent,
		Recovers99PercentAttainment: !reference.Attained99Percent && adaptive.Attained99Percent,
		Retains95PercentConversions: comp.Comparable && got.Conversions >= ref.Conversions-ref.Conversions/20,
		Trace:                       m.trace,
	}, nil
}
