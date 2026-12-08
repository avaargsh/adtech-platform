package simulator

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestBudgetStressPreservesPairedFixtureAndFrozenScore(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 101
	scenario, _, baselineDigest, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(scenario)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		f fixture
		v auction.Price
	}
	original := map[string]row{}
	scores := make([]auction.Price, len(scenario))
	for i, f := range scenario {
		scores[i] = auction.Price(i + 1)
		original[f.Traffic.RequestID] = row{f, scores[i]}
	}
	for _, spec := range budgetStressSpecs(cfg.Requests) {
		got, values, digest, err := applyBudgetStress(scenario, scores, spec)
		if err != nil {
			t.Fatal(err)
		}
		repeat, repeatValues, repeatDigest, err := applyBudgetStress(scenario, scores, spec)
		if err != nil || digest != repeatDigest || !reflect.DeepEqual(got, repeat) || !reflect.DeepEqual(values, repeatValues) {
			t.Fatal("nondeterministic stress transformation", spec.Name, err)
		}
		if (spec.Name == "feedback-delay-100") != (digest == baselineDigest) {
			t.Fatal("fixture digest does not reflect transformation", spec.Name)
		}
		seen := map[string]bool{}
		video := false
		lastScore := auction.Price(0)
		for i, f := range got {
			o, ok := original[f.Traffic.RequestID]
			if !ok || seen[f.Traffic.RequestID] || values[i] != o.v || f.Click != o.f.Click || f.Conversion != o.f.Conversion ||
				*f.Traffic.Context != *o.f.Traffic.Context || f.Traffic.FloorMicroCPM != o.f.Traffic.FloorMicroCPM ||
				f.Traffic.PCTRBPS != o.f.Traffic.PCTRBPS || f.Traffic.PCVRBPS != o.f.Traffic.PCVRBPS {
				t.Fatal("pairing or feature/label changed", spec.Name, i)
			}
			seen[f.Traffic.RequestID] = true
			if spec.VideoLast {
				if !video && f.Traffic.Context.Placement == "video" {
					video, lastScore = true, 0
				}
				if video && f.Traffic.Context.Placement != "video" || values[i] <= lastScore {
					t.Fatal("composition partition not stable")
				}
				lastScore = values[i]
			} else if f.Traffic.RequestID != scenario[i].Traffic.RequestID {
				t.Fatal("non-order stress changed order")
			}
			for j, b := range f.Traffic.Market {
				want := o.f.Traffic.Market[j]
				if i >= spec.MarketShockStart && i < spec.MarketShockEnd {
					want.MicroCPM = auction.Price(int64(want.MicroCPM) * spec.MarketMultiplierBPS / probabilityScale)
				}
				if b != want {
					t.Fatal("unexpected market mutation", spec.Name, i, j)
				}
			}
		}
		if len(seen) != len(scenario) {
			t.Fatal("lost or duplicated fixtures")
		}
		got[0].Traffic.Market[0].MicroCPM++
		got[0].Traffic.Context.Placement = "mutated"
	}
	after, err := json.Marshal(scenario)
	if err != nil || string(before) != string(after) {
		t.Fatal("stress aliased baseline fixtures", err)
	}
	for _, spec := range []StressSpec{{MarketMultiplierBPS: 9999}, {MarketMultiplierBPS: 20001},
		{MarketMultiplierBPS: 20000, MarketShockStart: -1}, {MarketMultiplierBPS: 10000, MarketShockEnd: 102},
		{MarketMultiplierBPS: 10000, FeedbackDelayRequests: -1}} {
		if _, _, _, err := applyBudgetStress(scenario, scores, spec); err == nil {
			t.Fatal("accepted invalid stress", spec)
		}
	}
}

func TestStressDelayedObservationCannotWeakenHardCap(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5001
	scenario, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	market, err := fitConditionalMarket(scenario[:3000])
	if err != nil {
		t.Fatal(err)
	}
	values := make([]auction.Price, cfg.Requests)
	for i := range values {
		values[i] = 8_000_000
	}
	const base, gain = int64(480000), int64(64)
	for _, delay := range []int{0, 100, MaxRequests} {
		got, err := summarizeStressFeedback(cfg, scenario, values, market, base, delay, BudgetFeedbackPaced,
			func(_, target, observed int64) int64 { return feedbackWeight(base, gain, target, observed) })
		if err != nil {
			t.Fatal(err)
		}
		// Reconstruct observations independently from the sequence of actual
		// settled prefixes used by the canonical admission path.
		var prefixes, weights []int64
		replay, err := evaluatePolicyWithSpend(cfg, BudgetFeedbackPaced, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
			prefixes = append(prefixes, spent)
			observed := int64(0)
			if int(prior) >= delay {
				observed = prefixes[int(prior)-delay]
			}
			w := feedbackWeight(base, gain, prefixBudget(cfg.BudgetNano, int(prior), cfg.Requests), observed)
			weights = append(weights, w)
			g, err := conditionalMarketGroup(market, input)
			if err != nil {
				return 0, err
			}
			b, err := chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, w)
			return b.Price, err
		}, true)
		if err != nil || replay.Summary != got.Feedback.Result.Summary {
			t.Fatal("delayed replay mismatch", delay, err)
		}
		var actual, maxGap int64
		checkpoint := 0
		for i, d := range replay.Decisions {
			if actual != prefixes[i] {
				t.Fatal("settled prefix mismatch", delay, i)
			}
			maxGap = max(maxGap, actual-prefixes[max(0, i-delay)])
			if i%feedbackTraceIntervalRequests == 0 {
				cp := got.Feedback.Trace[checkpoint]
				if cp.CompletedRequests != i || cp.SpentNano != actual || cp.NextWeightBPS == nil || *cp.NextWeightBPS != weights[i] {
					t.Fatal("checkpoint must record actual spend and observed-derived control", delay, i)
				}
				checkpoint++
			}
			actual += d.ChargeNano
			if actual > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) {
				t.Fatal("lag bypassed actual hard prefix cap", delay, i)
			}
		}
		prefixes = append(prefixes, actual)
		terminalGap := actual - prefixes[max(0, cfg.Requests-delay)]
		if len(got.ObservationTrace) != len(got.Feedback.Trace) {
			t.Fatal("observation trace length mismatch")
		}
		for i, cp := range got.ObservationTrace {
			count := got.Feedback.Trace[i].CompletedRequests
			through := max(0, count-delay)
			if cp.CompletedRequests != count || cp.ObservedThroughRequests != through || cp.ObservedSpendNano != prefixes[through] || cp.ObservedTargetNano != prefixBudget(cfg.BudgetNano, through, cfg.Requests) {
				t.Fatal("observation checkpoint mismatch", delay, i)
			}
		}
		if got.TerminalUnobservedSpendNano != terminalGap || got.MaxUnobservedSpendNano != max(maxGap, terminalGap) ||
			got.Feedback.Trace[checkpoint].SpentNano != actual || got.Feedback.Result.Summary.RemainingNano+actual != cfg.BudgetNano {
			t.Fatal("incorrect delayed observation evidence", delay)
		}
		if delay == 0 {
			ordinary, err := summarizeBudgetFeedback(cfg, scenario, market, values, base, gain)
			if err != nil || !reflect.DeepEqual(ordinary, got.Feedback) || got.MaxUnobservedSpendNano != 0 {
				t.Fatal("zero delay differs from ordinary feedback", err)
			}
		}
	}
}
