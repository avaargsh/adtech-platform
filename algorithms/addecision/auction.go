package addecision

import (
	"fmt"

	"github.com/avaargsh/adtech-platform/algorithms/predict"
	"github.com/avaargsh/adtech-platform/internal/auction"
)

type AuctionBid struct {
	BidderID  string
	BidID     string
	Currency  string
	Candidate Candidate
}

type AuctionProposal struct {
	BidderID string   `json:"bidder_id"`
	BidID    string   `json:"bid_id"`
	Currency string   `json:"currency"`
	Proposal Proposal `json:"proposal"`
}

type AuctionResult struct {
	Winner    auction.Bid     `json:"winner"`
	Filled    bool            `json:"filled"`
	Proposals []AuctionProposal `json:"proposals"`
}

// Clear turns calibrated, budget-checked proposals into normalized bids and
// delegates winner selection to the repository's canonical first-price auction.
// Abstentions are retained at price zero so duplicate bid identities are still
// detected. This is an offline simulation only; no delivery or billing occurs.
func Clear(a predict.CalibratedArtifact, req auction.Request, bids []AuctionBid) (AuctionResult, error) {
	if len(bids) == 0 || len(bids) > 1000 {
		return AuctionResult{}, fmt.Errorf("auction requires between 1 and 1000 bids")
	}
	normalized := make([]auction.Bid, 0, len(bids))
	out := AuctionResult{Proposals: make([]AuctionProposal, 0, len(bids))}
	for _, bid := range bids {
		if bid.BidderID == "" || bid.BidID == "" {
			return AuctionResult{}, fmt.Errorf("bidder and bid identities are required")
		}
		proposal, err := Propose(a, bid.Candidate)
		if err != nil {
			return AuctionResult{}, fmt.Errorf("bid %q: %w", bid.BidID, err)
		}
		price := auction.Price(0)
		if proposal.Decision.Reason == Eligible {
			price = auction.Price(proposal.Decision.BidMicroCPM)
		}
		normalized = append(normalized, auction.Bid{
			BidderID: bid.BidderID, BidID: bid.BidID, Currency: bid.Currency, Price: price,
		})
		out.Proposals = append(out.Proposals, AuctionProposal{
			BidderID: bid.BidderID, BidID: bid.BidID, Currency: bid.Currency, Proposal: proposal,
		})
	}
	winner, filled, err := auction.Clear(req, normalized)
	if err != nil {
		return AuctionResult{}, err
	}
	out.Winner, out.Filled = winner, filled
	return out, nil
}
