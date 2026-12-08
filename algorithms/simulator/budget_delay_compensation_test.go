package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestAlignedFeedbackUsesObservedTargetWithoutFutureCharges(t *testing.T) {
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
	const base int64 = 480000
	c := BudgetStableConfig{Gain: 64, IntervalRequests: 25, MaxStepBPS: 20000, DeadbandBPS: 5}
	for _, delay := range []int{0, 1, 100, MaxRequests} {
		got, err := summarizeAlignedFeedback(cfg, scenario, values, market, base, delay, c)
		if err != nil {
			t.Fatal(err)
		}
		var prefixes, weights []int64
		w := base
		replay, err := evaluatePolicyWithSpend(cfg, BudgetAlignedFeedbackPaced, scenario, func(input Traffic, prior, actual int64) (auction.Price, error) {
			prefixes = append(prefixes, actual)
			through := max(0, int(prior)-delay)
			observed := prefixes[through]
			target := prefixBudget(cfg.BudgetNano, through, cfg.Requests)
			// Independent reproduction of the controller's integer math.
			// No current spend or current target contributes to desired.
			if prior > 0 && prior%25 == 0 {
				gap := feedbackRatioBPS(target-observed, target)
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
			g, err := conditionalMarketGroup(market, input)
			if err != nil {
				return 0, err
			}
			bid, err := chooseWeightedSurplusBidAtFloor(int64(values[prior]), g, input.FloorMicroCPM, w)
			return bid.Price, err
		}, true)
		if err != nil || replay.Summary != got.Feedback.Result.Summary {
			t.Fatal("aligned independent replay mismatch", delay, err)
		}
		var actual, maxStep int64
		changes, checkpoint := 0, 0
		for i, d := range replay.Decisions {
			if prefixes[i] != actual || weights[i] < probabilityScale || weights[i] > base {
				t.Fatal("invalid actual or multiplier", delay, i)
			}
			if i > 0 && weights[i] != weights[i-1] {
				if i%25 != 0 {
					t.Fatal("changed outside window", delay, i)
				}
				changes++
				maxStep = max(maxStep, max(weights[i]-weights[i-1], weights[i-1]-weights[i]))
			}
			if i%feedbackTraceIntervalRequests == 0 {
				cp := got.Feedback.Trace[checkpoint]
				obs := got.ObservationTrace[checkpoint]
				through := max(0, i-delay)
				if cp.CompletedRequests != i || cp.SpentNano != actual || cp.NextWeightBPS == nil || *cp.NextWeightBPS != weights[i] ||
					obs.CompletedRequests != i || obs.ObservedThroughRequests != through || obs.ObservedSpendNano != prefixes[through] ||
					obs.ObservedTargetNano != prefixBudget(cfg.BudgetNano, through, cfg.Requests) {
					t.Fatal("wrong aligned trace", delay, i)
				}
				checkpoint++
			}
			actual += d.ChargeNano
			if actual > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) {
				t.Fatal("actual prefix cap bypassed", delay, i)
			}
		}
		prefixes = append(prefixes, actual)
		terminal := got.ObservationTrace[checkpoint]
		through := max(0, cfg.Requests-delay)
		if checkpoint != len(got.ObservationTrace)-1 || terminal.CompletedRequests != cfg.Requests ||
			terminal.ObservedThroughRequests != through || terminal.ObservedSpendNano != prefixes[through] ||
			terminal.ObservedTargetNano != prefixBudget(cfg.BudgetNano, through, cfg.Requests) ||
			changes != got.Feedback.WeightChanges || maxStep != got.Feedback.MaxWeightStepBPS || maxStep > c.MaxStepBPS {
			t.Fatal("invalid terminal or aggregate evidence", delay)
		}
		if delay == 0 {
			ordinary, err := summarizeStableBudgetFeedback(cfg, scenario, market, values, base, c)
			got.Feedback.Result.Strategy = ordinary.Result.Strategy
			if err != nil || !reflect.DeepEqual(ordinary, got.Feedback) {
				t.Fatal("zero lag not ordinary control", err)
			}
		}
		if delay >= cfg.Requests {
			static, err := summarizeBudgetFeedback(cfg, scenario, market, values, base, 0)
			got.Feedback.Result.Strategy = static.Result.Strategy
			if err != nil || !reflect.DeepEqual(static, got.Feedback) || terminal.ObservedSpendNano != 0 {
				t.Fatal("no observed prefix should stay at anchor", err)
			}
		}
	}
}

func TestDelayCompensationAuditRejectsUnmatchedOrInsufficientRecovery(t *testing.T) {
	makeResult := func(conv int, spend int64) BudgetFeedbackResult {
		return BudgetFeedbackResult{Result: SurplusPolicyResult{Summary: Summary{Conversions: conv, SpendNano: spend}},
			Attained99Percent: attainedBudget99(spend, 10000)}
	}
	delayed, zeroLag := makeResult(50, 10000), makeResult(100, 10000)
	for _, tc := range []struct {
		result BudgetFeedbackResult
		want   bool
	}{
		{makeResult(95, 9900), true},
		{makeResult(94, 9900), false},
		{makeResult(95, 9899), false},
		{makeResult(50, 10000), false},
		{makeResult(100, 0), false},
	} {
		a, cd, cz := assessDelayCompensation(delayed, tc.result, zeroLag)
		if a.Passed != tc.want || a.ComparableToDelayed != cd.Comparable || a.ComparableToZeroLag != cz.Comparable {
			t.Fatal("bad delay assessment", tc, a)
		}
	}
	zero := BudgetFeedbackResult{}
	a, _, _ := assessDelayCompensation(zero, zero, zero)
	if a.Passed || a.ComparableToDelayed || a.ComparableToZeroLag {
		t.Fatal("zero spend falsely accepted", a)
	}
}
