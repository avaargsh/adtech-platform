package gateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// Route is trusted, single-tenant synthetic deployment configuration, not
// caller authentication. Do not expose a budgeted gateway to untrusted traffic.
type Route struct {
	TenantID string
	CampaignID string
	ContractVersion string
	Currency string
}

type ReservationStore interface {
	Reserve(context.Context,reservation.Candidate)(reservation.State,error)
}

type budgetConfig struct {
	store ReservationStore
	routes map[string]Route
	timeout time.Duration
}

// NewBudgeted opts into the PostgreSQL reservation path. Routes are fixed and
// copied at construction. No unbudgeted fallback or implicit bidder remapping.
func NewBudgeted(engine *demand.Engine, limit int, store ReservationStore, routes map[string]Route, timeout time.Duration)(*Gateway,error){
	g,err:=New(engine,limit)
	if err!=nil{return nil,err}
	b,err:=newBudgetConfig(store,routes,timeout)
	if err!=nil{return nil,err}
	g.budget=b
	return g,nil
}

func newBudgetConfig(store ReservationStore,routes map[string]Route,timeout time.Duration)(*budgetConfig,error){
	if store==nil||len(routes)==0||len(routes)>demand.MaxAdapters||timeout<=0||timeout>5*time.Second{return nil,errors.New("invalid budget gateway configuration")}
	copied:=make(map[string]Route,len(routes))
	for id,route:=range routes{
		for _,v:=range []string{id,route.TenantID,route.CampaignID,route.ContractVersion}{
			if !validID(v)||strings.ContainsRune(v,0){return nil,errors.New("invalid trusted route identity")}
		}
		if _,_,err:=auction.Clear(auction.Request{Currency:route.Currency},nil);err!=nil{return nil,err}
		copied[id]=route
	}
	return &budgetConfig{store:store,routes:copied,timeout:timeout},nil
}

// reserveWinner binds only the chosen candidate. A failed or terminal
// reservation never triggers a second auction, fallback charge, or delivery.
// Unknown results require reconciliation using the original candidate.
func (b *budgetConfig) reserveWinner(parent context.Context,req demand.Request,bid auction.Bid)(reservation.State,error){
	route,ok:=b.routes[bid.BidderID]
	if !ok||route.Currency!=bid.Currency{return reservation.Insufficient,nil}
	ctx,cancel:=context.WithTimeout(parent,b.timeout)
	defer cancel()
	state,err:=b.store.Reserve(ctx,reservation.Candidate{
		TenantID:route.TenantID,CampaignID:route.CampaignID,ContractVersion:route.ContractVersion,
		AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Bid:bid,
	})
	if err!=nil{return reservation.Unknown,err}
	if err:=ctx.Err();err!=nil{return reservation.Unknown,err}
	switch state{
	case reservation.Reserved,reservation.Insufficient,reservation.Released,reservation.Consumed:
		return state,nil
	default:
		return reservation.Unknown,errors.New("unrecognized budget authority state")
	}
}
