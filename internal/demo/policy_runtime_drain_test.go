package demo

import (
 "context"
 "errors"
 "net/http"
 "net/http/httptest"
 "sync"
 "sync/atomic"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func TestEffectiveGateDrainTracksPreflightAndPinnedRequest(t *testing.T){
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
 const tenant="drain-tenant"
 const worker="worker.boot-1"
 receipt:=configsnapshot.RuntimeActivation{Generation:1,SnapshotVersion:"snapshot",RuntimeVersion:"runtime",WorkerIDs:[]string{worker}}
 entered,release:=make(chan struct{}),make(chan struct{})
 reading,releaseRead:=make(chan struct{}),make(chan struct{})
 var once,readOnce sync.Once
 unblock:=func(){once.Do(func(){close(release)})};defer unblock()
 unblockRead:=func(){readOnce.Do(func(){close(releaseRead)})};defer unblockRead()
 var reads,served atomic.Int32
 gate:=&EffectiveAuctionGate{tenant:tenant,worker:worker,sourceFenced:true,timeout:2*time.Second,read:func(c context.Context,_ string)(configsnapshot.RuntimeActivation,bool,error){
  if reads.Add(1)==3{close(reading);select{case <-releaseRead:case <-c.Done():return configsnapshot.RuntimeActivation{},false,c.Err()}}
  return receipt,true,nil
 }}
 stage:=&StagedWorkerRuntime{identity:preparedConfirmation{tenant:tenant,generation:1,snapshotVersion:"snapshot",runtimeVersion:"runtime"},worker:worker,sourceFenced:true,handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if served.Add(1)==1{close(entered);<-release}
  w.WriteHeader(http.StatusOK)
 })}
 if err:=gate.Adopt(ctx,stage);err!=nil{t.Fatal(err)}
 send:=func()int{w:=httptest.NewRecorder();gate.ServeHTTP(w,httptest.NewRequest(http.MethodPost,"/v1/auction",nil).WithContext(ctx));return w.Code}
 wait:=func(ch <-chan struct{}){t.Helper();select{case <-ch:case <-ctx.Done():t.Fatal(ctx.Err())}}
 first,preflight:=make(chan int,1),make(chan int,1)
 go func(){first<-send()}();wait(entered)
 go func(){preflight<-send()}();wait(reading)
 if draining,n:=gate.DrainStatus();draining||n!=2{t.Fatalf("before drain: %v %d",draining,n)}
 stopped,stop:=context.WithCancel(ctx);stop()
 if err:=gate.Drain(stopped);!errors.Is(err,context.Canceled){t.Fatalf("canceled drain: %v",err)}
 if draining,n:=gate.DrainStatus();!draining||n!=2{t.Fatalf("after drain: %v %d",draining,n)}
 if code:=send();code!=503||reads.Load()!=3{t.Fatal("draining gate consulted authority or admitted new request")}
 if err:=gate.Adopt(ctx,stage);err==nil{t.Fatal("draining gate adopted stage")}
 done:=make(chan error,1);go func(){done<-gate.Drain(ctx)}()
 unblockRead()
 select{case code:=<-preflight:if code!=503{t.Fatalf("preflight escaped drain: %d",code)};case <-ctx.Done():t.Fatal(ctx.Err())}
 if draining,n:=gate.DrainStatus();!draining||n!=1{t.Fatalf("preflight not released: %v %d",draining,n)}
 select{case err:=<-done:t.Fatalf("drain completed before pinned request: %v",err);default:}
 unblock()
 select{case code:=<-first:if code!=200{t.Fatalf("pinned request changed: %d",code)};case <-ctx.Done():t.Fatal(ctx.Err())}
 select{case err:=<-done:if err!=nil{t.Fatal(err)};case <-ctx.Done():t.Fatal(ctx.Err())}
 if draining,n:=gate.DrainStatus();!draining||n!=0||served.Load()!=1{t.Fatalf("unexpected terminal state: %v %d %d",draining,n,served.Load())}
 if err:=gate.Drain(ctx);err!=nil{t.Fatal(err)}
 if code:=send();code!=503{t.Fatal("drained gate reopened")}
}
