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
