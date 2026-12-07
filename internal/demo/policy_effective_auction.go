package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// PrepareEffectiveAuctionRuntime constructs ONLY a synthetic auction handler
// pinned to the exact effective selection. The worker ID is trusted metadata,
// not authenticated. The caller must use new restricted fenced trader and
// delivery pools, never legacy trader credentials. No impression signer or
// listener. Source admission is independently checked for every missing
// decision and atomically for each first-decision commit.
func PrepareEffectiveAuctionRuntime(ctx context.Context,tenant string,generation int64,worker string,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB)(http.Handler,error){
	if registry==nil || generation<=0 || trader==nil || delivery==nil || trader==delivery{return nil,errors.New("missing fenced auction authority")}
	a,m,s,found,err:=registry.EffectiveRuntime(ctx,tenant)
	if err!=nil{return nil,err}
	if !found || a.Generation!=generation{return nil,errors.New("expected effective generation absent or superseded")}
	selected:=false
	for _,id:=range a.WorkerIDs{if id==worker {selected=true;break}}
	if !selected{return nil,errors.New("worker not in effective selection")}
	d,err:=m.Draft(s,tenant,a.RuntimeVersion)
	if err!=nil{return nil,err}
	routes:=s.Routes()
	if len(routes)!=1 || routes[0].BidderID!="mock"{return nil,errors.New("unsupported synthetic effective route")}
	route:=routes[0]
	for _,pool:=range []*sql.DB{trader,delivery}{
		ping,cancel:=context.WithTimeout(ctx,d.DBTimeout)
		err:=pool.PingContext(ping);cancel()
		if err!=nil{return nil,errors.New("fenced auction database unavailable")}
	}
	dsp,err:=httpdsp.New(d.Endpoint,d.DemandTimeout);if err!=nil{return nil,err}
	engine,err:=demand.New(d.Fanout,d.DemandTimeout,[]demand.Adapter{{ID:"mock",Bidder:dsp}});if err!=nil{return nil,err}
	decisions,err:=decision.NewFenced(trader,tenant,generation,a.RuntimeVersion);if err!=nil{return nil,err}
	funds,err:=reservation.NewCanonical(trader);if err!=nil{return nil,err}
	auth,err:=policyservice.NewDelivery(delivery);if err!=nil{return nil,err}
	h,err:=gateway.NewPolicyDelivery(engine,d.Admission,funds,decisions,auth,map[string]gateway.Route{
		route.BidderID:{TenantID:tenant,CampaignID:route.CampaignID,ContractVersion:route.ContractVersion,Currency:route.Currency},
	},tenant,a.RuntimeVersion,d.DBTimeout)
	if err!=nil{return nil,err}
	if err:=ctx.Err();err!=nil{return nil,err}
	return h,nil
}
