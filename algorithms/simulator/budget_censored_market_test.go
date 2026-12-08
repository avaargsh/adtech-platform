package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestCensoredObservationExcludesIneligibleOffers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests, cfg.BudgetNano = 6, 6000
	c := ObservableContext{Placement: placements[0], Device: devices[0]}
	bids := []auction.Price{0, 50, 4000, 7000, 500, 500}
	competitors := []auction.Price{200, 200, 200, 200, 200, 800}
	var scenario []fixture
	for i, price := range competitors {
		scenario = append(scenario, fixture{Traffic: Traffic{Context: &c, RequestID: string(rune('a' + i)), FloorMicroCPM: 100,
			Market: []MarketBid{{BidderID: "competitor", MicroCPM: price}}}, Click: true, Conversion: true})
	}
	var got []bidOutcomeObservation
	r, err := evaluatePolicyWithObservation(cfg, BudgetCensoredMarketPaced, scenario,
		func(_ Traffic, prior, _ int64) (auction.Price, error) { return bids[prior], nil }, true,
		auctionObservationHooks{bidOutcome: func(o bidOutcomeObservation) error {
			got = append(got, o)
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(bids) || !r.Decisions[2].PacingBlocked || !r.Decisions[3].BudgetBlocked {
		t.Fatal("did not exercise all admission classes", r.Summary)
	}
	for i := range got {
		want := bidOutcomeObservation{Context: c, FloorMicroCPM: 100}
		if i >= 4 {
			want.EligibleBidMicroCPM, want.Won = 500, i == 4
		}
		if got[i] != want {
			t.Fatal("invalid own-bid observation", i, got[i], want)
		}
	}
}

func censoredTraining(t *testing.T) []ConditionalMarketGroup {
	t.Helper()
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests = ContextVersion, 5000
	train, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	market, err := fitConditionalMarket(train)
	if err != nil {
		t.Fatal(err)
	}
	return market
}

func TestCensoredLikelihoodSupportAndFallback(t *testing.T) {
	frozen := censoredTraining(t)
	m, err := newCensoredMarket(frozen, 100)
	if err != nil {
		t.Fatal(err)
	}
	g := frozen[0]
	input := Traffic{Context: &g.Context, FloorMicroCPM: g.FloorMin}
	// Construct diverse bid prices, then sample outcomes from a known
	// doubled training CDF. No thresholds are passed to the estimator.
	for i := 0; i < 3000; i++ {
		if _, err := m.marketFor(input, int64(i)); err != nil {
			t.Fatal(err)
		}
		o := bidOutcomeObservation{Context: g.Context, FloorMicroCPM: g.FloorMin}
		if i < 1200 {
			point := g.Points[(i/50)%len(g.Points)]
			o.EligibleBidMicroCPM = point.Price * 2
			o.Won = (i%50)*g.Observations < point.Wins*50
		}
		if err := m.observe(o); err != nil {
			t.Fatal(err)
		}
		if i < 1250 && len(m.trace) != 0 {
			t.Fatal("updated before delayed full window")
		}
	}
	first := m.trace[0]
	if first.CompletedRequests != 1250 || first.ObservedThroughRequests != 1150 || first.WindowStart != 150 ||
		first.EligibleBids != 1000 || first.SelectedScaleBPS < 17500 || first.SelectedScaleBPS > 22500 ||
		len(first.Scores) != len(censoredScales) {
		t.Fatal("failed to identify price rise from diverse binary outcomes", first)
	}
	last := m.trace[len(m.trace)-1]
	if last.EligibleBids != 0 || last.SelectedScaleBPS != probabilityScale || len(last.Scores) != 0 {
		t.Fatal("missing bids did not restore frozen support", last)
	}
	if !reflect.DeepEqual(frozen, m.curves[2]) {
		t.Fatal("unit scale differs from training")
	}
	if _, err := m.marketFor(input, 3001); err == nil {
		t.Fatal("accepted future prefix")
	}
	// Every grid candidate assigns the same lower-tail probability to
	// these losses. The scale is unidentifiable; select frozen.
	m, err = newCensoredMarket(frozen, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < marketDriftWindow; i++ {
		if err := m.observe(bidOutcomeObservation{Context: g.Context, EligibleBidMicroCPM: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.marketFor(input, marketDriftWindow); err != nil {
		t.Fatal(err)
	}
	cp := m.trace[0]
	if cp.SelectedScaleBPS != probabilityScale || cp.NearOptimalMinScaleBPS != censoredScales[0] ||
		cp.NearOptimalMaxScaleBPS != censoredScales[len(censoredScales)-1] {
		t.Fatal("ambiguous all-loss evidence caused escalation", cp)
	}
}

func TestCensoredReplayIgnoresHiddenPricesAndLabels(t *testing.T) {
	frozen := censoredTraining(t)
	group := frozen[0]
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests, cfg.BudgetNano = ContextVersion, 2501, 10_000_000_000
	price := group.Points[10].Price
	run := func(otherPrice auction.Price, labels bool) ([]bidOutcomeObservation, []CensoredMarketCheckpoint, []Decision) {
		t.Helper()
		m, err := newCensoredMarket(frozen, 100)
		if err != nil {
			t.Fatal(err)
		}
		var scenario []fixture
		for i := 0; i < cfg.Requests; i++ {
			// Always losing at the fixed submitted bid, but different
			// hidden rival thresholds and response labels.
			scenario = append(scenario, fixture{Traffic: Traffic{Context: &group.Context, FloorMicroCPM: group.FloorMin, RequestID: "bid",
				Market: []MarketBid{{BidderID: "rival", MicroCPM: otherPrice}}}, Click: labels, Conversion: labels})
		}
		r, err := evaluatePolicyWithObservation(cfg, BudgetCensoredMarketPaced, scenario,
			func(input Traffic, prior, _ int64) (auction.Price, error) {
				if input.Market != nil {
					t.Fatal("prebid market leakage")
				}
				if _, err := m.marketFor(input, prior); err != nil {
					return 0, err
				}
				return price, nil
			}, true, auctionObservationHooks{bidOutcome: m.observe})
		if err != nil {
			t.Fatal(err)
		}
		var spent int64
		for i, d := range r.Decisions {
			spent += d.ChargeNano
			if spent > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) || spent+d.RemainingNano != cfg.BudgetNano {
				t.Fatal("cap violation", i)
			}
		}
		return m.history, m.trace, r.Decisions
	}
	a, at, ar := run(price*2, false)
	b, bt, br := run(price*3, true)
	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(at, bt) || reflect.DeepEqual(ar, br) {
		t.Fatal("hidden competitor prices affected censored evidence")
	}
	for _, cp := range at {
		if cp.ObservedThroughRequests != cp.CompletedRequests-100 || cp.WindowStart != cp.ObservedThroughRequests-marketDriftWindow {
			t.Fatal("wrong delayed prefix", cp)
		}
	}
}

func TestCensoredProbabilityMonotonicity(t *testing.T) {
	g := MarketGroup{Observations: 100, Points: []MarketPoint{
		{Price: 100, Wins: 10}, {Price: 100, Wins: 20}, {Price: 200, Wins: 60}, {Price: 300, Wins: 100},
	}}
	prev := float64(0)
	for i := 0; i <= 400; i++ {
		got := censoredWinProbability(g, auction.Price(i))
		if got < prev || got < censoredProbabilityMin || got > 1-censoredProbabilityMin {
			t.Fatal("invalid likelihood CDF", i, got)
		}
		prev = got
	}
	if censoredWinProbability(g, 100) != .2 || censoredWinProbability(g, 150) != .4 {
		t.Fatal("wrong duplicate or interpolation treatment")
	}
}

func TestCensoredControllerCanonicalReplayAndDelayedCounts(t *testing.T) {
	frozen := censoredTraining(t)
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests, cfg.BudgetNano = ContextVersion, 6000, 3_000_000_000
	cfg.Seed++
	baseScenario, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	values := make([]auction.Price, cfg.Requests)
	for i := range values {
		values[i] = 8_000_000
	}
	const boundary = 3000
	shocked, _, _, err := applyBudgetStress(baseScenario, values, StressSpec{
		MarketMultiplierBPS: 20000, MarketShockStart: boundary, MarketShockEnd: len(baseScenario),
	})
	if err != nil {
		t.Fatal(err)
	}
	const base = 480000
	bounded := BudgetStableConfig{Gain: 64, IntervalRequests: 50, MaxStepBPS: 20000, DeadbandBPS: 5}
	for _, delay := range []int{0, 100, MaxRequests} {
		ref, err := summarizeAlignedFeedback(cfg, shocked, values, frozen, base, delay, bounded)
		if err != nil {
			t.Fatal(err)
		}
		got, err := summarizeCensoredMarket(cfg, shocked, values, frozen, base, bounded, delay, ref.Feedback, ref.Feedback)
		if err != nil {
			t.Fatal(err)
		}
		run := func(scenario []fixture) (Result, []CensoredMarketCheckpoint) {
			t.Helper()
			m, err := newCensoredMarket(frozen, delay)
			if err != nil {
				t.Fatal(err)
			}
			var prefixes []int64
			current := int64(base)
			r, err := evaluatePolicyWithObservation(cfg, BudgetCensoredMarketPaced, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
				prefixes = append(prefixes, spent)
				j := max(0, int(prior)-delay)
				current = stableWeight(base, bounded, prior, prefixBudget(cfg.BudgetNano, j, cfg.Requests), prefixes[j], current)
				g, err := m.marketFor(input, prior)
				if err != nil {
					return 0, err
				}
				b, err := chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, current)
				return b.Price, err
			}, true, auctionObservationHooks{bidOutcome: m.observe})
			if err != nil {
				t.Fatal(err)
			}
			var actual int64
			for i, d := range r.Decisions {
				actual += d.ChargeNano
				if actual > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) || actual+d.RemainingNano != cfg.BudgetNano {
					t.Fatal("canonical cap bypassed", i)
				}
			}
			for _, cp := range m.trace {
				var eligible, wins int
				for _, d := range r.Decisions[cp.WindowStart:cp.ObservedThroughRequests] {
					if d.AdmittedMicroCPM > 0 && d.AdmittedMicroCPM >= d.Traffic.FloorMicroCPM {
						eligible++
						if d.WinnerID == CampaignID {
							wins++
						}
					}
				}
				if cp.EligibleBids != eligible || cp.Wins != wins {
					t.Fatal("censored counts differ from independent settlement replay", cp)
				}
			}
			return r, m.trace
		}
		r, trace := run(shocked)
		unshocked, ordinary := run(baseScenario)
		if r.Summary != got.Adaptive.Result.Summary || !reflect.DeepEqual(trace, got.Trace) || (delay != MaxRequests && r.Summary.SpendNano <= 0) {
			t.Fatal("censored summary mismatch", delay)
		}
		for i := 0; i <= boundary; i++ {
			if r.Decisions[i].CandidateMicroCPM != unshocked.Decisions[i].CandidateMicroCPM {
				t.Fatal("future shock changed pre-shock candidate", delay, i)
			}
		}
		for i, cp := range trace {
			if cp.ObservedThroughRequests <= boundary && !reflect.DeepEqual(cp, ordinary[i]) {
				t.Fatal("unseen shock changed estimator", delay, cp)
			}
		}
		if delay == MaxRequests {
			ad := got.Adaptive
			ad.Result.Strategy = ref.Feedback.Result.Strategy
			if !reflect.DeepEqual(ad, ref.Feedback) || len(trace) != 0 {
				t.Fatal("full horizon delay did not equal frozen reference")
			}
		}
	}
}
