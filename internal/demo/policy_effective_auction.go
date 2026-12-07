package demo

import (
	"context"
	"database/sql"
	"errors"

	"github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// BuildAndStageFencedWorkerRuntime constructs an auction-only handler using
// the NEW restricted source trader before ACK. Adopt its opaque token through
// EffectiveAuctionGate; the local effective read is not the source fence.
// Caller must not supply a legacy trader pool. No signer or listener.
func(p *PreparedPolicyRuntime) BuildAndStageFencedWorkerRuntime(ctx context.Context,worker string,acker *configsnapshot.RuntimePreparationAcker,trader,delivery *sql.DB)(*StagedWorkerRuntime,error){
	if p==nil || p.confirmed==nil || acker==nil || trader==nil || delivery==nil || trader==delivery {
		return nil,errors.New("missing confirmed fenced runtime authority")
	}
	if err:=ctx.Err();err!=nil{return nil,err}
	c:=p.config
	identity:=*p.confirmed
	if err:=c.validate();err!=nil{return nil,err}
	if c.Tenant!=identity.tenant || c.Version!=identity.runtimeVersion{return nil,errors.New("prepared fenced identity mismatch")}
	for _,pool:=range []*sql.DB{trader,delivery}{
		ping,cancel:=context.WithTimeout(ctx,c.DBTimeout)
		err:=pool.PingContext(ping);cancel()
		if err!=nil{return nil,errors.New("fenced auction database unavailable")}
	}
	// Reject legacy and mixed-role pools before recording preparation.
	bounded,cancel:=context.WithTimeout(ctx,c.DBTimeout)
	var restricted bool
	err:=trader.QueryRowContext(bounded,"SELECT pg_has_role(current_user,'adtech_budget_fenced_trader','USAGE') AND NOT pg_has_role(current_user,'adtech_budget_trader','MEMBER')").Scan(&restricted)
	cancel()
	if err!=nil||!restricted{return nil,errors.New("restricted fenced trader role required")}
	dsp,err:=httpdsp.New(c.Endpoint,c.DemandTimeout);if err!=nil{return nil,err}
	engine,err:=demand.New(c.Fanout,c.DemandTimeout,[]demand.Adapter{{ID:"mock",Bidder:dsp}});if err!=nil{return nil,err}
	decisions,err:=decision.NewFenced(trader,c.Tenant,identity.generation,c.Version);if err!=nil{return nil,err}
	funds,err:=reservation.NewCanonical(trader);if err!=nil{return nil,err}
	auth,err:=policyservice.NewDelivery(delivery);if err!=nil{return nil,err}
	h,err:=gateway.NewPolicyDelivery(engine,c.Admission,funds,decisions,auth,map[string]gateway.Route{
		"mock":{TenantID:c.Tenant,CampaignID:c.Campaign,ContractVersion:c.Contract,Currency:c.Currency},
	},c.Tenant,c.Version,c.DBTimeout)
	if err!=nil{return nil,err}
	if err:=acker.Record(ctx,identity.tenant,identity.generation,worker,identity.snapshotVersion,identity.runtimeVersion);err!=nil{return nil,err}
	return &StagedWorkerRuntime{identity:identity,worker:worker,handler:h,sourceFenced:true},nil
}
