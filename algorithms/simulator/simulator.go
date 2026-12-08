// Package simulator is a disposable, offline, synthetic RTB experiment harness.
// It has no database, external DSP, delivery or financial authority.
package simulator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const (
	Version                      = "rtb-sim/v1"
	ContextVersion               = "rtb-sim/v2"
	CampaignID                   = "campaign"
	MaxRequests                  = 10_000
	MaxConversionValueNano int64 = 1_000_000_000_000
	probabilityScale       int64 = 10_000
)

type Strategy string

const (
	Fixed         Strategy = "fixed-v1"
	ExpectedValue Strategy = "expected-value-v1"
)

type Config struct {
	ScenarioVersion     string        `json:"scenario_version,omitempty"`
	Seed                uint64        `json:"seed"`
	Requests            int           `json:"requests"`
	BudgetNano          int64         `json:"budget_nano"`
	FixedBidMicroCPM    auction.Price `json:"fixed_bid_micro_cpm"`
	ConversionValueNano int64         `json:"conversion_value_nano"`
}

func DefaultConfig() Config {
	return Config{Seed: 42, Requests: 1000, BudgetNano: 150_000_000, FixedBidMicroCPM: 400_000, ConversionValueNano: 1_000_000_000}
}

func (c Config) validate() error {
	if c.ScenarioVersion != "" && c.ScenarioVersion != Version && c.ScenarioVersion != ContextVersion {
		return fmt.Errorf("unknown scenario version %q", c.ScenarioVersion)
	}
	if c.Requests < 1 || c.Requests > MaxRequests {
		return fmt.Errorf("requests must be in [1,%d]", MaxRequests)
	}
	if c.BudgetNano < 0 || c.FixedBidMicroCPM <= 0 || int64(c.FixedBidMicroCPM) > MaxConversionValueNano ||
		c.ConversionValueNano <= 0 || c.ConversionValueNano > MaxConversionValueNano {
		return fmt.Errorf("invalid synthetic budget, fixed bid or conversion value")
	}
	return nil
}

type MarketBid struct {
	BidderID string        `json:"bidder_id"`
	MicroCPM auction.Price `json:"micro_cpm"`
}

type Traffic struct {
	Context       *ObservableContext `json:"context,omitempty"`
	RequestID     string             `json:"request_id"`
	FloorMicroCPM auction.Price      `json:"floor_micro_cpm"`
	PCTRBPS       int64              `json:"pctr_bps"`
	PCVRBPS       int64              `json:"pcvr_bps"`
	Market        []MarketBid        `json:"market"`
}

// fixture holds potential outcomes generated before either strategy runs.
// They are intentionally unavailable to propose and never emitted on a loss.
type fixture struct {
	Traffic    Traffic `json:"traffic"`
	Click      bool    `json:"potential_click"`
	Conversion bool    `json:"potential_conversion"`
}

type Decision struct {
	Traffic               Traffic       `json:"traffic"`
	CandidateMicroCPM     auction.Price `json:"candidate_micro_cpm"`
	AdmittedMicroCPM      auction.Price `json:"admitted_micro_cpm"`
	PacingBlocked         bool          `json:"pacing_blocked,omitempty"`
	BudgetBlocked         bool          `json:"budget_blocked"`
	WinnerID              string        `json:"winner_id"`
	ClearingPriceMicroCPM auction.Price `json:"clearing_price_micro_cpm"`
	ChargeNano            int64         `json:"charge_nano"`
	RemainingNano         int64         `json:"remaining_nano"`
	Impression            bool          `json:"impression"`
	Click                 bool          `json:"click"`
	Conversion            bool          `json:"conversion"`
}

type Summary struct {
	Requests      int   `json:"requests"`
	Wins          int   `json:"wins"`
	NoFills       int   `json:"no_fills"`
	PacingBlocked int   `json:"pacing_blocked,omitempty"`
	BudgetBlocked int   `json:"budget_blocked"`
	Clicks        int   `json:"clicks"`
	Conversions   int   `json:"conversions"`
	SpendNano     int64 `json:"spend_nano"`
	RemainingNano int64 `json:"remaining_nano"`
	ValueNano     int64 `json:"value_nano"`
}

type Result struct {
	Strategy  Strategy   `json:"strategy"`
	Summary   Summary    `json:"summary"`
	Decisions []Decision `json:"decisions"`
}

type Report struct {
	Version        string   `json:"version"`
	Currency       string   `json:"currency"`
	CampaignID     string   `json:"campaign_id"`
	Config         Config   `json:"config"`
	ScenarioSHA256 string   `json:"scenario_sha256"`
	Results        []Result `json:"results"`
}

// Run evaluates two independent budget balances on identical exogenous
// traffic, competitors and latent response draws. No wall clock or I/O.
func Run(cfg Config) (Report, error) {
	if err := cfg.validate(); err != nil {
		return Report{}, err
	}
	scenario, version, digest, err := scenarioForConfig(cfg)
	if err != nil {
		return Report{}, err
	}
	r := Report{Version: version, Currency: "CNY", CampaignID: CampaignID, Config: cfg, ScenarioSHA256: digest}
	for _, strategy := range []Strategy{Fixed, ExpectedValue} {
		result, err := evaluate(cfg, strategy, scenario)
		if err != nil {
			return Report{}, err
		}
		r.Results = append(r.Results, result)
	}
	return r, nil
}

func scenarioForConfig(cfg Config) ([]fixture, string, string, error) {
	scenario := generate(cfg.Seed, cfg.Requests)
	version := Version
	if cfg.ScenarioVersion == ContextVersion {
		version = ContextVersion
		addContext(cfg.Seed, scenario)
	}
	encoded, err := json.Marshal(scenario)
	if err != nil {
		return nil, "", "", err
	}
	digest := sha256.Sum256(encoded)
	return scenario, version, hex.EncodeToString(digest[:]), nil
}

func generate(seed uint64, count int) []fixture {
	rng := rand.New(rand.NewPCG(seed, 0x72627473696d7631))
	out := make([]fixture, count)
	for i := range out {
		f := &out[i]
		f.Traffic = Traffic{
			RequestID:     fmt.Sprintf("request-%06d", i+1),
			FloorMicroCPM: auction.Price(100_000 + rng.IntN(800_001)),
			PCTRBPS:       int64(100 + rng.IntN(901)),
			PCVRBPS:       int64(100 + rng.IntN(901)),
			Market:        make([]MarketBid, 3),
		}
		for j, id := range []string{"competitor-a", "competitor-b", "competitor-c"} {
			f.Traffic.Market[j] = MarketBid{BidderID: id, MicroCPM: auction.Price(100_000 + rng.IntN(700_001))}
		}
		f.Click = int64(rng.IntN(int(probabilityScale))) < f.Traffic.PCTRBPS
		// Always consume both random draws, independently of either policy.
		conversionDraw := int64(rng.IntN(int(probabilityScale)))
		f.Conversion = f.Click && conversionDraw < f.Traffic.PCVRBPS
	}
	return out
}

func propose(cfg Config, strategy Strategy, input Traffic) auction.Price {
	if strategy == Fixed {
		return cfg.FixedBidMicroCPM
	}
	// micro-CPM = nano currency per impression; conditional CVR.
	// Split the product before multiplying to avoid int64 overflow.
	return expectedValueBid(cfg.ConversionValueNano, input.PCTRBPS, input.PCVRBPS)
}

func expectedValueBid(v, pctr, pcvr int64) auction.Price {
	product := pctr * pcvr
	scale := probabilityScale * probabilityScale
	return auction.Price((v/scale)*product + (v%scale)*product/scale)
}

func evaluate(cfg Config, strategy Strategy, scenario []fixture) (Result, error) {
	return evaluatePolicy(cfg, strategy, scenario, func(input Traffic) (auction.Price, error) { return propose(cfg, strategy, input), nil }, false)
}

func evaluatePolicy(cfg Config, strategy Strategy, scenario []fixture, proposal func(Traffic) (auction.Price, error), paced bool) (Result, error) {
	return evaluatePolicyWithSpend(cfg, strategy, scenario, func(input Traffic, _, _ int64) (auction.Price, error) { return proposal(input) }, paced)
}

// A feedback policy sees only the number of completed requests and actual
// synthetic charges from the settled prefix, before proposing the next bid.
func evaluatePolicyWithSpend(cfg Config, strategy Strategy, scenario []fixture, proposal func(Traffic, int64, int64) (auction.Price, error), paced bool) (Result, error) {
	return evaluatePolicyWithObservation(cfg, strategy, scenario, proposal, paced, auctionObservationHooks{})
}

// Distinct observation contracts: a simulator-only exchange oracle and
// the DSP's own eligible bid/outcome. The latter has no competitor bids,
// clearing price, other winner identity, or response labels.
type bidOutcomeObservation struct {
	Context             ObservableContext
	FloorMicroCPM       auction.Price
	EligibleBidMicroCPM auction.Price // zero for no eligible submitted bid
	Won                 bool
}

type auctionObservationHooks struct {
	exchangeMarket func(Traffic) error
	bidOutcome     func(bidOutcomeObservation) error
}

// Observations run only after clearing and recording the decision.
func evaluatePolicyWithObservation(cfg Config, strategy Strategy, scenario []fixture, proposal func(Traffic, int64, int64) (auction.Price, error), paced bool, hooks auctionObservationHooks) (Result, error) {
	// This counter is synthetic experiment state, not a reservation or ledger.
	var spent int64
	r := Result{Strategy: strategy, Decisions: make([]Decision, 0, len(scenario))}
	for i, f := range scenario {
		// The policy receives only features; market prices and labels do not
		// enter the baseline proposal. Competing prices are for offline audit.
		features := Traffic{PCTRBPS: f.Traffic.PCTRBPS, PCVRBPS: f.Traffic.PCVRBPS, Context: f.Traffic.Context, FloorMicroCPM: f.Traffic.FloorMicroCPM}
		// Each returned policy owns its market evidence; copying the struct
		// alone would alias the slice across otherwise independent reports.
		traffic := f.Traffic
		if traffic.Context != nil {
			context := *traffic.Context
			traffic.Context = &context
		}
		if traffic.Market != nil {
			traffic.Market = append(make([]MarketBid, 0, len(traffic.Market)), traffic.Market...)
		}
		candidate, err := proposal(features, int64(i), spent)
		if err != nil {
			return Result{}, fmt.Errorf("propose %s: %w", f.Traffic.RequestID, err)
		}
		d := Decision{Traffic: traffic, CandidateMicroCPM: candidate}
		bids := make([]auction.Bid, 0, len(f.Traffic.Market)+1)
		for _, m := range f.Traffic.Market {
			bids = append(bids, auction.Bid{BidderID: m.BidderID, BidID: f.Traffic.RequestID, Currency: "CNY", Price: m.MicroCPM})
		}
		if int64(d.CandidateMicroCPM) > cfg.BudgetNano-spent {
			d.BudgetBlocked = true
			r.Summary.BudgetBlocked++
		} else if paced && int64(d.CandidateMicroCPM) > prefixBudget(cfg.BudgetNano, i+1, len(scenario))-spent {
			d.PacingBlocked = true
			r.Summary.PacingBlocked++
		} else if d.CandidateMicroCPM > 0 {
			d.AdmittedMicroCPM = d.CandidateMicroCPM
			bids = append(bids, auction.Bid{BidderID: CampaignID, BidID: f.Traffic.RequestID, Currency: "CNY", Price: d.AdmittedMicroCPM})
		}
		winner, filled, err := auction.Clear(auction.Request{Currency: "CNY", Floor: f.Traffic.FloorMicroCPM}, bids)
		if err != nil {
			return Result{}, fmt.Errorf("clear %s: %w", f.Traffic.RequestID, err)
		}
		if !filled {
			r.Summary.NoFills++
		} else {
			d.WinnerID, d.ClearingPriceMicroCPM = winner.BidderID, winner.Price
			if d.WinnerID == CampaignID {
				// Synthetic delivery is immediate and certain after a focal
				// win. Production authorization and billing are NOT simulated.
				charge := int64(winner.Price)
				// Subtract before addition to avoid overflow and fail closed.
				if charge <= 0 || charge > cfg.BudgetNano-spent {
					return Result{}, fmt.Errorf("invalid synthetic charge for %s", f.Traffic.RequestID)
				}
				spent += charge
				d.ChargeNano = charge
				d.Impression, d.Click, d.Conversion = true, f.Click, f.Conversion
				r.Summary.Wins++
				if d.Click {
					r.Summary.Clicks++
				}
				if d.Conversion {
					r.Summary.Conversions++
				}
			}
		}
		d.RemainingNano = cfg.BudgetNano - spent
		r.Decisions = append(r.Decisions, d)
		if hooks.exchangeMarket != nil {
			if err := hooks.exchangeMarket(traffic); err != nil {
				return Result{}, fmt.Errorf("observe completed %s: %w", f.Traffic.RequestID, err)
			}
		}
		if hooks.bidOutcome != nil {
			o := bidOutcomeObservation{FloorMicroCPM: f.Traffic.FloorMicroCPM}
			if f.Traffic.Context != nil {
				o.Context = *f.Traffic.Context
			}
			if d.AdmittedMicroCPM > 0 && d.AdmittedMicroCPM >= f.Traffic.FloorMicroCPM {
				o.EligibleBidMicroCPM = d.AdmittedMicroCPM
				o.Won = d.WinnerID == CampaignID
			}
			if err := hooks.bidOutcome(o); err != nil {
				return Result{}, fmt.Errorf("observe eligible bid %s: %w", f.Traffic.RequestID, err)
			}
		}
	}
	r.Summary.Requests = len(scenario)
	r.Summary.SpendNano = spent
	r.Summary.RemainingNano = cfg.BudgetNano - spent
	r.Summary.ValueNano = int64(r.Summary.Conversions) * cfg.ConversionValueNano
	return r, nil
}
