package gateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
)

type replayConfig struct {
	reader DecisionReader
	request decision.Request
}

// NewPolicyReplay creates an auction-only handler bound to one exact
// normalized historical request. It has no demand engine or decision writer.
// Even if a reader returns absence, it cannot start an auction. Existing
// canonical reserve/authorize semantics still apply: a committed decision
// may resume its unfinished financial transition. This is not a read-only
// financial operation or active-generation/tenant authorization boundary.
func NewPolicyReplay(limit int, funds ReservationStore, reader DecisionReader, authorizer PolicyAuthorizer, routes map[string]Route, request decision.Request, timeout time.Duration) (*Gateway,error) {
	if reader==nil||authorizer==nil||limit<1||limit>MaxInFlight{
		return nil,errors.New("invalid policy replay authority")
	}
	for _,id:=range []string{request.TenantID,request.AuctionID,request.ImpressionID,request.ConfigVersion}{
		if !validID(id)||strings.ContainsRune(id,0){return nil,errors.New("invalid replay identity")}
	}
	if _,_,err:=auction.Clear(request.Auction,nil);err!=nil{return nil,err}
	b,err:=newBudgetConfig(funds,routes,timeout)
	if err!=nil{return nil,err}
	for _,route:=range b.routes{
		if route.TenantID!=request.TenantID{return nil,errors.New("replay route tenant mismatch")}
	}
	return &Gateway{
		slots:make(chan struct{},limit),budget:b,
		durable:&durableConfig{
			tenant:request.TenantID,version:request.ConfigVersion,timeout:timeout,authorizer:authorizer,
			replay:&replayConfig{reader:reader,request:request},
		},
	},nil
}

func(g *Gateway) replayCommitted(parent context.Context,req demand.Request,dr decision.Request)(result,error){
	d:=g.durable
	if dr!=d.replay.request{return result{},errors.New("replay request identity mismatch")}
	ctx,cancel:=context.WithTimeout(parent,d.timeout)
	defer cancel()
	canonical,found,err:=d.replay.reader.Read(ctx,dr)
	if err!=nil{return result{},err}
	if err:=ctx.Err();err!=nil{return result{},err}
	if !found{return result{},errors.New("committed replay decision absent")}
	return g.finishCanonical(parent,req,canonical)
}
