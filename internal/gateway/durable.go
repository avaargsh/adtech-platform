package gateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// DecisionReader reads only canonical committed decisions.
type DecisionReader interface {
	Read(context.Context, decision.Request) (decision.Result, bool, error)
}

// DecisionStore returns canonical committed decisions, never speculative proposals.
type DecisionStore interface {
	DecisionReader
	Record(context.Context, decision.Request, *decision.Winner) (decision.Result, error)
}

// ClaimedDecisionStore adds a durable permission to start demand. An
// acknowledged claim returns a request-bound recorder; no permission on
// false/error, and unresolved claims must never fall back to Record.
type ClaimedDecisionStore interface {
	DecisionStore
	Claim(context.Context, decision.Request) (decision.ClaimedRecord, bool, error)
}

type durableConfig struct {
	store DecisionStore
	replay *replayConfig
	authorizer PolicyAuthorizer
	tenant string
	version string
	timeout time.Duration
}

// NewDurable is an opt-in synthetic single-tenant gateway. All routes must
// belong to its trusted tenant. The config version must identify the immutable
// route and auction policy snapshot. No caller-supplied tenant or version.
func NewDurable(engine *demand.Engine, limit int, funds ReservationStore, decisions DecisionStore, routes map[string]Route, tenant, version string, timeout time.Duration)(*Gateway,error){
	if decisions==nil||!validID(tenant)||!validID(version)||strings.ContainsRune(tenant,0)||strings.ContainsRune(version,0){return nil,errors.New("invalid durable decision configuration")}
	g,err:=NewBudgeted(engine,limit,funds,routes,timeout)
	if err!=nil{return nil,err}
	for _,route:=range g.budget.routes{
		if route.TenantID!=tenant{return nil,errors.New("durable route tenant mismatch")}
	}
	g.durable=&durableConfig{store:decisions,tenant:tenant,version:version,timeout:timeout}
	return g,nil
}

func(g *Gateway) durableAuction(parent context.Context,req demand.Request)(result,error){
	d:=g.durable
	dr:=decision.Request{TenantID:d.tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,ConfigVersion:d.version,Auction:req.Auction}
	if d.replay!=nil{return g.replayCommitted(parent,req,dr)}
	ctx,cancel:=context.WithTimeout(parent,d.timeout)
	canonical,found,err:=d.store.Read(ctx,dr)
	if err==nil{err=ctx.Err()}
	cancel()
	if err!=nil{return result{},err}
	if !found{
		var record decision.ClaimedRecord = func(ctx context.Context,w *decision.Winner)(decision.Result,error){return d.store.Record(ctx,dr,w)}
		if claims,ok:=d.store.(ClaimedDecisionStore);ok{
			ctx,cancel:=context.WithTimeout(parent,d.timeout)
			claimed,acquired,err:=claims.Claim(ctx,dr)
			if err==nil{err=ctx.Err()}
			cancel()
			if err!=nil{return result{},err}
			if acquired!=(claimed!=nil){return result{},errors.New("invalid attempt authority")}
			// Never dispatch stale absence: a concurrent canonical commit
			// can win before the claim. A losing claimant can only replay.
			ctx,cancel=context.WithTimeout(parent,d.timeout)
			canonical,found,err=d.store.Read(ctx,dr)
			if err==nil{err=ctx.Err()}
			cancel()
			if err!=nil{return result{},err}
			if found{return g.finishCanonical(parent,req,canonical)}
			if !acquired{return result{},errors.New("first attempt already claimed")}
			record=claimed
		}
		res,err:=g.engine.Query(parent,req)
		if err!=nil{return result{},err}
		// Do not commit a potentially incomplete auction or report a
		// recovered decision as a fresh timeout result.
		if res.TimedOut{return result{},errors.New("incomplete auction")}
		bid,ok,err:=auction.Clear(req.Auction,res.Bids)
		if err!=nil{return result{},err}
		var proposal *decision.Winner
		if ok{
			route,ok:=g.budget.routes[bid.BidderID]
			if ok&&route.Currency==bid.Currency{
				proposal=&decision.Winner{CampaignID:route.CampaignID,ContractVersion:route.ContractVersion,Bid:bid}
			}
		}
		ctx,cancel:=context.WithTimeout(parent,d.timeout)
		canonical,err=record(ctx,proposal)
		if err==nil{err=ctx.Err()}
		cancel()
		if err!=nil{return result{},err}
	}
	return g.finishCanonical(parent,req,canonical)
}

// finishCanonical shares the original canonical reserve/authorize path
// for both new auctions and strictly read-only decision replay.
func(g *Gateway) finishCanonical(parent context.Context,req demand.Request,canonical decision.Result)(result,error){
	out:=result{AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Status:"NO_FILL",Currency:req.Auction.Currency}
	d:=g.durable
	if err:=parent.Err();err!=nil{return result{},err}
	if canonical.Winner==nil{return out,nil}
	w:=canonical.Winner
	route,ok:=g.budget.routes[w.Bid.BidderID]
	if !ok||route.TenantID!=d.tenant||route.Currency!=w.Bid.Currency||route.CampaignID!=w.CampaignID||route.ContractVersion!=w.ContractVersion{
		return result{},errors.New("canonical route mismatch")
	}
	if _,ok,err:=auction.Clear(req.Auction,[]auction.Bid{w.Bid});err!=nil||!ok{return result{},errors.New("invalid canonical winner")}
	state,err:=g.budget.reserveWinner(parent,req,w.Bid)
	if err!=nil{return result{},err}
	if state==reservation.Reserved{
		out.Status="BUDGET_RESERVED"
		out.BidderID=w.Bid.BidderID
		out.BidID=w.Bid.BidID
		out.Price=w.Bid.Price
		if d.authorizer!=nil{return g.authorizeReserved(parent,req,out)}
	}
	return out,nil
}
