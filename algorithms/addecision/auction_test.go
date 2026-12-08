package addecision

import (
	"testing"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestClearUsesModelProposalsAndCanonicalTieBreak(t *testing.T) {
	a := calibratedFixture(t)
	ctx := predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"}
	base := Candidate{Context: ctx, ConversionValueNano: 1_000_000_000,
		MaxBidMicroCPM: 1_000_000_000_000, RemainingNano: 1_000_000_000_000,
		FloorMicroCPM: 1, ShadingBPS: 10000}
	result, err := Clear(a, auction.Request{Currency: "USD", Floor: 1}, []AuctionBid{
		{BidderID: "dsp-b", BidID: "bid-b", Currency: "USD", Candidate: Candidate{ID: "b", Context: ctx,
			ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000}},
		{BidderID: "dsp-a", BidID: "bid-a", Currency: "USD", Candidate: Candidate{ID: "a", Context: ctx,
			ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000}},
		{BidderID: "dsp-c", BidID: "bid-c", Currency: "USD", Candidate: Candidate{ID: "c", Context: ctx,
			ConversionValueNano: 1_000_000_000, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000}},
	})
	if err != nil { t.Fatal(err) }
	if !result.Filled || result.Winner.BidderID != "dsp-a" || result.Winner.BidID != "bid-a" || len(result.Proposals) != 3 {
		t.Fatalf("unexpected canonical auction result: %+v", result)
	}
	if result.Winner.Price <= 0 || result.Winner.Price != auction.Price(result.Proposals[1].Proposal.Decision.BidMicroCPM) {
		t.Fatal("winner price does not match model proposal", result)
	}
}

func TestClearRejectsDuplicateIdentityEvenForAbstainingBid(t *testing.T) {
	a := calibratedFixture(t)
	ctx := predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"}
	base := Candidate{Context: ctx, ConversionValueNano: 1_000_000_000,
		MaxBidMicroCPM: 1_000_000_000_000, RemainingNano: 1_000_000_000_000,
		FloorMicroCPM: 1, ShadingBPS: 10000}
	bids := []AuctionBid{
		{BidderID: "dsp-a", BidID: "same", Currency: "USD", Candidate: Candidate{ID: "a", Context: base.Context,
			ConversionValueNano: base.ConversionValueNano, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: base.RemainingNano, FloorMicroCPM: 1, ShadingBPS: 10000}},
		{BidderID: "dsp-a", BidID: "same", Currency: "USD", Candidate: Candidate{ID: "b", Context: base.Context,
			ConversionValueNano: base.ConversionValueNano, MaxBidMicroCPM: base.MaxBidMicroCPM, RemainingNano: 0, FloorMicroCPM: 1, ShadingBPS: 10000}},
	}
	if got, err := Clear(a, auction.Request{Currency: "USD", Floor: 1}, bids); err == nil || got.Proposals != nil {
		t.Fatal("duplicate identity accepted", got, err)
	}
}

func TestClearRejectsInvalidIdentityAndNoFill(t *testing.T) {
	a := calibratedFixture(t)
	ctx := predict.Context{Device: "mobile", Placement: "feed", Category: "grocery"}
	c := Candidate{ID: "a", Context: ctx, ConversionValueNano: 1_000_000_000,
		MaxBidMicroCPM: 1_000_000_000_000, RemainingNano: 0, FloorMicroCPM: 1, ShadingBPS: 10000}
	if got, err := Clear(a, auction.Request{Currency: "USD", Floor: 1}, []AuctionBid{
		{BidderID: "", BidID: "bid-a", Currency: "USD", Candidate: c},
	}); err == nil || got.Proposals != nil {
		t.Fatal("empty bidder accepted", got, err)
	}
	got, err := Clear(a, auction.Request{Currency: "USD", Floor: 1}, []AuctionBid{
		{BidderID: "dsp-a", BidID: "bid-a", Currency: "USD", Candidate: c},
	})
	if err != nil || got.Filled || got.Winner != (auction.Bid{}) || len(got.Proposals) != 1 ||
		got.Proposals[0].Proposal.Decision.Reason != InsufficientBudget {
		t.Fatal("expected safe no-fill", got, err)
	}
}
