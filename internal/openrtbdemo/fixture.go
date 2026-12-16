// Package openrtbdemo runs an isolated, non-billable OpenRTB integration fixture.
// It deliberately does not expose a listener or access financial systems.
package openrtbdemo

import (
	"context"
	"errors"
	"time"

	"github.com/avaargsh/adtech-platform/internal/adapters/openrtb"
	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
)

var (
	ErrBusy = errors.New("synthetic auction admission limit reached")
	ErrConfig = errors.New("invalid synthetic auction fixture configuration")
	ErrRequest = errors.New("request does not match synthetic fixture")
)

const maxDuration = 60 * time.Second

// WireReply is an explicitly configured malformed-response test fixture.
// Normal successful quotes use the real response encoder and decoder.
type WireReply struct {
	Status int
	Body []byte
}

// Scenario is a fixed DSP offer, no-bid, or wire-response test case.
// Fixed quote, wire override and model quote are mutually exclusive.
type Scenario struct {
	AdapterID string
	Seat string
	Quote *demand.Quote
	Wire *WireReply
	Model *ModelQuote
	Delay time.Duration
}

type Config struct {
	Currency string
	Width, Height int
	MaxInFlight int
	MaxConcurrentBids int
	RequestCeiling time.Duration
	BidTimeout time.Duration
	Scenarios []Scenario
}

type Candidate struct {
	AdapterID string `json:"adapter_id"`
	BidID string `json:"bid_id"`
	PriceMicroCPM auction.Price `json:"price_micro_cpm"`
}

type Result struct {
	Status string `json:"status"`
	NonBillable bool `json:"non_billable"`
	AuctionID string `json:"auction_id"`
	ImpressionID string `json:"impression_id"`
	Currency string `json:"currency"`
	TimedOut bool `json:"timed_out"`
	Winner *Candidate `json:"winner,omitempty"`
}

type Fixture struct {
	engine *demand.Engine
	inFlight chan struct{}
	currency string
	width, height int
	ceiling time.Duration
	modelCount int
}

type mockDSP struct {
	scenario Scenario
	width, height int
	timeout time.Duration
}

func validID(s string) bool {
	if len(s)==0 || len(s)>128 { return false }
	for _, c := range s {
		if c<33 || c>126 { return false }
	}
	return true
}

// New snapshots trusted configuration and creates exactly one shared demand
// engine. Configured delays are synthetic; no network connections are made.
func New(c Config) (*Fixture,error) {
	if c.Width<1 || c.Width>10000 || c.Height<1 || c.Height>10000 ||
		c.MaxInFlight<1 || c.MaxInFlight>64 || c.MaxConcurrentBids<1 ||
		c.MaxConcurrentBids>demand.MaxAdapters || len(c.Scenarios)<1 ||
		len(c.Scenarios)>demand.MaxAdapters || c.RequestCeiling<=0 ||
		c.RequestCeiling>maxDuration || c.BidTimeout<=0 || c.BidTimeout>c.RequestCeiling {
		return nil,ErrConfig
	}
	if _,_,err:=auction.Clear(auction.Request{Currency:c.Currency},nil); err!=nil {
		return nil,ErrConfig
	}
	adapters:=make([]demand.Adapter,0,len(c.Scenarios))
	seats:=make(map[string]bool)
	modelCount:=0
	for _,s:=range c.Scenarios {
		if !validID(s.AdapterID) || !validID(s.Seat) || seats[s.Seat] ||
			s.Delay<0 || s.Delay>maxDuration || (s.Quote!=nil && s.Wire!=nil) ||
			(s.Model!=nil && (s.Quote!=nil || s.Wire!=nil)) {
			return nil,ErrConfig
		}
		seats[s.Seat]=true
		if s.Model!=nil {
			modelCount++
			m:=*s.Model
			if m.Frozen!=nil {
				frozen:=*m.Frozen
				m.Frozen=&frozen
			}
			if c.Currency!="USD" || !validID(m.BidID) { return nil,ErrConfig }
			if _,err:=m.propose(0); err!=nil { return nil,ErrConfig }
			s.Model=&m
		}
		if s.Quote!=nil {
			q:=*s.Quote
			s.Quote=&q
		}
		if s.Wire!=nil {
			if len(s.Wire.Body)>openrtb.MaxRequestBytes { return nil,ErrConfig }
			w:=*s.Wire
			w.Body=append([]byte(nil),w.Body...)
			s.Wire=&w
		}
		adapters=append(adapters,demand.Adapter{ID:s.AdapterID,Bidder:&mockDSP{
			scenario:s,width:c.Width,height:c.Height,timeout:c.BidTimeout,
		}})
	}
	engine,err:=demand.New(c.MaxConcurrentBids,c.BidTimeout,adapters)
	if err!=nil { return nil,ErrConfig }
	return &Fixture{engine:engine,inFlight:make(chan struct{},c.MaxInFlight),
		currency:c.Currency,width:c.Width,height:c.Height,ceiling:c.RequestCeiling,modelCount:modelCount},nil
}

func (d *mockDSP) Bid(ctx context.Context,r demand.Request)(demand.Quote,bool,error) {
	if err:=ctx.Err(); err!=nil { return demand.Quote{},false,err }
	if d.scenario.Delay>0 {
		timer:=time.NewTimer(d.scenario.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done(): return demand.Quote{},false,ctx.Err()
		case <-timer.C:
		}
	}
	if err:=ctx.Err(); err!=nil { return demand.Quote{},false,err }
	// Width and height are pre-negotiated by Fixture.Run. Timeout here is
	// the configured bid window for shape validation, not the request tmax.
	n:=openrtb.Normalized{Request:r,Width:d.width,Height:d.height,Timeout:d.timeout}
	if w:=d.scenario.Wire; w!=nil {
		return openrtb.DecodeResponse(n,d.scenario.Seat,w.Status,w.Body)
	}
	q:=d.scenario.Quote
	evidence:=ModelEvidence{AdapterID:d.scenario.AdapterID}
	if d.scenario.Model!=nil {
		var err error
		evidence.Proposal,q,err=d.scenario.Model.quote(r)
		if err!=nil { return demand.Quote{},false,err }
	}
	status,body,err:=openrtb.EncodeResponse(n,d.scenario.Seat,q)
	if err!=nil { return demand.Quote{},false,err }
	decoded,ok,err:=openrtb.DecodeResponse(n,d.scenario.Seat,status,body)
	if err!=nil { return demand.Quote{},false,err }
	if d.scenario.Model!=nil {
		if (q!=nil)!=ok || (ok && decoded!=*q) { return demand.Quote{},false,errors.New("model quote round trip mismatch") }
		evidence.ResponseStatus=status
		if ok { evidence.Quote=&Candidate{AdapterID:d.scenario.AdapterID,BidID:decoded.BidID,PriceMicroCPM:decoded.Price} }
		if ch,yes:=ctx.Value(modelEvidenceKey{}).(chan ModelEvidence); yes {
			select { case ch<-evidence: default: return demand.Quote{},false,errors.New("duplicate model evidence") }
		}
	}
	return decoded,ok,nil
}

// Run admits a bounded number of invocations, enforces the request's elapsed
// deadline, and clears only the bids returned by the shared demand engine.
// An expired parent/request deadline never produces a candidate; a shorter
// engine timeout may return observed bids marked TimedOut.
func (f *Fixture) Run(parent context.Context,data []byte)(Result,error) {
	return f.run(parent, data, nil)
}

// AuctionTrace contains only eligible quotes observed by the existing demand
// engine. Omitted bids are not evidence of an explicit no-bid or its cause.
// This trace is synthetic and cannot authorize delivery or billing.
type AuctionTrace struct {
	Auction Result `json:"auction"`
	FloorMicroCPM auction.Price `json:"floor_micro_cpm"`
	EligibleBids []Candidate `json:"eligible_bids"`
	Reason string `json:"reason"`
	ElapsedNanos int64 `json:"elapsed_nanos"`
}

// RunWithTrace collects evidence from the same invocation, never a replay.
func (f *Fixture) RunWithTrace(ctx context.Context, data []byte) (AuctionTrace, error) {
	var trace AuctionTrace
	r, err := f.run(ctx, data, &trace)
	if err != nil { return AuctionTrace{}, err }
	trace.Auction = r
	return trace, nil
}

func (f *Fixture) run(parent context.Context,data []byte, trace *AuctionTrace)(Result,error) {
	start:=time.Now()
	if err:=parent.Err(); err!=nil { return Result{},err }
	select {
	case f.inFlight<-struct{}{}:
		defer func(){<-f.inFlight}()
	default:
		return Result{},ErrBusy
	}
	n,err:=openrtb.Normalize(data,f.currency,f.ceiling)
	if err!=nil || n.Width!=f.width || n.Height!=f.height { return Result{},ErrRequest }
	ctx,cancel:=context.WithDeadline(parent,start.Add(n.Timeout))
	defer cancel()
	if err:=ctx.Err(); err!=nil { return Result{},err }
	bids,err:=f.engine.Query(ctx,n.Request)
	if err!=nil { return Result{},err }
	win,found,err:=auction.Clear(n.Request.Auction,bids.Bids)
	if err!=nil { return Result{},err }
	r:=Result{Status:"NO_FILL",NonBillable:true,AuctionID:n.Request.AuctionID,
		ImpressionID:n.Request.ImpressionID,Currency:n.Request.Auction.Currency,TimedOut:bids.TimedOut}
	if found {
		r.Status="CANDIDATE"
		r.Winner=&Candidate{AdapterID:win.BidderID,BidID:win.BidID,PriceMicroCPM:win.Price}
	}
	if trace != nil {
		trace.FloorMicroCPM = n.Request.Auction.Floor
		trace.EligibleBids = make([]Candidate, 0, len(bids.Bids))
		for _, bid := range bids.Bids {
			trace.EligibleBids = append(trace.EligibleBids, Candidate{
				AdapterID: bid.BidderID, BidID: bid.BidID, PriceMicroCPM: bid.Price,
			})
		}
		switch {
		case bids.TimedOut && found:
			trace.Reason = "PARTIAL_TIMEOUT_WINNER"
		case bids.TimedOut:
			trace.Reason = "PARTIAL_TIMEOUT_NO_ELIGIBLE_BID"
		case found:
			trace.Reason = "FIRST_PRICE_WINNER"
		default:
			trace.Reason = "NO_ELIGIBLE_BID_OBSERVED"
		}
		trace.ElapsedNanos = time.Since(start).Nanoseconds()
	}
	if err:=ctx.Err(); err!=nil { return Result{},err }
	return r,nil
}
