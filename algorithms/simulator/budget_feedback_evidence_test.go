package simulator

import (
	"math"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestFeedbackTraceIsCausalAndMatchesCanonicalCharges(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5001
	scenario, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	market, err := fitConditionalMarket(scenario[:cfg.Requests*3/5])
	if err != nil {
		t.Fatal(err)
	}
	values := make([]auction.Price, cfg.Requests)
	for i := range values {
		values[i] = 8_000_000
	}
	const base, gain = int64(480000), int64(64)
	got, err := summarizeBudgetFeedback(cfg, scenario, market, values, base, gain)
	if err != nil {
		t.Fatal(err)
	}
	var weights []int64
	replay, err := evaluatePolicyWithSpend(cfg, BudgetFeedbackPaced, scenario, func(input Traffic, prior, spent int64) (auction.Price, error) {
		w := feedbackWeight(base, gain, prefixBudget(cfg.BudgetNano, int(prior), len(scenario)), spent)
		weights = append(weights, w)
		group, err := conditionalMarketGroup(market, input)
		if err != nil {
			return 0, err
		}
		b, err := chooseWeightedSurplusBidAtFloor(int64(values[prior]), group, input.FloorMicroCPM, w)
		return b.Price, err
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if replay.Summary != got.Result.Summary {
		t.Fatal("evidence altered clearing")
	}
	var spend, previousWeight, maxStep, maxDeficit int64
	changes, saturated, traceIndex := 0, 0, 0
	for i, d := range replay.Decisions {
		w := weights[i]
		target := prefixBudget(cfg.BudgetNano, i, len(scenario))
		maxDeficit = max(maxDeficit, target-spend)
		if w == probabilityScale {
			saturated++
		}
		if i > 0 && w != previousWeight {
			changes++
			maxStep = max(maxStep, max(w-previousWeight, previousWeight-w))
		}
		previousWeight = w
		if i%feedbackTraceIntervalRequests == 0 {
			cp := got.Trace[traceIndex]
			if cp.CompletedRequests != i || cp.TargetNano != target || cp.SpentNano != spend || cp.NextWeightBPS == nil || *cp.NextWeightBPS != w ||
				cp.DeficitBPS != feedbackRatioBPS(target-spend, target) {
				t.Fatal("checkpoint differs from settled prefix", i, cp)
			}
			traceIndex++
		}
		spend += d.ChargeNano
		if spend > prefixBudget(cfg.BudgetNano, i+1, len(scenario)) {
			t.Fatal("hard prefix cap bypassed")
		}
	}
	if traceIndex != len(got.Trace)-1 {
		t.Fatal("unexpected trace length")
	}
	last := got.Trace[traceIndex]
	if last.CompletedRequests != cfg.Requests || last.TargetNano != cfg.BudgetNano || last.SpentNano != spend || last.NextWeightBPS != nil {
		t.Fatal("terminal evidence wrong", last)
	}
	if got.WeightChanges != changes || got.MaxWeightStepBPS != maxStep || got.FloorWeightRequests != saturated ||
		got.MaxPrefixDeficitNano != max(maxDeficit, cfg.BudgetNano-spend) ||
		got.UtilizationBPS != feedbackRatioBPS(spend, cfg.BudgetNano) || got.Attained99Percent != attainedBudget99(spend, cfg.BudgetNano) {
		t.Fatal("aggregate feedback evidence does not match replay")
	}
	again, err := summarizeBudgetFeedback(cfg, scenario, market, values, base, gain)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatal("feedback evidence non-deterministic", err)
	}
	// Zero gain is exactly the fixed policy, apart from strategy identity.
	fixed, err := summarizeBudgetWeighted(cfg, scenario, market, values, base)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := summarizeBudgetFeedback(cfg, scenario, market, values, base, 0)
	if err != nil {
		t.Fatal(err)
	}
	zero.Result.Strategy = fixed.Strategy
	if !reflect.DeepEqual(fixed, zero.Result) || zero.WeightChanges != 0 || zero.MaxWeightStepBPS != 0 {
		t.Fatal("zero gain is not the fixed-policy ablation")
	}
}

func TestFeedbackEvidenceRatioAndAttainmentBoundaries(t *testing.T) {
	for _, p := range []struct{ n, d, want int64 }{
		{0, 0, 0}, {math.MaxInt64, math.MaxInt64, 10000}, {math.MaxInt64 / 2, math.MaxInt64, 4999}, {1, 3, 3333},
	} {
		if got := feedbackRatioBPS(p.n, p.d); got != p.want {
			t.Fatalf("ratio %+v: %d", p, got)
		}
	}
	for _, p := range []struct {
		s, b int64
		want bool
	}{{0, 0, false}, {990, 1000, true}, {989, 1000, false}, {1000, 1000, true}, {1001, 1000, false}, {-1, 1000, false}} {
		if attainedBudget99(p.s, p.b) != p.want {
			t.Fatal("attainment", p)
		}
	}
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
		values[i] = 1_000_000
	}
	cfg.BudgetNano = 0
	got, err := summarizeBudgetFeedback(cfg, scenario, market, values, 480000, 64)
	if err != nil || got.Result.Summary.SpendNano != 0 || got.UtilizationBPS != 0 || got.Attained99Percent || got.WeightChanges != 0 {
		t.Fatal("zero-budget evidence invalid", err)
	}
	cfg.BudgetNano = math.MaxInt64
	got, err = summarizeBudgetFeedback(cfg, scenario, market, values, 480000, 64)
	if err != nil || got.Result.Summary.SpendNano > cfg.BudgetNano || got.UtilizationBPS != 0 || got.Attained99Percent ||
		got.MaxPrefixDeficitNano < 0 || got.Trace[len(got.Trace)-1].TargetNano != math.MaxInt64 {
		t.Fatal("max-budget evidence invalid", err)
	}
	cfg.Requests--
	if _, err := summarizeBudgetFeedback(cfg, scenario, market, values, 480000, 64); err == nil {
		t.Fatal("mismatched replay length accepted")
	}
}
