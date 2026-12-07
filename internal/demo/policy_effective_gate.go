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
 claimBound bool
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
 active atomic.Pointer[StagedWorkerRuntime]
 requireFenced bool
 requireClaimBound bool
}

func NewEffectiveAuctionGate(tenant,worker string,registry *configsnapshot.RuntimeRegistryReader,timeout time.Duration)(*EffectiveAuctionGate,error){
 if tenant==""||worker==""||registry==nil||timeout<=0||timeout>2*time.Second{return nil,errors.New("invalid effective auction gate authority")}
 return &EffectiveAuctionGate{tenant:tenant,worker:worker,timeout:timeout,read:func(ctx context.Context,tenant string)(configsnapshot.RuntimeActivation,bool,error){
  a,_,_,found,err:=registry.EffectiveRuntime(ctx,tenant)
  return a,found,err
 }},nil
}

// NewFencedEffectiveAuctionGate refuses legacy worker tokens. The selected
// handler must use the source admission and canonical reservation functions.
func NewFencedEffectiveAuctionGate(tenant,worker string,registry *configsnapshot.RuntimeRegistryReader,timeout time.Duration)(*EffectiveAuctionGate,error){
 g,err:=NewEffectiveAuctionGate(tenant,worker,registry,timeout)
 if err!=nil{return nil,err}
 g.requireFenced=true
 return g,nil
}

// NewClaimBoundEffectiveAuctionGate admits only staged claim-bound tokens.
func NewClaimBoundEffectiveAuctionGate(tenant,worker string,registry *configsnapshot.RuntimeRegistryReader,timeout time.Duration)(*EffectiveAuctionGate,error){
 g,err:=NewFencedEffectiveAuctionGate(tenant,worker,registry,timeout)
 if err!=nil{return nil,err}
 g.requireClaimBound=true
 return g,nil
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
 if s==nil||s.handler==nil||(g.requireFenced&&!s.sourceFenced)||(g.requireClaimBound&&!s.claimBound)||s.identity.tenant!=g.tenant||s.worker!=g.worker||
  s.identity.generation!=a.Generation||s.identity.snapshotVersion!=a.SnapshotVersion||s.identity.runtimeVersion!=a.RuntimeVersion{return false}
 for _,worker:=range a.WorkerIDs{if worker==g.worker{return true}}
 return false
}

// Adopt never publishes or activates anything. It installs a previously
// staged handler only upon an exact effective read, and does not rewind
// its local generation even if concurrent adoption results arrive late.
func(g *EffectiveAuctionGate) Adopt(ctx context.Context,s *StagedWorkerRuntime)error{
 if g==nil||s==nil||s.identity.tenant!=g.tenant||s.worker!=g.worker{return errors.New("staged runtime identity mismatch")}
 a,err:=g.receipt(ctx);if err!=nil{return err}
 if !g.matches(a,s){return errors.New("staged runtime not selected by effective receipt")}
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
 a,err:=g.receipt(r.Context())
 if err!=nil{http.Error(w,"effective runtime unavailable",http.StatusServiceUnavailable);return}
 s:=g.active.Load()
 if !g.matches(a,s)||r.Context().Err()!=nil{http.Error(w,"effective worker unavailable",http.StatusServiceUnavailable);return}
 // Keep this exact handler reference for the admitted request. Never
 // consult the local pointer again or retry under a newer generation.
 s.handler.ServeHTTP(w,r)
}
