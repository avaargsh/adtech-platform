package simulator

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPairedReplay(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 1000
	first, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if first.ScenarioSHA256 != "449f744437cb89271168519c5f86574ade8071daab8981b0b67997dcf2ebf352" {
		t.Fatalf("v1 scenario drift: %s", first.ScenarioSHA256)
	}
	second, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) {
		t.Fatal("same configuration did not replay byte-for-byte")
	}
	if len(first.Results) != 2 || first.Results[0].Strategy != Fixed || first.Results[1].Strategy != ExpectedValue {
		t.Fatal("missing paired baselines")
	}
	for i, left := range first.Results[0].Decisions {
		right := first.Results[1].Decisions[i]
		if !reflect.DeepEqual(left.Traffic, right.Traffic) {
			t.Fatalf("unpaired request %d", i)
		}
		if left.WinnerID == CampaignID && right.WinnerID == CampaignID &&
			(left.Click != right.Click || left.Conversion != right.Conversion) {
			t.Fatalf("unpaired outcome %d", i)
		}
	}
	cfg.Seed++
	other, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if other.ScenarioSHA256 == first.ScenarioSHA256 {
		t.Fatal("seed did not change scenario")
	}
	cfg.Seed--
	cfg.BudgetNano = 0
	zero, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if zero.ScenarioSHA256 != first.ScenarioSHA256 {
		t.Fatal("budget changed exogenous traffic")
	}
	for _, result := range zero.Results {
		if result.Summary.SpendNano != 0 || result.Summary.Wins != 0 {
			t.Fatal("zero budget spent or won")
		}
	}
}

func TestFirstPriceBudgetAndEvents(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BudgetNano = 160
	cfg.FixedBidMicroCPM = 80
	traffic := []fixture{
		{Traffic: Traffic{RequestID: "r1", FloorMicroCPM: 50, Market: []MarketBid{{BidderID: "z", MicroCPM: 80}}}, Click: true, Conversion: true},
		{Traffic: Traffic{RequestID: "r2", FloorMicroCPM: 50, Market: []MarketBid{{BidderID: "a", MicroCPM: 80}}}, Click: true, Conversion: true},
		{Traffic: Traffic{RequestID: "r3", FloorMicroCPM: 80}, Click: true},
		{Traffic: Traffic{RequestID: "r4", FloorMicroCPM: 50}},
	}
	result, err := evaluate(cfg, Fixed, traffic)
	if err != nil {
		t.Fatal(err)
	}
	got := result.Decisions
	if got[0].WinnerID != CampaignID || got[0].ChargeNano != 80 || !got[0].Impression || !got[0].Click || !got[0].Conversion {
		t.Fatal("first-price tie or conversion wrong", got[0])
	}
	if got[1].WinnerID != "a" || got[1].ChargeNano != 0 || got[1].Impression || got[1].Click || got[1].Conversion {
		t.Fatal("competitor win must not bill or emit focal labels", got[1])
	}
	if got[2].WinnerID != CampaignID || got[2].ChargeNano != 80 || !got[2].Click || got[2].Conversion {
		t.Fatal("floor equality or conditional label wrong", got[2])
	}
	if !got[3].BudgetBlocked || got[3].WinnerID != "" || got[3].ChargeNano != 0 {
		t.Fatal("budget exhaustion must produce no fill", got[3])
	}
	s := result.Summary
	if s.Requests != 4 || s.Wins != 2 || s.NoFills != 1 || s.BudgetBlocked != 1 || s.Clicks != 2 || s.Conversions != 1 || s.SpendNano != 160 || s.RemainingNano != 0 || s.ValueNano != cfg.ConversionValueNano {
		t.Fatalf("unexpected totals: %+v", s)
	}
}

func TestValueUnitsAndValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ConversionValueNano = 100_000_000_000 // 100 currency units
	input := Traffic{PCTRBPS: 480, PCVRBPS: 500}
	if got := propose(cfg, ExpectedValue, input); got != 240_000_000 {
		t.Fatalf("want 240 micro-CPM currency units scaled by 1e6, got %d", got)
	}
	cfg.ConversionValueNano = MaxConversionValueNano
	if got := propose(cfg, ExpectedValue, Traffic{PCTRBPS: 10_000, PCVRBPS: 10_000}); int64(got) != MaxConversionValueNano {
		t.Fatalf("maximum probability/value overflow: %d", got)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.Requests = 0 },
		func(c *Config) { c.Requests = MaxRequests + 1 },
		func(c *Config) { c.BudgetNano = -1 },
		func(c *Config) { c.FixedBidMicroCPM = 0 },
		func(c *Config) { c.ConversionValueNano = MaxConversionValueNano + 1 },
	} {
		bad := DefaultConfig()
		change(&bad)
		if _, err := Run(bad); err == nil {
			t.Fatalf("accepted invalid config: %+v", bad)
		}
	}
}

func TestReportInvariants(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 500
	for _, seed := range []uint64{0, 1, 42, 999} {
		cfg.Seed = seed
		report, err := Run(cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, result := range report.Results {
			var spent int64
			var wins, clicks, conversions, noFills, blocked int
			seen := map[string]bool{}
			for _, d := range result.Decisions {
				if seen[d.Traffic.RequestID] || d.Traffic.RequestID == "" {
					t.Fatal("request identity missing or reused")
				}
				seen[d.Traffic.RequestID] = true
				if d.BudgetBlocked {
					blocked++
				}
				if d.WinnerID == "" {
					noFills++
				}
				if d.Conversion && !d.Click || d.Click && !d.Impression {
					t.Fatal("broken label chain")
				}
				if d.Impression != (d.WinnerID == CampaignID) {
					t.Fatal("incorrect impression")
				}
				if d.Impression {
					wins++
					if d.ChargeNano != int64(d.AdmittedMicroCPM) || d.AdmittedMicroCPM < d.Traffic.FloorMicroCPM {
						t.Fatal("incorrect first-price charge")
					}
				} else if d.ChargeNano != 0 {
					t.Fatal("loser charged")
				}
				if d.Click {
					clicks++
				}
				if d.Conversion {
					conversions++
				}
				spent += d.ChargeNano
				if spent > cfg.BudgetNano || d.RemainingNano != cfg.BudgetNano-spent {
					t.Fatal("budget invariant")
				}
			}
			s := result.Summary
			if s.SpendNano != spent || s.Wins != wins || s.Clicks != clicks || s.Conversions != conversions || s.NoFills != noFills ||
				s.BudgetBlocked != blocked || s.ValueNano != int64(conversions)*cfg.ConversionValueNano || s.Requests != cfg.Requests {
				t.Fatal("summary not reconcilable with decisions")
			}
		}
	}
}

// A caller may annotate one policy's report after Run without changing
// the other policy's paired market evidence.
func TestPairedMarketEvidenceIsIndependent(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 2
	report, err := Run(cfg)
	if err != nil {
		t.Fatal(err)
	}
	left, right := &report.Results[0].Decisions[0], &report.Results[1].Decisions[0]
	before := append([]MarketBid(nil), right.Traffic.Market...)
	left.Traffic.Market[0].BidderID = "annotated"
	left.Traffic.Market[0].MicroCPM++
	if !reflect.DeepEqual(right.Traffic.Market, before) {
		t.Fatal("one policy mutated the other policy's market evidence")
	}
}
