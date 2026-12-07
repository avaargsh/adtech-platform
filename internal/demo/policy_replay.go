package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// PrepareHistoricalReplayHandler is the narrower historical auction entry
// point. Restore the durable decision's exact canonical manifest/projection,
// then return only an auction handler bound to that normalized request.
// No credential resolution (impression signing is irrelevant), DSP client,
// billing pool, current desired lookup, activation, or worker ACK.
// Absence is only an observation; do not use it to bypass the first-decision
// concurrency authority. A trusted deployment supplies the correct source
// pools and authorized tenant; the returned handler is not a serving permit.
func PrepareHistoricalReplayHandler(ctx context.Context, request decision.HistoricalRequest, history *decision.HistoricalReader, registry *configsnapshot.RuntimeRegistryReader, trader, delivery *sql.DB) (http.Handler,bool,error) {
	return prepareHistoricalReplayHandler(ctx,request,history,registry,trader,delivery,false)
}

// PrepareFencedHistoricalReplayHandler is request-bound replay using the
// new fenced trader's canonical read/reserve capabilities only. No demand,
// decision recording, credential resolution or active-generation selection.
func PrepareFencedHistoricalReplayHandler(ctx context.Context,request decision.HistoricalRequest,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB)(http.Handler,bool,error){
	return prepareHistoricalReplayHandler(ctx,request,history,registry,trader,delivery,true)
}
func prepareHistoricalReplayHandler(ctx context.Context, request decision.HistoricalRequest, history *decision.HistoricalReader, registry *configsnapshot.RuntimeRegistryReader, trader, delivery *sql.DB, canonical bool) (http.Handler,bool,error) {
	if err:=ctx.Err();err!=nil{return nil,false,err}
	if history==nil||registry==nil||trader==nil||delivery==nil||trader==delivery{
		return nil,false,errors.New("missing historical replay authority")
	}
	version,found,err:=history.Lookup(ctx,request)
	if err!=nil{
		if ctxErr:=ctx.Err();ctxErr!=nil{return nil,false,ctxErr}
		return nil,false,errors.New("historical decision lookup failed")
	}
	if !found{return nil,false,nil}
	m,s,found,err:=registry.Get(ctx,request.TenantID,version)
	if err!=nil{
		if ctxErr:=ctx.Err();ctxErr!=nil{return nil,false,ctxErr}
		return nil,false,errors.New("historical replay registry lookup failed")
	}
	if !found{return nil,false,errors.New("historical replay manifest absent")}
	d,err:=m.Draft(s,request.TenantID,version)
	if err!=nil{return nil,false,err}
	routes:=s.Routes()
	if len(routes)!=1||routes[0].BidderID!="mock"{return nil,false,errors.New("unsupported historical replay route")}
	route:=routes[0]
	for _,pool:=range []*sql.DB{trader,delivery}{
		ping,cancel:=context.WithTimeout(ctx,d.DBTimeout)
		err:=pool.PingContext(ping);cancel()
		if err!=nil{return nil,false,errors.New("historical replay database unavailable")}
	}
	if canonical{
		bounded,cancel:=context.WithTimeout(ctx,d.DBTimeout)
		err:=decision.RequireFencedTrader(bounded,trader)
		cancel()
		if err!=nil{return nil,false,err}
	}
	decisions,err:=decision.New(trader)
	if err!=nil{return nil,false,err}
	var funds *reservation.Store
	if canonical{funds,err=reservation.NewCanonical(trader)}else{funds,err=reservation.New(trader)}
	if err!=nil{return nil,false,err}
	auth,err:=policyservice.NewDelivery(delivery)
	if err!=nil{return nil,false,err}
	h,err:=gateway.NewPolicyReplay(d.Admission,funds,decisions,auth,map[string]gateway.Route{
		route.BidderID:{TenantID:request.TenantID,CampaignID:route.CampaignID,ContractVersion:route.ContractVersion,Currency:route.Currency},
	},decision.Request{TenantID:request.TenantID,AuctionID:request.AuctionID,ImpressionID:request.ImpressionID,ConfigVersion:version,Auction:request.Auction},d.DBTimeout)
	if err!=nil{return nil,false,err}
	if err:=ctx.Err();err!=nil{return nil,false,err}
	return h,true,nil
}
