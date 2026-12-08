package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestStableWeightScheduleAndBounds(t *testing.T) {
	const anchor int64 = 480000
	c := BudgetStableConfig{Gain: 64, IntervalRequests: 10, MaxStepBPS: 20000, DeadbandBPS: 5}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	w := anchor
	for i := 0; i < 100; i++ {
		// Alternating settled deficit commands cannot trigger updates between
		// window boundaries, or exceed the absolute rate limit.
		target := int64(i) * 1000
		spent := target
		if i%20 >= 10 {
			spent = target / 2
		}
		next := stableWeight(anchor, c, int64(i), target, spent, w)
		if i%10 != 0 && next != w {
			t.Fatal("weight changed between updates", i)
		}
		if next < probabilityScale || next > anchor || max(next-w, w-next) > c.MaxStepBPS {
			t.Fatal("weight escaped bounds", i, w, next)
		}
		w = next
	}
	if got := stableWeight(anchor, c, 10, 100000, 50000, anchor); got != anchor-20000 {
		t.Fatal("downward limit", got)
	}
	if got := stableWeight(anchor, c, 20, 100000, 100000, anchor-40000); got != anchor-20000 {
		t.Fatal("upward limit", got)
	}
	// 5 BPS is inside the deficit deadband, so the target remains anchor.
	if got := stableWeight(anchor, c, 10, 100000, 99950, anchor); got != anchor {
		t.Fatal("deadband ignored", got)
	}
	for _, bad := range []BudgetStableConfig{{}, {Gain: 64, IntervalRequests: 1, MaxStepBPS: 20000, DeadbandBPS: 5}, {Gain: -1, IntervalRequests: 10, MaxStepBPS: 20000, DeadbandBPS: 5}, {Gain: 64, IntervalRequests: 10, MaxStepBPS: 0, DeadbandBPS: 5}} {
		if bad.validate() == nil {
			t.Fatal("invalid stable config accepted", bad)
		}
	}
}

func TestStableFeedbackCanonicalReplay(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5000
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
		values[i] = 8000000
	}
	c := BudgetStableConfig{Gain: 64, IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}
	r, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, 480000, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.WeightChanges > (cfg.Requests-1)/c.IntervalRequests || r.MaxWeightStepBPS > c.MaxStepBPS || r.Result.Summary.SpendNano > cfg.BudgetNano || r.Result.QuarterSpendNano > cfg.BudgetNano/4 {
		t.Fatal("stability or budget constraint violated")
	}
	again, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, 480000, c)
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("replay not deterministic", err)
	}
	c.Gain = 0
	zero, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, 480000, c)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := summarizeBudgetFeedback(cfg, scenario, market, values, 480000, 0)
	if err != nil {
		t.Fatal(err)
	}
	zero.Result.Strategy = fixed.Result.Strategy
	if !reflect.DeepEqual(zero, fixed) {
		t.Fatal("gain zero differs from fixed policy")
	}
}

func TestStableCandidateSelection(t *testing.T) {
	c := []BudgetStableCandidate{
		{Summary: Summary{SpendNano: 900, Conversions: 100}, WeightChanges: 0},
		{Summary: Summary{SpendNano: 995, Conversions: 95}, WeightChanges: 100, MaxWeightStepBPS: 80000},
		{Summary: Summary{SpendNano: 996, Conversions: 95}, WeightChanges: 20, MaxWeightStepBPS: 20000},
	}
	if i := selectStableCandidate(c, 1000); i != 2 {
		t.Fatal("attainment/throughput/stability selection order", i)
	}
	if i := selectStableCandidate(c, 2000); i != 2 {
		t.Fatal("under-attainment fallback", i)
	}
}

// Reconstruct the held multiplier and exact canonical charges independently
// of the stability policy/collector. In particular, check every prefix,
// not just aggregate quarter spend and the sparse sampled trace.
func TestStableFeedbackSettledPrefixEvidence(t *testing.T) {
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
	const base = int64(480000)
	c := BudgetStableConfig{Gain: 64, IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}
	got, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, base, c)
	if err != nil {
		t.Fatal(err)
	}
	w := base
	var weights []int64
	replay, err := evaluatePolicyWithSpend(cfg, BudgetStableFeedbackPaced, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
		if prior > 0 && prior%25 == 0 {
			target := prefixBudget(cfg.BudgetNano, int(prior), cfg.Requests)
			gap := feedbackRatioBPS(target-spent, target)
			desired := base - (base-probabilityScale)*min(max(gap-5, 0)*64, probabilityScale)/probabilityScale
			switch {
			case desired > w+20000:
				w += 20000
			case desired < w-20000:
				w -= 20000
			default:
				w = desired
			}
		}
		weights = append(weights, w)
		group, err := conditionalMarketGroup(market, input)
		if err != nil {
			return 0, err
		}
		b, err := chooseWeightedSurplusBidAtFloor(int64(values[prior]), group, input.FloorMicroCPM, w)
		return b.Price, err
	}, true)
	if err != nil || replay.Summary != got.Result.Summary {
		t.Fatal("independent replay differs", err)
	}
	var spend, maxStep, maxDeficit int64
	changes, checkpoint, saturated := 0, 0, 0
	for i, d := range replay.Decisions {
		w := weights[i]
		if w < probabilityScale || w > base {
			t.Fatal("weight escaped bounds", i)
		}
		if w == probabilityScale {
			saturated++
		}
		target := prefixBudget(cfg.BudgetNano, i, cfg.Requests)
		maxDeficit = max(maxDeficit, target-spend)
		if i > 0 && w != weights[i-1] {
			if i%25 != 0 {
				t.Fatal("weight moved between update boundaries", i)
			}
			changes++
			maxStep = max(maxStep, max(w-weights[i-1], weights[i-1]-w))
		}
		if i%feedbackTraceIntervalRequests == 0 {
			cp := got.Trace[checkpoint]
			if cp.CompletedRequests != i || cp.TargetNano != target || cp.SpentNano != spend || cp.NextWeightBPS == nil || *cp.NextWeightBPS != w ||
				cp.DeficitBPS != feedbackRatioBPS(target-spend, target) {
				t.Fatal("bounded trace differs from canonical replay", i)
			}
			checkpoint++
		}
		spend += d.ChargeNano
		if spend > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) {
			t.Fatal("hard prefix cap bypassed", i)
		}
	}
	last := got.Trace[checkpoint]
	if checkpoint != len(got.Trace)-1 || last.CompletedRequests != cfg.Requests || last.SpentNano != spend ||
		last.TargetNano != cfg.BudgetNano || last.NextWeightBPS != nil {
		t.Fatal("terminal checkpoint mismatch")
	}
	if changes != got.WeightChanges || maxStep != got.MaxWeightStepBPS || maxStep > c.MaxStepBPS ||
		changes > (cfg.Requests-1)/c.IntervalRequests || saturated != got.FloorWeightRequests ||
		got.MaxPrefixDeficitNano != max(maxDeficit, cfg.BudgetNano-spend) {
		t.Fatal("bounded aggregate differs from replay")
	}
}

func TestStableFeedbackAssessmentBoundaries(t *testing.T) {
	makeResult := func(conversions, changes int, step, spend int64) BudgetFeedbackResult {
		return BudgetFeedbackResult{
			Result:            SurplusPolicyResult{Summary: Summary{Conversions: conversions, SpendNano: spend}},
			Attained99Percent: attainedBudget99(spend, 10000), WeightChanges: changes, MaxWeightStepBPS: step,
		}
	}
	ref := makeResult(100, 90, 100, 10000)
	for _, tc := range []struct {
		result BudgetFeedbackResult
		want   bool
	}{
		{makeResult(95, 89, 99, 9900), true},
		{makeResult(94, 89, 99, 9900), false},
		{makeResult(100, 90, 99, 9900), false},
		{makeResult(100, 89, 100, 9900), false},
		{makeResult(100, 89, 99, 9899), false},
	} {
		if got := assessStableFeedback(ref, tc.result); got.Passed != tc.want {
			t.Fatal("invalid acceptance boundary", tc, got)
		}
	}
	zero := BudgetFeedbackResult{}
	if got := assessStableFeedback(zero, zero); got.Passed || got.ComparableSpend || got.ReferenceAttained99Percent || got.CandidateAttained99Percent {
		t.Fatal("zero budget falsely accepted", got)
	}
	static := makeResult(100, 0, 0, 10000)
	if got := assessStableFeedback(static, static); got.Passed || got.ReducedWeightChanges || got.ReducedMaxWeightStep {
		t.Fatal("static tie falsely accepted", got)
	}
}
