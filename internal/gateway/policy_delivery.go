package gateway

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
)

// PolicyAuthorizer is the trusted, independently credentialed delivery store.
type PolicyAuthorizer interface {
	Authorize(context.Context, policyservice.Key)(string,error)
}

var authorizationPattern=regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// NewPolicyDelivery is for private synthetic callers only. The returned UUID
// is a committed grant reference, not a bearer token or a promise that the
// grant remains active. Consumers must revalidate against policy and DB time.
func NewPolicyDelivery(engine *demand.Engine,limit int,funds ReservationStore,decisions DecisionStore,authorizer PolicyAuthorizer,routes map[string]Route,tenant,version string,timeout time.Duration)(*Gateway,error){
	if authorizer==nil{return nil,errors.New("policy authorizer required")}
	g,err:=NewDurable(engine,limit,funds,decisions,routes,tenant,version,timeout)
	if err!=nil{return nil,err}
	g.durable.authorizer=authorizer
	return g,nil
}

func(g *Gateway) authorizeReserved(parent context.Context,req demand.Request,out result)(result,error){
	ctx,cancel:=context.WithTimeout(parent,g.durable.timeout)
	defer cancel()
	id,err:=g.durable.authorizer.Authorize(ctx,policyservice.Key{TenantID:g.durable.tenant,AuctionID:req.AuctionID,ImpressionID:req.ImpressionID})
	if err!=nil{return result{},err}
	if err:=ctx.Err();err!=nil{return result{},err}
	if !authorizationPattern.MatchString(id)||id=="00000000-0000-0000-0000-000000000000"{return result{},errors.New("invalid authority grant identity")}
	out.Status="DELIVERY_AUTHORIZED"
	out.AuthorizationID=id
	out.DeliveryAuthorized=true
	return out,nil
}
