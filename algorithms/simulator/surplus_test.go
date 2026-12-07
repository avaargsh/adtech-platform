package simulator

import (
	"reflect"
	"testing"
)

func TestChooseSurplusBidMaximizesExpectedSurplus(t *testing.T) {
	group := MarketGroup{
		Context: ObservableContext{Placement: "banner", Device: "mobile"},
		Observations: 10,
		Points: []MarketPoint{
			{Quantile: 10, Price: 10, Wins: 1},
			{Quantile: 50, Price: 50, Wins: 5},
			{Quantile: 90, Price: 90, Wins: 9},
		},
	}
	got, err := chooseSurplusBid(100, group)
	if err != nil {
		t.Fatal(err)
	}
	if got.Quantile != 50 || got.Price != 50 || got.WinProbabilityBPS != 5000 || got.ExpectedSurplusNano != 25 {
		t.Fatalf("unexpected expected-surplus choice: %+v", got)
	}
}

func TestChooseSurplusBidUsesLowerBidForEqualUtility(t *testing.T) {
	group := MarketGroup{
		Context: ObservableContext{Placement: "banner", Device: "desktop"},
		Observations: 10,
		Points: []MarketPoint{
			{Quantile: 10, Price: 10, Wins: 1},
			{Quantile: 50, Price: 82, Wins: 5},
			{Quantile: 90, Price: 100, Wins: 10},
		},
	}
	got, err := chooseSurplusBid(100, group)
	if err != nil {
		t.Fatal(err)
	}
	if got.Quantile != 10 || got.Price != 10 || got.ExpectedSurplusNano != 9 {
		t.Fatalf("equal utility must choose the lower bid: %+v", got)
	}
}

func TestChooseSurplusBidAbstainsWithoutPositiveSurplus(t *testing.T) {
	group := MarketGroup{
		Context: ObservableContext{Placement: "native", Device: "mobile"},
		Observations: 10,
		Points: []MarketPoint{
			{Quantile: 10, Price: 20, Wins: 5},
			{Quantile: 50, Price: 30, Wins: 10},
		},
	}
	got, err := chooseSurplusBid(20, group)
	if err != nil {
		t.Fatal(err)
	}
	if got.Price != 0 || got.ExpectedSurplusNano != 0 || got.WinProbabilityBPS != 0 {
		t.Fatalf("non-positive surplus must abstain: %+v", got)
	}
}

func TestChooseSurplusBidRejectsMalformedMarketCurve(t *testing.T) {
	valid := MarketGroup{
		Context: ObservableContext{Placement: "video", Device: "mobile"},
		Observations: 10,
		Points: []MarketPoint{
			{Quantile: 10, Price: 10, Wins: 1},
			{Quantile: 50, Price: 50, Wins: 5},
		},
	}
	cases := map[string]MarketGroup{
		"zero observations": {Context: valid.Context, Points: valid.Points},
		"empty points": {Context: valid.Context, Observations: 10},
		"unknown context": {Context: ObservableContext{Placement: "other", Device: "mobile"}, Observations: 10, Points: valid.Points},
		"negative price": {Context: valid.Context, Observations: 10, Points: []MarketPoint{{Quantile: 10, Price: -1, Wins: 1}}},
		"wins exceed observations": {Context: valid.Context, Observations: 10, Points: []MarketPoint{{Quantile: 10, Price: 10, Wins: 11}}},
		"descending price": {Context: valid.Context, Observations: 10, Points: []MarketPoint{{Quantile: 10, Price: 20, Wins: 2}, {Quantile: 50, Price: 10, Wins: 5}}},
		"descending wins": {Context: valid.Context, Observations: 10, Points: []MarketPoint{{Quantile: 10, Price: 10, Wins: 5}, {Quantile: 50, Price: 20, Wins: 4}}},
		"duplicate quantile": {Context: valid.Context, Observations: 10, Points: []MarketPoint{{Quantile: 10, Price: 10, Wins: 1}, {Quantile: 10, Price: 20, Wins: 2}}},
	}
	for name, group := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := chooseSurplusBid(100, group); err == nil || got.Price != 0 {
				t.Fatalf("malformed market curve accepted: %+v, %v", got, err)
			}
		})
	}
}

func TestSummarizeWinMetrics(t *testing.T) {
	got, err := summarizeWinMetrics([]int64{1000, 5000, 9000, 10000}, []bool{false, true, false, true})
	if err != nil {
		t.Fatal(err)
	}
	if got.N != 4 || got.Wins != 2 || len(got.Bins) != 3 {
		t.Fatalf("unexpected win metrics: %+v", got)
	}
	if got.Brier < 0.267499 || got.Brier > 0.267501 || got.ECE < 0.374999 || got.ECE > 0.375001 {
		t.Fatalf("unexpected calibration metrics: %+v", got)
	}
	if empty, err := summarizeWinMetrics(nil, nil); err != nil || empty.N != 0 {
		t.Fatalf("empty admitted cohort should be represented explicitly: %+v %v", empty, err)
	}
}

func TestRunMarketSurplusExperimentIsFrozenAndReproducible(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000

	got, err := RunMarketSurplusExperiment(cfg, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	again, err := RunMarketSurplusExperiment(cfg, 101, 202)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("market-surplus experiment is not deterministic: %v", err)
	}
	other, err := RunMarketSurplusExperiment(cfg, 101, 303)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Base.Training, other.Base.Training) ||
		!reflect.DeepEqual(got.Base.Model, other.Base.Model) ||
		!reflect.DeepEqual(got.Base.Market, other.Base.Market) ||
		!reflect.DeepEqual(got.Base.Validation, other.Base.Validation) ||
		got.Base.Evaluation.ScenarioSHA256 == other.Base.Evaluation.ScenarioSHA256 {
		t.Fatal("evaluation seed changed training or validation evidence")
	}
	for name, result := range map[string]SurplusPolicyResult{"validation": got.Validation, "evaluation": got.Evaluation} {
		if result.Strategy != MarketSurplusPaced || result.WinMetrics.N == 0 ||
			result.Summary.SpendNano+result.Summary.RemainingNano != cfg.BudgetNano ||
			result.ExpectedSurplusNano < 0 {
			t.Fatalf("invalid %s result: %+v", name, result)
		}
	}
	if got.SpendComparisonToMarket.Reference != MarketPaced || got.SpendComparisonToPaced.Reference != PacedValue {
		t.Fatalf("missing baseline spend comparisons: %+v", got)
	}
	if got.Base.Training.Seed != cfg.Seed || got.Base.Validation.Seed != 101 || got.Base.Evaluation.Seed != 202 {
		t.Fatalf("incorrect experiment provenance: %+v", got.Base)
	}
}

func TestSurplusProposalIgnoresCurrentMarketFloorAndOutcomes(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 10000
	cfg.BudgetNano = 3_000_000_000
	exp, err := RunMarketExperiment(cfg, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	evalCfg := cfg
	evalCfg.Seed = 202
	scenario, _, _, err := scenarioForConfig(evalCfg)
	if err != nil {
		t.Fatal(err)
	}
	before, err := evaluateSurplus(evalCfg, scenario, exp.Model, exp.Market)
	if err != nil {
		t.Fatal(err)
	}
	for i := range scenario {
		scenario[i].Traffic.Market = nil
		scenario[i].Traffic.FloorMicroCPM = 0
		scenario[i].Traffic.PCTRBPS = 0
		scenario[i].Traffic.PCVRBPS = 0
		scenario[i].Click = !scenario[i].Click
		scenario[i].Conversion = !scenario[i].Conversion
	}
	after, err := evaluateSurplus(evalCfg, scenario, exp.Model, exp.Market)
	if err != nil {
		t.Fatal(err)
	}
	for i := range before.Decisions {
		if before.Decisions[i].CandidateMicroCPM != after.Decisions[i].CandidateMicroCPM {
			t.Fatalf("current market, floor or outcome leaked into proposal at request %d", i)
		}
	}
}

func TestRunMarketSurplusExperimentRejectsOverlappingSeeds(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ScenarioVersion = ContextVersion
	cfg.Requests = 5000
	for _, seeds := range [][2]uint64{{42, 202}, {101, 101}} {
		if _, err := RunMarketSurplusExperiment(cfg, seeds[0], seeds[1]); err == nil {
			t.Fatalf("overlapping seeds accepted: %v", seeds)
		}
	}
}
