package simulator

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestDualWindowSignedError(t *testing.T) {
	for _, tc := range []struct{ target, spent, want int64 }{
		{0, 0, 0}, {0, 1, 0}, {1000, 500, -5000}, {1000, 1500, 5000},
		{1000, 3000, 10000}, {1000, 0, -10000}, {math.MaxInt64, 0, -10000},
		{math.MaxInt64 / 3, math.MaxInt64, 10000}, {math.MaxInt64, math.MaxInt64, 0},
	} {
		if got := signedBlockError(tc.target, tc.spent); got != tc.want {
			t.Fatalf("target %d spent %d: got %d want %d", tc.target, tc.spent, got, tc.want)
		}
	}
}

func TestDualWindowUpdates(t *testing.T) {
	c := BudgetDualConfig{StepBPS: 80000, IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}
	d := dualController{config: c, current: 480000}
	// Prefix spend is never above target, but catch-up in a completed block
	// can exceed its incremental target. No in-flight spend changes price.
	for _, tc := range []struct{ prior, target, spent, want int64 }{
		{0, 0, 0, 480000}, {24, 96000, 10000, 480000},
		{25, 100000, 50000, 460000}, {49, 196000, 180000, 460000},
		{50, 200000, 200000, 480000}, {75, 300000, 299950, 480000},
		{100, 300000, 300000, 480000}, {125, 400000, 390000, 472040},
	} {
		if got := d.weight(tc.prior, tc.target, tc.spent); got != tc.want {
			t.Fatalf("prior %d: got %d want %d", tc.prior, got, tc.want)
		}
	}
	floor := dualController{config: c, current: probabilityScale + 1}
	if floor.weight(25, 100, 0) != probabilityScale {
		t.Fatal("floor projection")
	}
	ceiling := dualController{config: c, current: MaxCostWeightBPS - 1, lastTarget: 100, lastSpent: 0}
	if ceiling.weight(25, 200, 200) != MaxCostWeightBPS {
		t.Fatal("ceiling projection")
	}
	for _, bad := range []BudgetDualConfig{{}, {StepBPS: -1, IntervalRequests: 25, MaxStepBPS: 20000}, {StepBPS: math.MaxInt64, IntervalRequests: 25, MaxStepBPS: 20000}, {StepBPS: 20000, IntervalRequests: 25, MaxStepBPS: 0}} {
		if bad.validate() == nil {
			t.Fatal("invalid config", bad)
		}
	}
}

func TestDualCanonicalReplay(t *testing.T) {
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
	c := BudgetDualConfig{StepBPS: 80000, IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}
	r, err := summarizeDualBudgetFeedback(cfg, scenario, market, values, 480000, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.WeightChanges > (cfg.Requests-1)/c.IntervalRequests || r.MaxWeightStepBPS > c.MaxStepBPS || r.MinWeightBPS < probabilityScale || r.MaxWeightBPS > MaxCostWeightBPS || r.Result.Summary.SpendNano > cfg.BudgetNano || r.Result.QuarterSpendNano > cfg.BudgetNano/4 {
		t.Fatal("dual controller or budget constraint violated")
	}
	for _, p := range r.Trace {
		if p.SpentNano > p.TargetNano {
			t.Fatal("prefix overspend", p)
		}
	}
	again, err := summarizeDualBudgetFeedback(cfg, scenario, market, values, 480000, c)
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("not deterministic", err)
	}
	c.StepBPS = 0
	zero, err := summarizeDualBudgetFeedback(cfg, scenario, market, values, 480000, c)
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := summarizeBudgetFeedback(cfg, scenario, market, values, 480000, 0)
	if err != nil {
		t.Fatal(err)
	}
	zero.Result.Strategy = fixed.Result.Strategy
	if !reflect.DeepEqual(zero, fixed) {
		t.Fatal("zero step differs from fixed")
	}
	for _, invalid := range []int64{0, MaxCostWeightBPS + 1} {
		if _, err := summarizeDualBudgetFeedback(cfg, scenario, market, values, invalid, c); err == nil {
			t.Fatal("invalid anchor accepted")
		}
	}
}

// Independently reconstruct the control law and settled charges at every
// request, including an incomplete terminal window.
func TestDualSettledWindowEvidence(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion, cfg.Requests, cfg.BudgetNano = ContextVersion, 5001, 3_000_000_000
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
	const anchor int64 = 480000
	c := BudgetDualConfig{StepBPS: 80000, IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}
	got, err := summarizeDualBudgetFeedback(cfg, scenario, market, values, anchor, c)
	if err != nil {
		t.Fatal(err)
	}
	w := anchor
	var lastTarget, lastSpent int64
	var weights []int64
	replay, err := evaluatePolicyWithSpend(cfg, BudgetDualPaced, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
		if prior > 0 && prior%25 == 0 {
			target := cfg.BudgetNano * prior / int64(cfg.Requests)
			expected, actual := target-lastTarget, spent-lastSpent
			if expected > 0 {
				// This fixture's small integers allow a direct rational result
				// without production's overflow-safe multiplication.
				e := max(-10000, min(10000, (actual-expected)*10000/expected))
				if e > 5 {
					w += min(20000, (e-5)*8)
				}
				if e < -5 {
					w -= min(20000, (-e-5)*8)
				}
				w = max(10000, min(1280000, w))
			}
			lastTarget, lastSpent = target, spent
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
	var spend, maxStep, maxDeficit, minW, maxW int64
	minW = MaxCostWeightBPS
	changes, checkpoint, floor := 0, 0, 0
	for i, d := range replay.Decisions {
		w := weights[i]
		target := cfg.BudgetNano * int64(i) / int64(cfg.Requests)
		minW, maxW = min(minW, w), max(maxW, w)
		maxDeficit = max(maxDeficit, target-spend)
		if w == probabilityScale {
			floor++
		}
		if i > 0 && w != weights[i-1] {
			if i%25 != 0 {
				t.Fatal("unscheduled update", i)
			}
			changes++
			maxStep = max(maxStep, max(w-weights[i-1], weights[i-1]-w))
		}
		if i%feedbackTraceIntervalRequests == 0 {
			p := got.Trace[checkpoint]
			if p.CompletedRequests != i || p.TargetNano != target || p.SpentNano != spend || p.NextWeightBPS == nil || *p.NextWeightBPS != w {
				t.Fatal("checkpoint mismatch", i)
			}
			checkpoint++
		}
		spend += d.ChargeNano
		if spend > cfg.BudgetNano*int64(i+1)/int64(cfg.Requests) {
			t.Fatal("prefix overspend", i)
		}
	}
	p := got.Trace[checkpoint]
	if checkpoint != len(got.Trace)-1 || p.CompletedRequests != cfg.Requests || p.TargetNano != cfg.BudgetNano || p.SpentNano != spend || p.NextWeightBPS != nil ||
		got.MaxWeightStepBPS != maxStep || got.WeightChanges != changes || got.FloorWeightRequests != floor || got.MinWeightBPS != minW || got.MaxWeightBPS != maxW ||
		got.MaxPrefixDeficitNano != max(maxDeficit, cfg.BudgetNano-spend) {
		t.Fatal("aggregate or terminal mismatch")
	}
}
