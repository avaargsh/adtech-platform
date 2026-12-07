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
	return newSyntheticPolicyAuctionRouter(limit,tenant,history,registry,trader,delivery,first,false,nil,nil)
}
func newSyntheticPolicyAuctionRouter(limit int,tenant string,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,first gateway.FirstAuctionSelector,fenced bool,claim *decision.FirstAttemptClaimer,claimGate *EffectiveAuctionGate)(http.Handler,error){
	if len(tenant)<1||len(tenant)>128||history==nil||registry==nil||trader==nil||delivery==nil||trader==delivery{
		return nil,errors.New("invalid synthetic router authority")
	}
	for _,c:=range tenant{
		if !(c>='A'&&c<='Z'||c>='a'&&c<='z'||c>='0'&&c<='9'||c=='_'||c=='.'||c==':'||c=='-'){
			return nil,errors.New("invalid synthetic router tenant")
		}
	}
	identity:=func(req demand.Request)decision.HistoricalRequest{
		return decision.HistoricalRequest{TenantID:tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,Auction:req.Auction}
	}
	replay:=func(ctx context.Context,req demand.Request)(http.Handler,bool,error){
		if fenced{return PrepareFencedHistoricalReplayHandler(ctx,identity(req),history,registry,trader,delivery)}
		return PrepareHistoricalReplayHandler(ctx,identity(req),history,registry,trader,delivery)
	}
	if claim!=nil{
		if claimGate==nil||claimGate.tenant!=tenant||!claimGate.requireFenced{
			return nil,errors.New("source-fenced gate required before claim")
		}
		return gateway.NewHistoricalFirstFenced(limit,replay,func(ctx context.Context,req demand.Request)(bool,error){
			// Avoid burning a permanent claim on an already unavailable or
			// unadopted worker. This is a preflight only: the gate must
			// independently re-read effective authority after the claim and
			// the source transaction must still fence the decision write.
			a,err:=claimGate.receipt(ctx)
			if err!=nil{return false,err}
			staged:=claimGate.active.Load()
			if !claimGate.matches(a,staged){
				return false,errors.New("effective worker unavailable before claim")
			}
			// The source head may still lag the adopted effective generation.
			// Read the exact fenced identity before consuming an irrevocable
			// claim. A canonical hit never grants permission to invoke DSP;
			// the router re-reads history on a false claim result.
			source,err:=decision.NewFenced(trader,tenant,staged.identity.generation,staged.identity.runtimeVersion)
			if err!=nil{return false,err}
			bounded,cancel:=context.WithTimeout(ctx,claimGate.timeout)
			_,found,err:=source.Read(bounded,decision.Request{
				TenantID:tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID,
				Auction:req.Auction,ConfigVersion:staged.identity.runtimeVersion,
			})
			cancel()
			if err!=nil{return false,err}
			if found{return false,nil}
			if err:=ctx.Err();err!=nil{return false,err}
			return claim.Claim(ctx,identity(req))
		},first)
	}
	return gateway.NewHistoricalFirst(limit,replay,first)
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
	},true,nil,nil)
}

// NewClaimedFencedEffectivePolicyAuctionRouter composes the source generation
// write fence with one-shot first-attempt exclusion. Gate supplies the trusted
// tenant; all claim, history and trading roles must share the same source.
// Known unavailable or unadopted gates and stale source heads fail before
// taking a permanent claim.
// A subsequent authority change or failure can still strand an acquired
// claim. This conservative synthetic path has no automatic reclaim.
func NewClaimedFencedEffectivePolicyAuctionRouter(limit int,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,gate *EffectiveAuctionGate,claim *decision.FirstAttemptClaimer)(http.Handler,error){
	if gate==nil||gate.read==nil||!gate.requireFenced||gate.tenant==""||gate.worker==""||gate.timeout<=0||gate.requireClaimBound||claim==nil{
		return nil,errors.New("source-fenced gate and first-attempt authority required")
	}
	return newSyntheticPolicyAuctionRouter(limit,gate.tenant,history,registry,trader,delivery,func(ctx context.Context,_ demand.Request)(http.Handler,error){
		if err:=ctx.Err();err!=nil{return nil,err}
		return gate,nil
	},true,claim,gate)
}

// NewClaimBoundEffectivePolicyAuctionRouter uses historical lookup first,
// then a gate whose pinned handler claims inside the durable decision path.
// Do not stack the cooperative claim router on this path: that would consume
// its one-shot key before the real claim-bound store can acquire it.
func NewClaimBoundEffectivePolicyAuctionRouter(limit int,history *decision.HistoricalReader,registry *configsnapshot.RuntimeRegistryReader,trader,delivery *sql.DB,gate *EffectiveAuctionGate)(http.Handler,error){
 if gate==nil||!gate.requireClaimBound{return nil,errors.New("claim-bound effective gate required")}
 return NewFencedEffectivePolicyAuctionRouter(limit,history,registry,trader,delivery,gate)
}
