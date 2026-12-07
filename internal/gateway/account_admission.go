package gateway

import (
 "context"
 "errors"
 "time"

 "github.com/avaargsh/adtech-platform/internal/demand"
)

type accountKey struct{tenant,campaign string}
type accountAdmission struct{slots map[accountKey]chan struct{}}
func keyForRoute(r Route)accountKey{return accountKey{r.TenantID,r.CampaignID}}

func newAccountAdmission(routes map[string]Route,global,limit int)(*accountAdmission,error){
 if limit<1||limit>global||global>MaxInFlight||len(routes)==0||len(routes)>demand.MaxAdapters{
  return nil,errors.New("invalid account admission bounds")
 }
 a:=&accountAdmission{slots:make(map[accountKey]chan struct{},len(routes))}
 for _,route:=range routes{
  key:=keyForRoute(route)
  if _,ok:=a.slots[key];!ok{a.slots[key]=make(chan struct{},limit)}
 }
 return a,nil
}

// acquire never waits. A rejected attempt must not enter the financial
// stage; retry the same canonical decision/transaction identity later.
func(a *accountAdmission)acquire(ctx context.Context,r Route)(func(),error){
 if err:=ctx.Err();err!=nil{return nil,err}
 slot,ok:=a.slots[keyForRoute(r)]
 if !ok{return nil,errors.New("account admission route not configured")}
 select{
 case slot<-struct{}{}:
  release:=func(){<-slot}
  if err:=ctx.Err();err!=nil{release();return nil,err}
  return release,nil
 default:return nil,errors.New("account financial stage overloaded")
 }
}

// NewPolicyDeliveryWithAccountLimit opts into a process-local, fail-fast
// financial-stage limit per trusted tenant/campaign account. It holds the
// permit from before reservation through authorization. It neither replaces
// database locks nor limits other replicas, billing or reclaim workers.
// A canonical decision may already exist when admission fails. No new
// financial action is attempted on that request; prior results remain valid
// according to the database. The existing constructor remains unchanged.
func NewPolicyDeliveryWithAccountLimit(engine *demand.Engine,limit,accountLimit int,funds ReservationStore,decisions DecisionStore,authorizer PolicyAuthorizer,routes map[string]Route,tenant,version string,timeout time.Duration)(*Gateway,error){
 g,err:=NewPolicyDelivery(engine,limit,funds,decisions,authorizer,routes,tenant,version,timeout)
 if err!=nil{return nil,err}
 a,err:=newAccountAdmission(g.budget.routes,limit,accountLimit)
 if err!=nil{return nil,err}
 g.durable.admission=a
 return g,nil
}
