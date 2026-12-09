package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestCompletedMarketDriftWindowDelayAndRecovery(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests = ContextVersion, 5000
	scenario, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := fitConditionalMarket(scenario)
	if err != nil {
		t.Fatal(err)
	}
	m, err := newCompletedMarket(frozen, 100)
	if err != nil {
		t.Fatal(err)
	}
	g := frozen[0]
	baseline, err := marketMedian(g.MarketGroup)
	if err != nil {
		t.Fatal(err)
	}
	input := Traffic{Context: &g.Context, FloorMicroCPM: g.FloorMin}
	const horizon = 3000
	for i := 0; i < horizon; i++ {
		active, err := m.marketFor(input, int64(i))
		if err != nil {
			t.Fatal(err)
		}
		recent, err := marketMedian(active)
		if err != nil {
			t.Fatal(err)
		}
		// Even though the first 1000 requests contain high prices,
		// no curve is updated before a full delayed window is visible.
		if i < 1250 && recent != baseline {
			t.Fatal("early adaptation", i)
		}
		if i == 1250 && recent != baseline*2 {
			t.Fatal("known drift did not update", recent, baseline)
		}
		if i == 2250 && !reflect.DeepEqual(active, g.MarketGroup) {
			t.Fatal("did not restore training curve")
		}
		// Use a bidder whose identifier wins no tie over focal, so the
		// threshold equals exactly the requested price.
		price := baseline
		if i < 1000 {
			price *= 2
		}
		observed := input
		observed.Market = []MarketBid{{BidderID: "zz-competitor", MicroCPM: price}}
		if err := m.observe(observed); err != nil {
			t.Fatal(err)
		}
	}
	for _, cp := range m.trace {
		if cp.ObservedThroughRequests != cp.CompletedRequests-100 || cp.WindowStart != cp.ObservedThroughRequests-marketDriftWindow ||
			len(cp.Groups) != len(frozen) || len(cp.ActiveMarketSHA256) != 64 {
			t.Fatal("invalid checkpoint", cp)
		}
		for i, ev := range cp.Groups {
			if i != 0 && (ev.Observations != 0 || ev.Adapted || ev.RecentMedianMicroCPM != 0) {
				t.Fatal("sparse group adapted", ev)
			}
		}
	}
	if !reflect.DeepEqual(m.frozen, frozen) {
		t.Fatal("frozen market changed")
	}
	if _, err := m.marketFor(input, horizon+1); err == nil {
		t.Fatal("accepted future prefix")
	}
}

func TestAdaptiveMarketNoCurrentOrFuturePriceLeakAndHardCap(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests, cfg.BudgetNano = ContextVersion, 6000, 3_000_000_000
	train, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := fitConditionalMarket(train)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seed++
	baseline, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const boundary = 3000
	values := make([]auction.Price, len(baseline))
	for i := range values {
		values[i] = 8_000_000
	}
	shocked, _, _, err := applyBudgetStress(baseline, values, StressSpec{
		MarketMultiplierBPS: 20000, MarketShockStart: boundary, MarketShockEnd: len(baseline),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, delay := range []int{0, 100, MaxRequests} {
		run := func(scenario []fixture) (Result, []MarketDriftCheckpoint) {
			m, err := newCompletedMarket(frozen, delay)
			if err != nil {
				t.Fatal(err)
			}
			r, err := evaluatePolicyWithObservation(cfg, BudgetMarketAdaptivePaced, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
				if input.Market != nil {
					t.Fatal("current market visible at proposal")
				}
				g, err := m.marketFor(input, prior)
				if err != nil {
					return 0, err
				}
				b, err := chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, 10000)
				return b.Price, err
			}, true, auctionObservationHooks{exchangeMarket: m.observe})
			if err != nil {
				t.Fatal(err)
			}
			var spent int64
			for i, d := range r.Decisions {
				spent += d.ChargeNano
				if spent > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) || d.RemainingNano+spent != cfg.BudgetNano {
					t.Fatal("adaptive market bypassed canonical hard cap", i)
				}
			}
			return r, m.trace
		}
		a, at := run(baseline)
		b, bt := run(shocked)
		// No current auction observation before decision at the shock
		// boundary. Spend-dependent admission can differ AFTER this request.
		for i := 0; i <= boundary; i++ {
			if a.Decisions[i].CandidateMicroCPM != b.Decisions[i].CandidateMicroCPM {
				t.Fatal("future shock changed pre-shock candidate", delay, i)
			}
		}
		if len(at) != len(bt) {
			t.Fatal("observation schedule changed")
		}
		for i, cp := range at {
			if cp.ObservedThroughRequests <= boundary && !reflect.DeepEqual(cp, bt[i]) {
				t.Fatal("unseen market affected curve", delay, cp.CompletedRequests)
			}
		}
		if delay == MaxRequests && len(bt) != 0 {
			t.Fatal("unobserved market updated")
		}
		again, repeat := run(shocked)
		if !reflect.DeepEqual(again, b) || !reflect.DeepEqual(repeat, bt) {
			t.Fatal("nondeterministic adaptation")
		}
	}
}

func TestAdaptiveMarketWithoutVisibleObservationsEqualsAlignedFrozen(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests, cfg.BudgetNano = ContextVersion, 5000, 3_000_000_000
	scenario, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := fitConditionalMarket(scenario[:3000])
	if err != nil {
		t.Fatal(err)
	}
	values := make([]auction.Price, len(scenario))
	for i := range values {
		values[i] = 8_000_000
	}
	bounded := BudgetStableConfig{Gain: 64, IntervalRequests: 50, MaxStepBPS: 20000, DeadbandBPS: 5}
	const base = 480000
	ref, err := summarizeAlignedFeedback(cfg, scenario, values, frozen, base, MaxRequests, bounded)
	if err != nil {
		t.Fatal(err)
	}
	got, err := summarizeAdaptiveMarket(cfg, scenario, values, frozen, base, bounded, MaxRequests, ref.Feedback)
	if err != nil {
		t.Fatal(err)
	}
	adaptive := got.Adaptive
	adaptive.Result.Strategy = ref.Feedback.Result.Strategy
	if !reflect.DeepEqual(adaptive, ref.Feedback) || len(got.Trace) != 0 || got.Recovers99PercentAttainment {
		t.Fatal("unobserved market or spend changed outcome")
	}
}
