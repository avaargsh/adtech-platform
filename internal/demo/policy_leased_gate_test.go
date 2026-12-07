package demo

import (
 "context"
 "errors"
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/gateway"
)

func TestLeasedEffectiveGateRejectsUnavailableLeaseAndPreservesHistory(t *testing.T) {
 ctx:=context.Background()
 key:=configsnapshot.WorkerLeaseKey{TenantID:"lease-tenant",Generation:1,WorkerID:"worker.boot-1",LeaseID:"lease-one"}
 receipt:=configsnapshot.RuntimeActivation{Generation:1,SnapshotVersion:"snapshot",RuntimeVersion:"runtime",WorkerIDs:[]string{key.WorkerID}}
 gate:=&EffectiveAuctionGate{tenant:key.TenantID,worker:key.WorkerID,sourceFenced:true,timeout:20*time.Millisecond,read:func(context.Context,string)(configsnapshot.RuntimeActivation,bool,error){return receipt,true,nil}}
 var mode string
 var reads,served,replayed int
 gate.lease=&leaseAdmission{key:key,read:func(c context.Context,got configsnapshot.WorkerLeaseKey)(bool,error){
  reads++
  if got!=key{t.Fatal("wrong lease identity")}
  switch mode {
  case "live":return true,nil
  case "late":<-c.Done();return true,nil
  case "error":return false,errors.New("authority unavailable")
  default:return false,nil
  }
 }}
 stage:=&StagedWorkerRuntime{identity:preparedConfirmation{tenant:key.TenantID,generation:1,snapshotVersion:"snapshot",runtimeVersion:"runtime"},worker:key.WorkerID,sourceFenced:true,handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){served++;w.WriteHeader(200)})}
 if err:=gate.Adopt(ctx,stage);err==nil||gate.active.Load()!=nil{t.Fatal("missing lease adopted")}
 mode="live"
 if err:=gate.Adopt(ctx,stage);err!=nil{t.Fatal(err)}
 router,err:=gateway.NewHistoricalFirst(4,func(_ context.Context,req demand.Request)(http.Handler,bool,error){
  if req.AuctionID!="old"{return nil,false,nil}
  return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){replayed++;w.WriteHeader(200)}),true,nil
 },func(context.Context,demand.Request)(http.Handler,error){return gate,nil})
 if err!=nil{t.Fatal(err)}
 send:=func(h http.Handler,id string,want int){
  t.Helper()
  req:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`))
  req.Header.Set("Content-Type","application/json")
  w:=httptest.NewRecorder();h.ServeHTTP(w,req)
  if w.Code!=want{t.Fatalf("%s status %d want %d",id,w.Code,want)}
 }
 send(router,"fresh",200)
 for _,m:=range []string{"expired","revoked","error","late"}{
  mode=m
  send(router,"fresh",503)
  before:=reads
  send(router,"old",200)
  if reads!=before||served!=1{t.Fatal("history consulted lease or first handler ran")}
 }
 mode="live"
 receipt.Generation=2
 next:=*stage;next.identity.generation=2
 if err:=gate.Adopt(ctx,&next);err==nil{t.Fatal("generation-one lease adopted generation two")}
 send(router,"fresh",503)
 if gate.active.Load()!=stage||replayed!=4||served!=1{t.Fatal("unexpected handler state")}
 if g,err:=NewLeasedSourceFencedEffectiveAuctionGate(key,nil,nil,time.Second);err==nil||g!=nil{t.Fatal("missing authority accepted")}
}

type supervisedLeaseRenewer func(context.Context,configsnapshot.WorkerLeaseKey,int64,time.Duration)(int64,error)
func(f supervisedLeaseRenewer) Renew(ctx context.Context,key configsnapshot.WorkerLeaseKey,revision int64,ttl time.Duration)(int64,error){
 return f(ctx,key,revision,ttl)
}

func TestSupervisedLeaseGateStopsAfterSupervisorCancellation(t *testing.T){
 key:=configsnapshot.WorkerLeaseKey{TenantID:"supervised-tenant",Generation:1,WorkerID:"worker.boot-1",LeaseID:"lease-one"}
 receipt:=configsnapshot.RuntimeActivation{Generation:1,SnapshotVersion:"snapshot",RuntimeVersion:"runtime",WorkerIDs:[]string{key.WorkerID}}
 supervisor,err:=configsnapshot.NewWorkerLeaseSupervisor(key,supervisedLeaseRenewer(func(_ context.Context,got configsnapshot.WorkerLeaseKey,rev int64,_ time.Duration)(int64,error){
  if got!=key{return 0,errors.New("wrong identity")}
  return rev+1,nil
 }),1,3*time.Second,time.Second,100*time.Millisecond)
 if err!=nil{t.Fatal(err)}
 ctx,stop:=context.WithCancel(context.Background());defer stop()
 gate:=&EffectiveAuctionGate{tenant:key.TenantID,worker:key.WorkerID,sourceFenced:true,timeout:time.Second,read:func(context.Context,string)(configsnapshot.RuntimeActivation,bool,error){return receipt,true,nil}}
 reads,served:=0,0
 cancelDuringRead:=false
 gate.lease=&leaseAdmission{key:key,ready:supervisor.Ready,read:func(_ context.Context,got configsnapshot.WorkerLeaseKey)(bool,error){
  reads++
  if got!=key{t.Fatal("wrong key")}
  if cancelDuringRead{stop()}
  return true,nil // DB lease can still be valid after local supervisor stops.
 }}
 stage:=&StagedWorkerRuntime{identity:preparedConfirmation{tenant:key.TenantID,generation:1,snapshotVersion:"snapshot",runtimeVersion:"runtime"},worker:key.WorkerID,sourceFenced:true,handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){served++;w.WriteHeader(http.StatusOK)})}
 if err:=gate.Adopt(context.Background(),stage);err==nil||reads!=0{t.Fatal("unstarted supervisor admitted stage or consulted lease")}
 done:=make(chan error,1)
 go func(){done<-supervisor.Run(ctx)}()
 defer func(){stop();select{case <-done:case <-time.After(time.Second):t.Error("supervisor did not exit")}}()
 deadline:=time.After(time.Second)
 for !supervisor.Ready(key){
  select{case <-deadline:t.Fatal("supervisor not ready");case <-time.After(time.Millisecond):}
 }
 if err:=gate.Adopt(context.Background(),stage);err!=nil{t.Fatal(err)}
 send:=func(want int){
  t.Helper()
  w:=httptest.NewRecorder();gate.ServeHTTP(w,httptest.NewRequest(http.MethodPost,"/v1/auction",nil))
  if w.Code!=want{t.Fatalf("status %d want %d",w.Code,want)}
 }
 send(200)
 cancelDuringRead=true
 send(503)
 before:=reads
 send(503)
 if reads!=before||served!=1{t.Fatal("stopped supervisor reached lease DB or first handler")}
 if err:=gate.Adopt(context.Background(),stage);err==nil{t.Fatal("stopped supervisor readopted stage")}
 if g,err:=NewSupervisedSourceFencedEffectiveAuctionGate(key,nil,nil,nil,time.Second);err==nil||g!=nil{t.Fatal("missing supervisor accepted")}
}
