package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestWeightedSurplusCostAndFloor(t *testing.T) {
	g := MarketGroup{Context: ObservableContext{Placement: "banner", Device: "mobile"}, Observations: 10,
		Points: []MarketPoint{{Quantile: 20, Price: 10, Wins: 2}, {Quantile: 50, Price: 25, Wins: 5}, {Quantile: 100, Price: 50, Wins: 10}}}
	// With cost=1, 50 wins; with cost=2, 25 wins; floor 26 then
	// excludes 25 and the remaining price has zero weighted utility.
	for _, c := range []struct {
		weight      int64
		floor, want auction.Price
	}{
		{10_000, 0, 50}, {20_000, 0, 25}, {20_000, 26, 0}, {1280000, 0, 0},
	} {
		s, err := chooseWeightedSurplusBidAtFloor(100, g, c.floor, c.weight)
		if err != nil || s.Price != c.want {
			t.Fatalf("cost/floor %+v: %+v %v", c, s, err)
		}
		if s.Price > 0 {
			// Report economic surplus, not the penalized selection objective.
			for _, p := range g.Points {
				if p.Price == s.Price && (100-int64(p.Price))*int64(p.Wins)/10 != s.ExpectedSurplusNano {
					t.Fatal("misreported surplus")
				}
			}
		}
	}
	for _, invalid := range []int64{-1, 9999, MaxCostWeightBPS + 1} {
		if _, err := chooseWeightedSurplusBidAtFloor(100, g, 0, invalid); err == nil {
			t.Fatal("invalid cost weight accepted")
		}
	}
	g.Points = []MarketPoint{{Quantile: 100, Price: auction.Price(MaxConversionValueNano - 1), Wins: 10}}
	for _, weight := range []int64{10_000, MaxCostWeightBPS} {
		s, err := chooseWeightedSurplusBidAtFloor(MaxConversionValueNano, g, 0, weight)
		if err != nil || (weight == 10_000 && s.ExpectedSurplusNano != 1) || (weight == MaxCostWeightBPS && s.Price != 0) {
			t.Fatalf("large bound failed: %+v %v", s, err)
		}
	}
}

func TestConditionalMarketBandsAndTrainingPrefix(t *testing.T) {
	for _, c := range []struct {
		floor auction.Price
		want  int
	}{{-1, -1}, {0, 0}, {299999, 0}, {300000, 1}, {499999, 1}, {500000, 2}, {699999, 2}, {700000, 3}, {900000, 3}} {
		if floorBand(c.floor) != c.want {
			t.Fatal("incorrect floor band", c)
		}
	}
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5000
	s, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Requests * 3 / 5
	groups, err := fitConditionalMarket(s[:n])
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 24 {
		t.Fatalf("expected 24 context/floor groups, got %d", len(groups))
	}
	count := 0
	for _, g := range groups {
		count += g.Observations
		if len(g.Points) != 20 || g.Points[len(g.Points)-1].Wins != g.Observations {
			t.Fatal("incomplete empirical curve")
		}
		for _, p := range g.Points {
			if p.Price < g.FloorMin {
				t.Fatal("threshold below historical floor band")
			}
		}
	}
	if count != n {
		t.Fatal("market not fitted on all train rows")
	}
	for i := n; i < len(s); i++ {
		s[i].Traffic.Context = nil
		s[i].Traffic.Market = nil
		s[i].Traffic.FloorMicroCPM = -1
	}
	again, err := fitConditionalMarket(s[:n])
	if err != nil || !reflect.DeepEqual(groups, again) {
		t.Fatal("nontraining data changed market", err)
	}
	if _, err := fitConditionalMarket(s[:1]); err == nil {
		t.Fatal("sparse market accepted")
	}
	for _, f := range s[:n] {
		g, err := conditionalMarketGroup(groups, f.Traffic)
		if err != nil || g.Context != *f.Traffic.Context {
			t.Fatal("bad lookup", err)
		}
	}
}

func TestWeightSelectionDeterministicConversionSpendTie(t *testing.T) {
	input := []BudgetWeightCandidate{
		{CostWeightBPS: 20000, Summary: Summary{Conversions: 12, SpendNano: 99}},
		{CostWeightBPS: 10000, Summary: Summary{Conversions: 12, SpendNano: 99}},
		{CostWeightBPS: 40000, Summary: Summary{Conversions: 12, SpendNano: 98}},
		{CostWeightBPS: 80000, Summary: Summary{Conversions: 11, SpendNano: 90}},
	}
	if selectCostWeight(input) != 2 {
		t.Fatal("must select max conversions then lower spend")
	}
	if selectCostWeight(input[:2]) != 1 {
		t.Fatal("must prefer lower weight on exact tie")
	}
}

func TestFeedbackWeightBoundsAndCausality(t *testing.T) {
	const base = int64(480000)
	for _, c := range []struct{ target, spent, gain, want int64 }{
		{0, 0, 16, base}, {100000, 100000, 16, base},
		{100000, 99000, 4, 461200}, {100000, 90000, 16, probabilityScale},
		{100000, 0, 0, base}, {9223372036854775807, 0, 1024, probabilityScale},
	} {
		if got := feedbackWeight(base, c.gain, c.target, c.spent); got != c.want {
			t.Fatalf("feedback %+v: got %d", c, got)
		}
	}
}

func TestFeedbackSelectionPrefersComparableSpendThenConversions(t *testing.T) {
	candidates := []BudgetFeedbackCandidate{
		{Gain: 0, Summary: Summary{SpendNano: 900, Conversions: 99}},
		{Gain: 4, Summary: Summary{SpendNano: 990, Conversions: 20}},
		{Gain: 16, Summary: Summary{SpendNano: 999, Conversions: 21}},
		{Gain: 64, Summary: Summary{SpendNano: 1000, Conversions: 21}},
	}
	if selectFeedback(candidates, 1000) != 2 {
		t.Fatal("must select comparable spend then conversions and lower spend")
	}
	if selectFeedback(candidates[:1], 1000) != 0 {
		t.Fatal("must retain best attainable spend")
	}
	if selectFeedback(candidates[:2], 2000) != 1 {
		t.Fatal("fallback must prioritize spend attainment")
	}
}

func TestFeedbackOnlySeesSettledPrefix(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5000
	scenario, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var previousSpend int64
	var observed []int64
	seen := 0
	r, err := evaluatePolicyWithSpend(cfg, BudgetFeedbackPaced, scenario, func(_ Traffic, prior, spent int64) (auction.Price, error) {
		if prior != int64(seen) || spent < previousSpend || spent > prefixBudget(cfg.BudgetNano, seen, len(scenario)) {
			t.Fatal("future or invalid budget state")
		}
		previousSpend = spent
		observed = append(observed, spent)
		seen++
		return 400000, nil
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	var settled int64
	for i, d := range r.Decisions {
		if observed[i] != settled {
			t.Fatal("proposal saw current or future charge")
		}
		settled += d.ChargeNano
	}
	if seen != cfg.Requests || r.Summary.SpendNano > cfg.BudgetNano {
		t.Fatal("invalid replay")
	}
}

func TestAblationEfficiencyUndefinedDenominators(t *testing.T) {
	for _, c := range []struct {
		s         Summary
		cap       int64
		cpa, roas bool
	}{
		{Summary{}, 0, false, false},
		{Summary{SpendNano: 50}, 100, false, true},
		{Summary{SpendNano: 60, Conversions: 3, ValueNano: 300}, 100, true, true},
	} {
		got := ablationMetrics(c.s, c.cap)
		if (got.CPANano != nil) != c.cpa || (got.ROAS != nil) != c.roas {
			t.Fatal("undefined denominator mishandled", got)
		}
		if c.cpa && *got.CPANano != 20 || c.roas && c.s.Conversions > 0 && *got.ROAS != 5 {
			t.Fatal("incorrect ratio", got)
		}
	}
}

func TestAblationMarketGridOnly(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5000
	f, _, _, err := scenarioForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Requests * 3 / 5
	base, err := fitMarket(f[:n])
	if err != nil {
		t.Fatal(err)
	}
	fitted, err := fitBudgetAblationMarkets(f[:n])
	if err != nil {
		t.Fatal(err)
	}
	if len(base) != len(fitted.fine) || fitted.coarseSHA == fitted.fineSHA {
		t.Fatal("invalid grid refinement")
	}
	for i, g := range base {
		fine := fitted.fine[i]
		if g.Context != fine.Context || g.Observations != fine.Observations {
			t.Fatal("refinement altered groups or observations")
		}
		for _, p := range g.Points {
			found := false
			for _, q := range fine.Points {
				if p == q {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("refinement changed shared quantile", p)
			}
		}
	}
	for i := n; i < len(f); i++ {
		f[i].Traffic.Context = nil
		f[i].Traffic.Market = nil
	}
	again, err := fitBudgetAblationMarkets(f[:n])
	if err != nil || !reflect.DeepEqual(fitted, again) {
		t.Fatal("holdout rows influenced both grid fits", err)
	}
}
