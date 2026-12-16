package demoview

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPreviewTradeKey(t *testing.T) {
	for _, bad := range []string{"", " a", "a ", "a\x00b", strings.Repeat("x", 129), string([]byte{0xff})} {
		if validTradeKey(bad) {
			t.Fatalf("accepted invalid identity %q", bad)
		}
	}
	for _, good := range []string{"auction-1", "广告-1", strings.Repeat("x", 128)} {
		if !validTradeKey(good) {
			t.Fatalf("rejected valid identity %q", good)
		}
	}
	if got, err := ReadPreviewTrade(context.Background(), nil, "a", "i"); err == nil || got.Found {
		t.Fatal("missing database acknowledged")
	}
}

func TestPreviewTradeMissingAndPrecision(t *testing.T) {
	var got TradeSnapshot
	if err := json.Unmarshal([]byte(`{"decision":null,"reservation":null,"authorization":null,"impression":null,"journal":null,"claim":null,"resolution":null}`), &got); err != nil {
		t.Fatal(err)
	}
	if got.hasEvidence() {
		t.Fatal("missing rows represented as a trade")
	}
	if err := json.Unmarshal([]byte(`{"decision":{"currency":"USD","floor_micro_cpm":"0","config_version":"v","bidder_id":null,"bid_id":null,"campaign_id":null,"contract_version":null,"price_micro_cpm":null}}`), &got); err != nil {
		t.Fatal(err)
	}
	if !got.hasEvidence() || got.Decision == nil || got.Decision.PriceMicroCPM != nil || got.Decision.BidderID != nil {
		t.Fatal("no-fill confused with missing decision or zero price")
	}
	if err := json.Unmarshal([]byte(`{"reservation":{"state":"reserved","amount_nano":"9007199254740993","currency":"USD","campaign_id":"c","contract_version":"v1"}}`), &got); err != nil {
		t.Fatal(err)
	}
	if got.Reservation == nil || got.Reservation.AmountNano != "9007199254740993" {
		t.Fatal("integer precision lost")
	}
}
