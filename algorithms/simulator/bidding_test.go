package simulator

import (
	"math"
	"reflect"
	"testing"
)

func TestLearnedBidPairedPacing(t *testing.T) {
	cfg := contextConfig()
	cfg.BudgetNano = 10_000_000_000
	cfg.FixedBidMicroCPM = 400000
	for _, seed := range []uint64{43, 999} {
		exp, err := RunBidExperiment(cfg, seed)
		if err != nil {
			t.Fatal(err)
		}
		if exp.Training.Seed == exp.Config.Seed || exp.Training.ScenarioSHA256 == exp.ScenarioSHA256 || len(exp.Results) != 4 || len(exp.Model.Groups) != 6 {
			t.Fatal("invalid model provenance or policies")
		}
		b, err := RunBidExperiment(cfg, seed)
		if err != nil || !reflect.DeepEqual(exp, b) {
			t.Fatal("experiment replay drift", err)
		}
		baseline, err := Run(exp.Config)
		if err != nil || !reflect.DeepEqual(exp.Results[:2], baseline.Results) {
			t.Fatal("baseline replay changed", err)
		}
		for k, r := range exp.Results {
			var spent int64
			var pacing int
			for i, d := range r.Decisions {
				if !reflect.DeepEqual(d.Traffic, exp.Results[0].Decisions[i].Traffic) {
					t.Fatal("unpaired traffic", k, i)
				}
				if k >= 2 && d.CandidateMicroCPM != exp.Results[2].Decisions[i].CandidateMicroCPM {
					t.Fatal("pacing changed model prediction")
				}
				if d.PacingBlocked {
					pacing++
					if d.AdmittedMicroCPM != 0 || d.Impression || d.ChargeNano != 0 || d.BudgetBlocked {
						t.Fatal("pacing block mutated spend or budget status")
					}
				}
				spent += d.ChargeNano
				if spent > cfg.BudgetNano || d.RemainingNano != cfg.BudgetNano-spent || k == 3 && spent > prefixBudget(cfg.BudgetNano, i+1, cfg.Requests) {
					t.Fatal("budget envelope violation", k, i)
				}
			}
			if spent != r.Summary.SpendNano || pacing != r.Summary.PacingBlocked {
				t.Fatal("summary mismatch")
			}
		}
		if exp.Results[3].Summary.PacingBlocked == 0 {
			t.Fatal("pacing not exercised")
		}
	}
	if _, err := RunBidExperiment(cfg, cfg.Seed); err == nil {
		t.Fatal("same seed accepted")
	}
	cfg.BudgetNano = 0
	exp, err := RunBidExperiment(cfg, 43)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range exp.Results {
		if r.Summary.SpendNano != 0 || r.Summary.Wins != 0 {
			t.Fatal("zero budget spent")
		}
	}
	cfg.Requests = 5
	if _, err := RunBidExperiment(cfg, 43); err == nil {
		t.Fatal("insufficient train support accepted")
	}
}

func TestPrefixBudgetBounds(t *testing.T) {
	for _, budget := range []int64{0, 1, 19, math.MaxInt64} {
		last := int64(0)
		for n := 1; n <= 10000; n++ {
			v := prefixBudget(budget, n, 10000)
			if v < last || v > budget {
				t.Fatal("prefix overflow or nonmonotonic", budget, n, v)
			}
			last = v
		}
		if last != budget {
			t.Fatal("not exact at end")
		}
	}
}

func TestModelBidIgnoresOracleAndOutcomes(t *testing.T) {
	cfg := contextConfig()
	exp, err := RunBidExperiment(cfg, 43)
	if err != nil {
		t.Fatal(err)
	}
	scenario := generate(43, 1000)
	addContext(43, scenario)
	a, err := evaluateModel(cfg, LearnedValue, scenario, exp.Model, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := range scenario {
		scenario[i].Traffic.PCTRBPS = 0
		scenario[i].Traffic.PCVRBPS = 0
		scenario[i].Click = false
		scenario[i].Conversion = false
	}
	b, err := evaluateModel(cfg, LearnedValue, scenario, exp.Model, false)
	if err != nil {
		t.Fatal(err)
	}
	for i := range a.Decisions {
		if a.Decisions[i].CandidateMicroCPM != b.Decisions[i].CandidateMicroCPM || a.Decisions[i].ChargeNano != b.Decisions[i].ChargeNano {
			t.Fatal("oracle affected proposal or charge", i)
		}
	}
	scenario[0].Traffic.Context = nil
	if _, err := evaluateModel(cfg, LearnedValue, scenario, exp.Model, false); err == nil {
		t.Fatal("missing context accepted")
	}
}
