// Package demand collects normalized single-impression bids with a shared
// concurrency limit and a per-query deadline. It does not clear or bill bids.
package demand

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

const MaxAdapters = 64

type Request struct {
	AuctionID    string
	ImpressionID string
	Auction      auction.Request
}

type Quote struct {
	BidID    string
	Currency string
	Price    auction.Price
}

// Bidder must honor context cancellation and be safe for concurrent use.
// false with nil error means no bid. Bidder identity is assigned by Engine.
type Bidder interface {
	Bid(context.Context, Request) (Quote, bool, error)
}
type Adapter struct {
	ID     string
	Bidder Bidder
}
type Result struct {
	Bids     []auction.Bid
	TimedOut bool
}

type Engine struct {
	adapters []Adapter
	slots    chan struct{}
	timeout  time.Duration
}

// New creates a shared concurrency limit across all Query calls on this engine.
func New(limit int, timeout time.Duration, adapters []Adapter) (*Engine, error) {
	if limit < 1 || limit > MaxAdapters || timeout <= 0 || len(adapters) == 0 || len(adapters) > MaxAdapters {
		return nil, errors.New("invalid demand configuration")
	}
	seen := make(map[string]bool, len(adapters))
	for _, a := range adapters {
		if a.ID == "" || a.Bidder == nil || seen[a.ID] {
			return nil, errors.New("invalid or duplicate adapter")
		}
		seen[a.ID] = true
	}
	return &Engine{adapters: append([]Adapter(nil), adapters...), slots: make(chan struct{}, limit), timeout: timeout}, nil
}

// Query returns valid bids observed before its deadline, ordered by trusted
// adapter ID. Parent cancellation fails closed. An adapter that ignores context
// retains its shared slot until it returns, but cannot block the caller's return.
// Ingress must independently bound the number of concurrent Query calls.
func (e *Engine) Query(parent context.Context, r Request) (Result, error) {
	if err := parent.Err(); err != nil {
		return Result{}, err
	}
	if r.AuctionID == "" || r.ImpressionID == "" {
		return Result{}, errors.New("missing auction or impression identity")
	}
	if _, _, err := auction.Clear(r.Auction, nil); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(parent, e.timeout)
	defer cancel()
	type response struct {
		bid   auction.Bid
		valid bool
	}
	replies := make(chan response, len(e.adapters))
	for _, adapter := range e.adapters {
		go func(a Adapter) {
			select {
			case e.slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-e.slots }()
			if ctx.Err() != nil {
				return
			}
			q, ok, err := a.Bidder.Bid(ctx, r)
			if ctx.Err() != nil {
				return
			}
			valid := err == nil && ok && q.BidID != "" && q.Currency == r.Auction.Currency && q.Price > 0 && q.Price >= r.Auction.Floor
			replies <- response{auction.Bid{BidderID: a.ID, BidID: q.BidID, Currency: q.Currency, Price: q.Price}, valid}
		}(adapter)
	}
	result := Result{}
collect:
	for i := 0; i < len(e.adapters); i++ {
		select {
		case <-ctx.Done():
			result.TimedOut = true
			break collect
		case reply := <-replies:
			if ctx.Err() != nil {
				result.TimedOut = true
				break collect
			}
			if reply.valid {
				result.Bids = append(result.Bids, reply.bid)
			}
		}
	}
	if err := parent.Err(); err != nil {
		return Result{}, err
	}
	sort.Slice(result.Bids, func(i, j int) bool { return result.Bids[i].BidderID < result.Bids[j].BidderID })
	return result, nil
}
