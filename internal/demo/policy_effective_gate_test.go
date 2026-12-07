package demo

import (
 "context"
 "errors"
 "net/http"
 "net/http/httptest"
 "sync"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func TestEffectiveAuctionGatePinsInFlightAndRejectsStale(t *testing.T){
 ctx:=context.Background()
 const tenant="gate-tenant"
 const worker="gate-worker"
 var mu sync.Mutex
 var authority configsnapshot.RuntimeActivation
 present:=false
 failed:=false
 gate:=&EffectiveAuctionGate{tenant:tenant,worker:worker,timeout:time.Second,read:func(context.Context,string)(configsnapshot.RuntimeActivation,bool,error){
  mu.Lock();defer mu.Unlock()
  if failed{return configsnapshot.RuntimeActivation{},false,errors.New("read failed")}
  return authority,present,nil
 }}
 set:=func(g int64,workers ...string){mu.Lock();defer mu.Unlock();authority=configsnapshot.RuntimeActivation{Generation:g,SnapshotVersion:"snapshot",RuntimeVersion:"runtime",WorkerIDs:workers};present=true}
 entered,release,done:=make(chan struct{}),make(chan struct{}),make(chan struct{})
 var releaseOnce sync.Once
 unblock:=func(){releaseOnce.Do(func(){close(release)})}
 defer unblock()
 old:=&StagedWorkerRuntime{identity:preparedConfirmation{tenant:tenant,generation:1,snapshotVersion:"snapshot",runtimeVersion:"runtime"},worker:worker,handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){close(entered);<-release;w.Write([]byte("old"))})}
 next:=&StagedWorkerRuntime{identity:preparedConfirmation{tenant:tenant,generation:2,snapshotVersion:"snapshot",runtimeVersion:"runtime"},worker:worker,handler:http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.Write([]byte("new"))})}
 send:=func(path string)*httptest.ResponseRecorder{r:=httptest.NewRecorder();gate.ServeHTTP(r,httptest.NewRequest(http.MethodPost,path,nil));return r}
 if err:=gate.Adopt(ctx,old);err==nil{t.Fatal("adopted absent authority")}
 if r:=send("/v1/auction");r.Code!=503{t.Fatal(r.Code)}
 set(1,"other-worker")
 if err:=gate.Adopt(ctx,old);err==nil{t.Fatal("unselected worker adopted")}
 set(1,worker)
 if err:=gate.Adopt(ctx,old);err!=nil{t.Fatal(err)}
 if err:=gate.Adopt(ctx,next);err==nil{t.Fatal("adopted newer generation before activation")}
 oldResponse:=httptest.NewRecorder()
 go func(){defer close(done);gate.ServeHTTP(oldResponse,httptest.NewRequest(http.MethodPost,"/v1/auction",nil))}()
 select{case <-entered:case <-time.After(time.Second):t.Fatal("old handler not entered")}
 set(2,worker)
 if r:=send("/v1/auction");r.Code!=503{t.Fatal("stale stage admitted new request")}
 if err:=gate.Adopt(ctx,next);err!=nil{t.Fatal(err)}
 if r:=send("/v1/auction");r.Code!=200||r.Body.String()!="new"{t.Fatalf("new admission %+v",r)}
 unblock()
 select{case <-done:case <-time.After(time.Second):t.Fatal("old request did not drain")}
 if oldResponse.Code!=200||oldResponse.Body.String()!="old"{t.Fatal("in-flight handler switched")}
 // A late old authority read cannot overwrite the already adopted generation.
 set(1,worker)
 if err:=gate.Adopt(ctx,old);err==nil{t.Fatal("local generation rewound")}
 set(2,worker)
 if err:=gate.Adopt(ctx,next);err!=nil{t.Fatal("exact local retry failed",err)}
 mu.Lock();failed=true;mu.Unlock()
 if r:=send("/v1/auction");r.Code!=503{t.Fatal("authority failure fell back to cache")}
 if r:=send("/v1/impressions");r.Code!=404{t.Fatal("auction gate exposed billing")}
}
