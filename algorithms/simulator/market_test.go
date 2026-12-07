package simulator

import (
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestMarketThresholdMatchesClearing(t *testing.T) {
	for _, traffic := range []Traffic{
		{FloorMicroCPM: 100, Market: []MarketBid{{BidderID: "competitor-a", MicroCPM: 120}}},
		{FloorMicroCPM: 100, Market: []MarketBid{{BidderID: "aaa", MicroCPM: 120}}},
		{FloorMicroCPM: 200, Market: []MarketBid{{BidderID: "aaa", MicroCPM: 120}}},
		{FloorMicroCPM: 0},
	} {
		threshold, err := winningThreshold(traffic)
		if err != nil {
			t.Fatal(err)
		}
		for _, price := range []auction.Price{threshold - 1, threshold, threshold + 1} {
			bids := []auction.Bid{{BidderID: CampaignID, BidID: "x", Currency: "CNY", Price: price}}
			for _, m := range traffic.Market {
				bids = append(bids, auction.Bid{BidderID: m.BidderID, BidID: "x", Currency: "CNY", Price: m.MicroCPM})
			}
			w, ok, err := auction.Clear(auction.Request{Currency: "CNY", Floor: traffic.FloorMicroCPM}, bids)
			if err != nil || (ok && w.BidderID == CampaignID) != (price >= threshold) {
				t.Fatal("threshold disagrees with clearing", traffic, price, threshold, err)
			}
		}
	}
}

func TestMarketExperimentSelectionAndIsolation(t *testing.T) {
	cfg := contextConfig()
	cfg.BudgetNano = 3_000_000_000
	a, err := RunMarketExperiment(cfg, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunMarketExperiment(cfg, 101, 303)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Training, b.Training) || !reflect.DeepEqual(a.Model, b.Model) || !reflect.DeepEqual(a.Market, b.Market) || !reflect.DeepEqual(a.Validation, b.Validation) || a.SelectedQuantile != b.SelectedQuantile || a.Evaluation.ScenarioSHA256 == b.Evaluation.ScenarioSHA256 {
		t.Fatal("holdout changed fitted or selected policy")
	}
	again, err := RunMarketExperiment(cfg, 101, 202)
	if err != nil || !reflect.DeepEqual(a, again) {
		t.Fatal("market experiment not reproducible", err)
	}
	if len(a.Market) != 6 || len(a.ValidationCandidates) != 6 || len(a.Results) != 3 {
		t.Fatal("missing policies or groups")
	}
	for _, g := range a.Market {
		prev := auction.Price(0)
		for _, q := range g.Points {
			if q.Price < prev || q.Wins <= 0 || q.Wins > g.Observations {
				t.Fatal("invalid empirical distribution", g)
			}
			prev = q.Price
		}
	}
	for _, r := range a.Results {
		if r.Summary.SpendNano+r.Summary.RemainingNano != cfg.BudgetNano {
			t.Fatal("budget mismatch")
		}
		if r.Strategy == MarketPaced && r.QuarterSpendNano > prefixBudget(cfg.BudgetNano, cfg.Requests/4, cfg.Requests) {
			t.Fatal("prefix cap exceeded")
		}
	}
	for _, seeds := range [][2]uint64{{42, 202}, {101, 42}, {101, 101}} {
		if _, err := RunMarketExperiment(cfg, seeds[0], seeds[1]); err == nil {
			t.Fatal("overlapping seeds accepted", seeds)
		}
	}
}

func TestSpendMatch(t *testing.T) {
	for _, x := range []struct {
		a, b int64
		want bool
	}{{0, 0, false}, {1000, 1010, true}, {1000, 1011, false}, {1000, 1000, true}, {0, 1, false}} {
		got := compareSpend(Summary{SpendNano: x.a, Conversions: 1}, Summary{SpendNano: x.b, Conversions: 3})
		if got.Comparable != x.want || (got.ConversionDelta != nil) != x.want {
			t.Fatal("spend match mismatch", x, got)
		}
	}
}

func TestMarketProposalUsesFrozenContextOnly(t *testing.T) {
	cfg := contextConfig()
	exp, err := RunMarketExperiment(cfg, 101, 202)
	if err != nil {
		t.Fatal(err)
	}
	scenario := generate(202, 1000)
	addContext(202, scenario)
	a, err := evaluateMarket(cfg, scenario, exp.Model, exp.Market, exp.SelectedQuantile)
	if err != nil {
		t.Fatal(err)
	}
	for i := range scenario {
		scenario[i].Traffic.PCTRBPS = 0
		scenario[i].Traffic.PCVRBPS = 0
		scenario[i].Traffic.Market = nil
		scenario[i].Traffic.FloorMicroCPM = 0
		scenario[i].Click = false
		scenario[i].Conversion = false
	}
	b, err := evaluateMarket(cfg, scenario, exp.Model, exp.Market, exp.SelectedQuantile)
	if err != nil {
		t.Fatal(err)
	}
	for i := range a.Decisions {
		if a.Decisions[i].CandidateMicroCPM != b.Decisions[i].CandidateMicroCPM {
			t.Fatal("current market/outcome leaked", i)
		}
		value, err := exp.Model.candidate(a.Decisions[i].Traffic.Context, cfg.ConversionValueNano)
		if err != nil || a.Decisions[i].CandidateMicroCPM > value {
			t.Fatal("bid exceeds modeled value")
		}
	}
}

func TestMarketSelectionTieAndInvalidThreshold(t *testing.T) {
	candidates := []MarketValidationCandidate{
		{Quantile: 90, Summary: Summary{Conversions: 3, SpendNano: 10}},
		{Quantile: 75, Summary: Summary{Conversions: 3, SpendNano: 8}},
		{Quantile: 50, Summary: Summary{Conversions: 3, SpendNano: 8}},
		{Quantile: 10, Summary: Summary{Conversions: 2, SpendNano: 1}},
	}
	if got := chooseMarketQuantile(candidates); got != 50 {
		t.Fatal("selection tie order", got)
	}
	for _, bad := range []Traffic{
		{FloorMicroCPM: -1},
		{Market: []MarketBid{{BidderID: CampaignID, MicroCPM: 1}}},
		{Market: []MarketBid{{BidderID: "a", MicroCPM: 1}, {BidderID: "a", MicroCPM: 0}}},
		{Market: []MarketBid{{BidderID: "a", MicroCPM: auction.Price(1<<63 - 1)}}},
	} {
		if _, err := winningThreshold(bad); err == nil {
			t.Fatal("invalid historical market accepted", bad)
		}
	}
}
