package gateway

import (
 "context"
 "errors"
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/auction"
 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/decision"
 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
)

func TestAccountAdmissionProtectsFinancialStage(t *testing.T){
 engine:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{},false,errors.New("persisted decision must bypass DSP")}))
 a,b:=route(),route();b.CampaignID="independent"
 routes:=map[string]Route{"trusted":a,"same-account":a,"independent":b}
 ds:=decisionStub{read:func(_ context.Context,r decision.Request)(decision.Result,bool,error){
  bidder,campaign:="trusted",a.CampaignID
  if r.AuctionID=="same"{bidder="same-account"}
  if r.AuctionID=="other"{bidder="independent";campaign=b.CampaignID}
  return decision.Result{Winner:&decision.Winner{CampaignID:campaign,ContractVersion:a.ContractVersion,Bid:auction.Bid{BidderID:bidder,BidID:"bid",Currency:"USD",Price:1234567}}},true,nil
 }}
 var reserved,authorized atomic.Int32
 funds:=reserveFunc(func(context.Context,reservation.Candidate)(reservation.State,error){reserved.Add(1);return reservation.Reserved,nil})
 entered,release:=make(chan struct{}),make(chan struct{})
 defer closeIfOpen(release)
 auth:=deliveryFunc(func(ctx context.Context,k policyservice.Key)(string,error){
  authorized.Add(1)
  if k.AuctionID=="a"{
   close(entered)
   select{case <-release:case <-ctx.Done():return "",ctx.Err()}
  }
  if k.AuctionID=="error"{return "",errors.New("uncertain authorization")}
  return "12345678-1234-4234-8234-123456789abc",nil
 })
 h,err:=NewPolicyDeliveryWithAccountLimit(engine,8,1,funds,ds,auth,routes,a.TenantID,"cfg1",5*time.Second)
 if err!=nil{t.Fatal(err)}
 done:=make(chan int,1)
 go func(){done<-send(h,"POST","/v1/auction","application/json",valid).Code}()
 select{case <-entered:case <-time.After(2*time.Second):t.Fatal("first authorization not entered")}
 request:=func(id string)int{
  t.Helper()
  body:=strings.Replace(valid,`"auction_id":"a"`,`"auction_id":"`+id+`"`,1)
  return send(h,"POST","/v1/auction","application/json",body).Code
 }
 if got:=request("same");got!=503{t.Fatalf("same account alternate bidder status=%d",got)}
 if reserved.Load()!=1||authorized.Load()!=1{t.Fatal("rejected request reached financial authority")}
 if got:=request("other");got!=200{t.Fatalf("independent account blocked: %d",got)}
 close(release)
 select{case code:=<-done:if code!=200{t.Fatalf("first request %d",code)};case <-time.After(2*time.Second):t.Fatal("first request not completed")}
 if got:=request("same");got!=200{t.Fatalf("exact identity retry failed: %d",got)}
 if got:=request("error");got!=503{t.Fatalf("uncertain authorization status=%d",got)}
 if got:=request("same");got!=200{t.Fatalf("error leaked admission slot: %d",got)}
 if reserved.Load()!=5||authorized.Load()!=5{t.Fatalf("unexpected calls %d/%d",reserved.Load(),authorized.Load())}
}
func closeIfOpen(ch chan struct{}){select{case <-ch:default:close(ch)}}

func TestAccountAdmissionBounds(t *testing.T){
 for _,limit:=range []int{-1,0,9}{
  if _,err:=newAccountAdmission(map[string]Route{"trusted":route()},8,limit);err==nil{t.Fatalf("invalid limit %d",limit)}
 }
 a:=route()
 g,err:=newAccountAdmission(map[string]Route{"trusted":a,"alias":a},8,2)
 if err!=nil||len(g.slots)!=1{t.Fatalf("account key not deduplicated: %+v %v",g,err)}
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 if release,err:=g.acquire(ctx,a);release!=nil||err==nil{t.Fatal("canceled admission accepted")}
 one,err:=g.acquire(context.Background(),a);if err!=nil{t.Fatal(err)};defer one()
 two,err:=g.acquire(context.Background(),a);if err!=nil{t.Fatal(err)};defer two()
 if release,err:=g.acquire(context.Background(),a);release!=nil||err==nil{t.Fatal("limit exceeded")}
 a.CampaignID="unconfigured"
 if release,err:=g.acquire(context.Background(),a);release!=nil||err==nil{t.Fatal("unconfigured account accepted")}
}
