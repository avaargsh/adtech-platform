package demo

import (
 "context"
 "database/sql"
 "errors"
 "net/http"
 "sync/atomic"
 "time"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// StagedWorkerRuntime holds an in-process handler built and acknowledged
// for one exact worker incarnation and generation. Its fields are private;
// a historical-only preparation cannot create this token.
type StagedWorkerRuntime struct {
 identity preparedConfirmation
 worker string
 handler http.Handler
 sourceFenced bool
 leaseID string // source20 stages require an exact lease-aware gate
}

func(p *PreparedPolicyRuntime) BuildAndStageWorkerRuntime(ctx context.Context,worker string,acker *configsnapshot.RuntimePreparationAcker,trader,delivery,billing *sql.DB)(*StagedWorkerRuntime,error){
 h,err:=p.BuildAndAcknowledge(ctx,worker,acker,trader,delivery,billing)
 if err!=nil{return nil,err}
 return &StagedWorkerRuntime{identity:*p.confirmed,worker:worker,handler:h},nil
}

type effectiveReceiptReader func(context.Context,string)(configsnapshot.RuntimeActivation,bool,error)

// EffectiveAuctionGate is an opt-in, single-tenant, private synthetic
// admission boundary. Every auction checks the independently committed
// effective receipt and selects one matching local immutable handler.
// Admission linearizes at the read snapshot; an admitted in-flight
// request retains that handler. This is NOT a source-side write fence,
// distributed worker lease, historical router or production RTB path.
type EffectiveAuctionGate struct {
 tenant,worker string
 timeout time.Duration
 read effectiveReceiptReader
 sourceFenced bool
 lease *leaseAdmission
 drain runtimeDrain
 active atomic.Pointer[StagedWorkerRuntime]
}

func NewEffectiveAuctionGate(tenant,worker string,registry *configsnapshot.RuntimeRegistryReader,timeout time.Duration)(*EffectiveAuctionGate,error){
 if tenant==""||worker==""||registry==nil||timeout<=0||timeout>2*time.Second{return nil,errors.New("invalid effective auction gate authority")}
 return &EffectiveAuctionGate{tenant:tenant,worker:worker,timeout:timeout,read:func(ctx context.Context,tenant string)(configsnapshot.RuntimeActivation,bool,error){
  a,_,_,found,err:=registry.EffectiveRuntime(ctx,tenant)
  return a,found,err
 }},nil
}

func(g *EffectiveAuctionGate) receipt(ctx context.Context)(configsnapshot.RuntimeActivation,error){
 if g==nil||g.read==nil||g.timeout<=0{return configsnapshot.RuntimeActivation{},errors.New("missing effective auction gate")}
 bounded,cancel:=context.WithTimeout(ctx,g.timeout);defer cancel()
 a,found,err:=g.read(bounded,g.tenant)
 if err!=nil{return configsnapshot.RuntimeActivation{},err}
 if err:=bounded.Err();err!=nil{return configsnapshot.RuntimeActivation{},err}
 if !found{return configsnapshot.RuntimeActivation{},errors.New("effective runtime absent")}
 return a,nil
}
func(g *EffectiveAuctionGate) matches(a configsnapshot.RuntimeActivation,s *StagedWorkerRuntime)bool{
 if s==nil||s.handler==nil||s.sourceFenced!=g.sourceFenced||s.identity.tenant!=g.tenant||s.worker!=g.worker||
  s.identity.generation!=a.Generation||s.identity.snapshotVersion!=a.SnapshotVersion||s.identity.runtimeVersion!=a.RuntimeVersion{return false}
 if s.leaseID!=""&&(g.lease==nil||g.lease.key.LeaseID!=s.leaseID){return false}
 for _,worker:=range a.WorkerIDs{if worker==g.worker{return true}}
 return false
}

// Adopt never publishes or activates anything. It installs a previously
// staged handler only upon an exact effective read, and does not rewind
// its local generation even if concurrent adoption results arrive late.
func(g *EffectiveAuctionGate) Adopt(ctx context.Context,s *StagedWorkerRuntime)error{
 if g==nil||s==nil||s.identity.tenant!=g.tenant||s.worker!=g.worker{return errors.New("staged runtime identity mismatch")}
 if !g.drain.enter(){return errors.New("effective gate draining")}
 defer g.drain.leave()
 a,err:=g.receipt(ctx);if err!=nil{return err}
 if !g.matches(a,s){return errors.New("staged runtime not selected by effective receipt")}
 if err:=g.requireLiveLease(ctx,s);err!=nil{return err}
 g.drain.mu.Lock();defer g.drain.mu.Unlock()
 if g.drain.draining{return errors.New("effective gate draining")}
 for{
  if err:=ctx.Err();err!=nil{return err}
  old:=g.active.Load()
  if old==s{return nil}
  if old!=nil&&old.identity.generation>=s.identity.generation{return errors.New("local effective generation already adopted or newer")}
  if g.active.CompareAndSwap(old,s){return nil}
 }
}

func(g *EffectiveAuctionGate) ServeHTTP(w http.ResponseWriter,r *http.Request){
 // This gate deliberately grants no impression, health, or billing route.
 if r.URL.Path!="/v1/auction"{http.NotFound(w,r);return}
 if r.Method!=http.MethodPost{w.Header().Set("Allow",http.MethodPost);http.Error(w,"method not allowed",http.StatusMethodNotAllowed);return}
 if g==nil||!g.drain.enter(){http.Error(w,"effective gate draining",http.StatusServiceUnavailable);return}
 defer g.drain.leave()
 a,err:=g.receipt(r.Context())
 if err!=nil{http.Error(w,"effective runtime unavailable",http.StatusServiceUnavailable);return}
 s:=g.active.Load()
 if !g.matches(a,s)||r.Context().Err()!=nil{http.Error(w,"effective worker unavailable",http.StatusServiceUnavailable);return}
 if err:=g.requireLiveLease(r.Context(),s);err!=nil{http.Error(w,"worker lease unavailable",http.StatusServiceUnavailable);return}
 // Keep this exact handler reference for the admitted request. Never
 // consult the local pointer again or retry under a newer generation.
 if draining,_:=g.drain.status();draining||r.Context().Err()!=nil{http.Error(w,"effective gate draining or canceled",http.StatusServiceUnavailable);return}
 s.handler.ServeHTTP(w,r)
}
