package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/openrtbdemo"
)

func TestRunTraceSample(t *testing.T) {
	var out bytes.Buffer
	if err := runMode(context.Background(), strings.NewReader(sample), &out, true); err != nil {
		t.Fatal(err)
	}
	var got openrtbdemo.AuctionTrace
	if err := json.Unmarshal(out.Bytes(), &got); err != nil { t.Fatal(err) }
	if !got.Auction.NonBillable || got.Reason != "FIRST_PRICE_WINNER" ||
		got.FloorMicroCPM != 1000000 || len(got.EligibleBids) != 2 ||
		got.Auction.Winner == nil || *got.Auction.Winner != got.EligibleBids[1] {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := runMode(context.Background(), strings.NewReader("invalid"), &out, true); err == nil || out.Len() != 0 {
		t.Fatal("invalid input returned trace")
	}
}
