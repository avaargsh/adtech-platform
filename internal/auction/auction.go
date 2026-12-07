// Package auction implements deterministic single-impression first-price clearing.
package auction

import "errors"

// Price is an integer number of millionths of a currency unit per thousand impressions.
// It is not a billable amount. Currency conversion and rounding are outside this package.
type Price int64

type Request struct {
	Currency string
	Floor    Price
}

type Bid struct {
	BidderID string
	BidID    string
	Currency string
	Price    Price
}

// Clear accepts normalized bids for one impression, in one configured currency.
// Equal bids are ordered by bidder ID and then bid ID. No fill is not an error.
// Duplicate identities fail closed; winning does not authorize delivery or billing.
func Clear(req Request, bids []Bid) (Bid, bool, error) {
	if len(req.Currency) != 3 || req.Floor < 0 {
		return Bid{}, false, errors.New("invalid auction request")
	}
	for _, c := range req.Currency {
		if c < 'A' || c > 'Z' {
			return Bid{}, false, errors.New("invalid currency syntax")
		}
	}
	seen := make(map[[2]string]struct{}, len(bids))
	var winner Bid
	found := false
	for _, b := range bids {
		if b.BidderID == "" || b.BidID == "" {
			continue
		}
		key := [2]string{b.BidderID, b.BidID}
		if _, exists := seen[key]; exists {
			return Bid{}, false, errors.New("duplicate bid identity")
		}
		seen[key] = struct{}{}
		if b.Currency != req.Currency || b.Price <= 0 || b.Price < req.Floor {
			continue
		}
		if !found || b.Price > winner.Price || (b.Price == winner.Price && (b.BidderID < winner.BidderID || (b.BidderID == winner.BidderID && b.BidID < winner.BidID))) {
			winner, found = b, true
		}
	}
	return winner, found, nil
}
