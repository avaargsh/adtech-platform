package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	BudgetCensoredMarketVersion          = "censored-market-scale/v1"
	BudgetCensoredMarketPaced   Strategy = "budget-censored-market-paced-v1"
	censoredMinBids                      = 50
	censoredMinMeanGain                  = 0.02 // nats per eligible bid
	censoredNearOptimal                  = 0.005
	censoredProbabilityMin               = 0.01
)

// A deliberately limited, identifiable-up-to-support parametric family.
// Frozen training curves still require synthetic full-information training;
// only online observations are censored. No free-form CDF extrapolation.
var censoredScales = [...]int64{5000, 7500, 10000, 12500, 15000, 17500, 20000, 22500, 25000}

type CensoredMarketConfig struct {
	WindowRequests         int     `json:"window_requests"`
	UpdateIntervalRequests int     `json:"update_interval_requests"`
	ObservationDelay       int     `json:"observation_delay_requests"`
	MinEligibleBids        int     `json:"min_eligible_bids"`
	ScaleGridBPS           []int64 `json:"scale_grid_bps"`
	MinMeanLogLossGain     float64 `json:"min_mean_log_loss_gain"`
	NearOptimalMeanLoss    float64 `json:"near_optimal_mean_loss"`
	ProbabilityClamp       float64 `json:"probability_clamp"`
}

type CensoredScaleScore struct {
	ScaleBPS    int64   `json:"scale_bps"`
	MeanLogLoss float64 `json:"mean_log_loss"`
}

type CensoredMarketCheckpoint struct {
	CompletedRequests       int                  `json:"completed_requests"`
	ObservedThroughRequests int                  `json:"observed_through_requests"`
	WindowStart             int                  `json:"window_start_inclusive"`
	EligibleBids            int                  `json:"eligible_bids"`
	Wins                    int                  `json:"wins"`
	SelectedScaleBPS        int64                `json:"selected_scale_bps"`
	NearOptimalMinScaleBPS  int64                `json:"near_optimal_min_scale_bps,omitempty"`
	NearOptimalMaxScaleBPS  int64                `json:"near_optimal_max_scale_bps,omitempty"`
	Scores                  []CensoredScaleScore `json:"scores,omitempty"`
	ActiveMarketSHA256      string               `json:"active_market_sha256"`
}

type BudgetCensoredMarketReport struct {
	Version                     string                     `json:"version"`
	ObservationSource           string                     `json:"observation_source"`
	TrainingSource              string                     `json:"training_source"`
	Config                      CensoredMarketConfig       `json:"config"`
	Adaptive                    BudgetFeedbackResult       `json:"adaptive"`
	VsFrozen                    SpendComparison            `json:"vs_frozen"`
	VsFullInformation           SpendComparison            `json:"vs_full_information"`
	Recovers99PercentAttainment bool                       `json:"recovers_99_percent_attainment"`
	Trace                       []CensoredMarketCheckpoint `json:"trace"`
}

type censoredMarket struct {
	config  CensoredMarketConfig
	curves  [][]ConditionalMarketGroup
	digests []string
	active  int
	history []bidOutcomeObservation
	trace   []CensoredMarketCheckpoint
}

func newCensoredMarket(frozen []ConditionalMarketGroup, delay int) (*censoredMarket, error) {
	if delay < 0 || delay > MaxRequests || len(frozen) != len(placements)*len(devices)*len(floorBandStarts) {
		return nil, fmt.Errorf("invalid censored market configuration")
	}
	m := &censoredMarket{config: CensoredMarketConfig{
		WindowRequests: marketDriftWindow, UpdateIntervalRequests: marketDriftInterval,
		ObservationDelay: delay, MinEligibleBids: censoredMinBids,
		ScaleGridBPS: append([]int64(nil), censoredScales[:]...), MinMeanLogLossGain: censoredMinMeanGain,
		NearOptimalMeanLoss: censoredNearOptimal, ProbabilityClamp: censoredProbabilityMin,
	}}
	for i, scale := range m.config.ScaleGridBPS {
		groups := append([]ConditionalMarketGroup(nil), frozen...)
		for j, g := range groups {
			// Reuse validation of the existing curve contract, even for
			// inactive groups. Preserve exact frozen points at scale 1x.
			if _, err := chooseWeightedSurplusBidAtFloor(0, g.MarketGroup, 0, probabilityScale); err != nil {
				return nil, err
			}
			groups[j].Points = append([]MarketPoint(nil), g.Points...)
			if scale != probabilityScale {
				for k, p := range g.Points {
					price := int64(p.Price) * scale / probabilityScale
					groups[j].Points[k].Price = auction.Price(min(MaxConversionValueNano, max(1, int64(g.FloorMin), price)))
				}
			}
		}
		raw, err := json.Marshal(groups)
		if err != nil {
			return nil, err
		}
		h := sha256.Sum256(raw)
		m.curves = append(m.curves, groups)
		m.digests = append(m.digests, hex.EncodeToString(h[:]))
		if scale == probabilityScale {
			m.active = i
		}
	}
	return m, nil
}

// Interpolate the sampled empirical CDF. At a repeated support price
// use its rightmost CDF value. The likelihood clamp avoids infinities;
// it does not turn a loss into an observed market threshold.
func censoredWinProbability(group MarketGroup, bid auction.Price) float64 {
	lastPrice, lastWins := auction.Price(0), 0
	for _, p := range group.Points {
		if p.Price > bid {
			// Below the first support point the sampled lower tail is
			// unidentified; use the zero endpoint, not a fabricated price.
			if lastPrice == 0 {
				return censoredProbabilityMin
			}
			t := float64(bid-lastPrice) / float64(p.Price-lastPrice)
			prob := (float64(lastWins) + t*float64(p.Wins-lastWins)) / float64(group.Observations)
			return min(1-censoredProbabilityMin, max(censoredProbabilityMin, prob))
		}
		lastPrice, lastWins = p.Price, p.Wins
	}
	return min(1-censoredProbabilityMin, max(censoredProbabilityMin, float64(lastWins)/float64(group.Observations)))
}

func (m *censoredMarket) observe(o bidOutcomeObservation) error {
	if o.Context.group() < 0 || floorBand(o.FloorMicroCPM) < 0 ||
		o.EligibleBidMicroCPM < 0 || int64(o.EligibleBidMicroCPM) > MaxConversionValueNano ||
		(o.EligibleBidMicroCPM == 0 && o.Won) ||
		(o.EligibleBidMicroCPM > 0 && o.EligibleBidMicroCPM < o.FloorMicroCPM) {
		return fmt.Errorf("invalid censored bid observation")
	}
	m.history = append(m.history, o)
	return nil
}

func (m *censoredMarket) marketFor(input Traffic, prior int64) (MarketGroup, error) {
	if prior != int64(len(m.history)) {
		return MarketGroup{}, fmt.Errorf("censored observation prefix mismatch")
	}
	through := max(0, int(prior)-m.config.ObservationDelay)
	if through >= m.config.WindowRequests && int(prior)%m.config.UpdateIntervalRequests == 0 {
		if err := m.refresh(int(prior), through); err != nil {
			return MarketGroup{}, err
		}
	}
	return conditionalMarketGroup(m.curves[m.active], input)
}

func (m *censoredMarket) refresh(prior, through int) error {
	start := through - m.config.WindowRequests
	cp := CensoredMarketCheckpoint{CompletedRequests: prior, ObservedThroughRequests: through, WindowStart: start}
	losses := make([]float64, len(m.curves))
	base := 0
	for i, scale := range m.config.ScaleGridBPS {
		if scale == probabilityScale {
			base = i
		}
	}
	for _, o := range m.history[start:through] {
		// Budget/pacing refusals, no-bids and below-floor offers are not
		// observations of P(win | eligible bid).
		if o.EligibleBidMicroCPM == 0 {
			continue
		}
		cp.EligibleBids++
		if o.Won {
			cp.Wins++
		}
		input := Traffic{Context: &o.Context, FloorMicroCPM: o.FloorMicroCPM}
		for i, curve := range m.curves {
			g, err := conditionalMarketGroup(curve, input)
			if err != nil {
				return err
			}
			p := censoredWinProbability(g, o.EligibleBidMicroCPM)
			if o.Won {
				losses[i] -= math.Log(p)
			} else {
				losses[i] -= math.Log1p(-p)
			}
		}
	}
	m.active = base // explicit fallback on sparse or weak evidence
	if cp.EligibleBids >= m.config.MinEligibleBids {
		bestLoss := math.Inf(1)
		for i := range losses {
			losses[i] /= float64(cp.EligibleBids)
			bestLoss = min(bestLoss, losses[i])
			cp.Scores = append(cp.Scores, CensoredScaleScore{ScaleBPS: m.config.ScaleGridBPS[i], MeanLogLoss: losses[i]})
		}
		// Near-optimal region is a likelihood sensitivity diagnostic,
		// not a confidence interval. Prefer the scale closest to frozen
		// support if bid coverage cannot distinguish candidates.
		selected := -1
		distance := func(i int) int64 {
			s := m.config.ScaleGridBPS[i]
			return max(s-probabilityScale, probabilityScale-s)
		}
		for i, loss := range losses {
			if loss > bestLoss+m.config.NearOptimalMeanLoss {
				continue
			}
			scale := m.config.ScaleGridBPS[i]
			if cp.NearOptimalMinScaleBPS == 0 {
				cp.NearOptimalMinScaleBPS = scale
			}
			cp.NearOptimalMaxScaleBPS = scale
			if selected == -1 || distance(i) < distance(selected) {
				selected = i
			}
		}
		if selected >= 0 && losses[base]-losses[selected] >= m.config.MinMeanLogLossGain {
			m.active = selected
		}
	}
	cp.SelectedScaleBPS = m.config.ScaleGridBPS[m.active]
	cp.ActiveMarketSHA256 = m.digests[m.active]
	m.trace = append(m.trace, cp)
	return nil
}

func summarizeCensoredMarket(cfg Config, scenario []fixture, values []auction.Price, frozen []ConditionalMarketGroup, base int64, bounded BudgetStableConfig, delay int, reference, fullInfo BudgetFeedbackResult) (*BudgetCensoredMarketReport, error) {
	if err := bounded.validate(); err != nil {
		return nil, err
	}
	m, err := newCensoredMarket(frozen, delay)
	if err != nil {
		return nil, err
	}
	current := base
	lag := laggedPrefix{delay: delay, prefixes: make([]int64, 0, len(scenario)+1)}
	adaptive, err := summarizeFeedbackWithObservation(cfg, scenario, values, base, BudgetCensoredMarketPaced, func(prior, _, actual int64) int64 {
		observed := lag.observe(prior, actual)
		target := prefixBudget(cfg.BudgetNano, max(0, int(prior)-delay), cfg.Requests)
		current = stableWeight(base, bounded, prior, target, observed, current)
		return current
	}, m.marketFor, auctionObservationHooks{bidOutcome: m.observe})
	if err != nil {
		return nil, err
	}
	got := adaptive.Result.Summary
	return &BudgetCensoredMarketReport{
		Version: BudgetCensoredMarketVersion, ObservationSource: "eligible-own-bid-and-win-loss-only",
		TrainingSource: "frozen-full-information-synthetic-training-curves", Config: m.config, Adaptive: adaptive,
		VsFrozen:                    compareSpendAgainst(reference.Result.Strategy, reference.Result.Summary, got),
		VsFullInformation:           compareSpendAgainst(fullInfo.Result.Strategy, fullInfo.Result.Summary, got),
		Recovers99PercentAttainment: !reference.Attained99Percent && adaptive.Attained99Percent,
		Trace:                       m.trace,
	}, nil
}
