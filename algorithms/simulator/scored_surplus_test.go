package simulator

import (
	"reflect"
	"testing"
)

func TestScoredSurplusPrebidFeaturesAndFloor(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Requests = 2
	cfg.BudgetNano = 100
	cfg.ConversionValueNano = 100
	context := ObservableContext{Placement: "banner", Device: "mobile"}
	market := []MarketGroup{{Context: context, Observations: 10, Points: []MarketPoint{
		{Quantile: 50, Price: 20, Wins: 5}, {Quantile: 100, Price: 50, Wins: 10},
	}}}
	input := []fixture{{Traffic: Traffic{Context: &context, RequestID: "r1", FloorMicroCPM: 30}},
		{Traffic: Traffic{Context: &context, RequestID: "r2", FloorMicroCPM: 60}}}
	var calls []PrebidFeatures
	score := func(f PrebidFeatures) (int64, int64, error) { calls = append(calls, f); return 10000, 10000, nil }
	r, err := summarizeScoredSurplus(cfg, input, market, score)
	if err != nil {
		t.Fatal(err)
	}
	want := []PrebidFeatures{{Context: context, FloorMicroCPM: 30}, {Context: context, FloorMicroCPM: 60}}
	if !reflect.DeepEqual(calls, want) || r.WinMetrics.N != 1 || r.Summary.Wins != 1 || r.Summary.SpendNano != 50 {
		t.Fatalf("unexpected features or floor gate: %+v %+v", calls, r)
	}
	// Changing latent outcomes, oracle rates and current market must not
	// affect the typed input seen by the response model.
	input[0].Click = true
	input[0].Conversion = true
	input[0].Traffic.PCTRBPS = 9000
	input[0].Traffic.PCVRBPS = 9000
	input[0].Traffic.Market = []MarketBid{{BidderID: "competitor", MicroCPM: 100}}
	calls = nil
	_, err = summarizeScoredSurplus(cfg, input, market, score)
	if err != nil || !reflect.DeepEqual(calls, want) {
		t.Fatal("post-auction information reached scorer", err, calls)
	}
	_, err = summarizeScoredSurplus(cfg, input, market, func(PrebidFeatures) (int64, int64, error) { return 10001, 10000, nil })
	if err == nil {
		t.Fatal("invalid scorer output accepted")
	}
}
