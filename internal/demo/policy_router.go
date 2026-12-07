package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
)

// NewSyntheticPolicyAuctionRouter wires the restricted historical lookup and
// replay-only builder before an explicitly supplied first-auction selector.
// Tenant and source database identity are trusted deployment inputs. No
// listener, activation selection, worker authentication, or serving grant
// is established here. Multiple router instances may race on first absence;
// the existing committed decision authority remains canonical.
func NewSyntheticPolicyAuctionRouter(limit int,tenant string,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,first gateway.FirstAuctionSelector)(http.Handler,error){
	return newSyntheticPolicyAuctionRouter(limit,tenant,history,registry,trader,delivery,first,false)
}
func newSyntheticPolicyAuctionRouter(limit int,tenant string,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,first gateway.FirstAuctionSelector,fenced bool)(http.Handler,error){
	if len(tenant)<1||len(tenant)>128||history==nil||registry==nil||trader==nil||delivery==nil||trader==delivery{
		return nil,errors.New("invalid synthetic router authority")
	}
	for _,c:=range tenant{
		if !(c>='A'&&c<='Z'||c>='a'&&c<='z'||c>='0'&&c<='9'||c=='_'||c=='.'||c==':'||c=='-'){
			return nil,errors.New("invalid synthetic router tenant")
		}
	}
	return gateway.NewHistoricalFirst(limit,func(ctx context.Context,req demand.Request)(http.Handler,bool,error){
		if fenced{return PrepareFencedHistoricalReplayHandler(ctx,decision.HistoricalRequest{TenantID:tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Auction:req.Auction},history,registry,trader,delivery)}
		return PrepareHistoricalReplayHandler(ctx,decision.HistoricalRequest{TenantID:tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Auction:req.Auction},history,registry,trader,delivery)
	},first)
}


// NewEffectivePolicyAuctionRouter composes the request-bound historical
// authority with one locally adopted effective worker gate. Tenant identity
// comes only from the gate, not an independent caller-supplied override.
// A historical hit never consults current activation. Only clean historical
// absence reaches the effective gate, which performs its own fresh read
// before dispatch. No alternate first-transaction selector or fallback.
// This remains synthetic: same-key locking is process-local and effective
// admission is not a source-side generation or write fence.
func NewEffectivePolicyAuctionRouter(limit int,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,gate *EffectiveAuctionGate)(http.Handler,error){
	if gate==nil||gate.read==nil||gate.tenant==""||gate.worker==""||gate.timeout<=0{
		return nil,errors.New("missing effective auction gate")
	}
	return NewSyntheticPolicyAuctionRouter(limit,gate.tenant,history,registry,trader,delivery,func(ctx context.Context,_ demand.Request)(http.Handler,error){
		if err:=ctx.Err();err!=nil{return nil,err}
		return gate,nil
	})
}

// NewFencedEffectivePolicyAuctionRouter uses the existing strict history-first
// dispatch, but only accepts a gate that requires source-fenced worker tokens.
// Historical replay uses the canonical reservation seam and no decision writes.
func NewFencedEffectivePolicyAuctionRouter(limit int,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,gate *EffectiveAuctionGate)(http.Handler,error){
	if gate==nil||gate.read==nil||!gate.requireFenced||gate.tenant==""||gate.worker==""||gate.timeout<=0{
		return nil,errors.New("source-fenced effective gate required")
	}
	return newSyntheticPolicyAuctionRouter(limit,gate.tenant,history,registry,trader,delivery,func(ctx context.Context,_ demand.Request)(http.Handler,error){
		if err:=ctx.Err();err!=nil{return nil,err}
		return gate,nil
	},true)
}
