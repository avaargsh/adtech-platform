package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "strings"
)

// ProjectionConfirmation records source installation evidence observed for
// one desired generation. It is not activation, a worker ACK, or proof of a
// complete runtime hash.
type ProjectionConfirmation struct {
 Generation int64
 SnapshotVersion string
 RuntimeVersion string
 RouteCount int
}

type ProjectionReconciler struct {
 db *sql.DB
 reader *RegistryReader
 installer *PolicyInstaller
 verifier *PolicyVerifier
}

func NewProjectionReconciler(db *sql.DB,reader *RegistryReader,installer *PolicyInstaller,verifier *PolicyVerifier)(*ProjectionReconciler,error){
 if db==nil||reader==nil||reader.db==nil||installer==nil||installer.db==nil||verifier==nil||verifier.db==nil {
  return nil,errors.New("missing projection reconciliation authority")
 }
 return &ProjectionReconciler{db:db,reader:reader,installer:installer,verifier:verifier},nil
}

func validRuntimeTarget(version string)bool{
 return strings.HasPrefix(version,"runtime-")&&validVersion(strings.TrimPrefix(version,"runtime-"))
}

// Reconcile is the older trusted projection-only primitive. It does not
// prove or retain a full runtime manifest. Prefer ReconcileRegistered for
// new orchestration. It attempts the caller's exact desired identity, never silently
// adopts a newer generation or chooses a runtime version. A committed binding
// survives failed/uncertain source installation. Retry the same tuple. A
// superseded attempt may leave staged source rows but cannot confirm that
// generation as current. This is not a distributed transaction.
func(r *ProjectionReconciler) Reconcile(ctx context.Context,tenant string,generation int64,snapshotVersion,runtimeVersion string)error{
 if !validID(tenant)||generation<=0||!validVersion(snapshotVersion)||!validRuntimeTarget(runtimeVersion){
  return errors.New("invalid projection reconciliation identity")
 }
 current,s,found,err:=r.reader.Desired(ctx,tenant)
 if err!=nil{return fmt.Errorf("read desired: %w",err)}
 if !found||current!=generation||s.Version()!=snapshotVersion{return errors.New("desired projection superseded or mismatched")}
 if err:=r.bind(ctx,generation,s,runtimeVersion);err!=nil{return fmt.Errorf("bind projection: %w",err)}
 if _,err:=r.installer.Install(ctx,runtimeVersion,s);err!=nil{return fmt.Errorf("install projection: %w",err)}
 count,err:=r.verifier.Verify(ctx,runtimeVersion,s)
 if err!=nil{return fmt.Errorf("verify projection: %w",err)}
 if err:=r.confirm(ctx,generation,s,runtimeVersion,count);err!=nil{return fmt.Errorf("confirm projection: %w",err)}
 return nil
}

// ReconcileRegistered restores the complete historical manifest before any
// binding or source installation. The caller supplies exact trusted desired
// and runtime identities; no current manifest is substituted implicitly.
// The registry must contain that same identity in the binding authority.
func(r *ProjectionReconciler) ReconcileRegistered(ctx context.Context,tenant string,generation int64,snapshotVersion,runtimeVersion string,registry *RuntimeRegistryReader)error{
 if r==nil||r.db==nil||r.reader==nil||r.installer==nil||r.verifier==nil||
  registry==nil||!validID(tenant)||generation<=0||!validVersion(snapshotVersion)||!validRuntimeTarget(runtimeVersion){
  return errors.New("invalid registered reconciliation identity")
 }
 m,s,found,err:=registry.Get(ctx,tenant,runtimeVersion)
 if err!=nil{return fmt.Errorf("read registered runtime: %w",err)}
 if !found||s.Version()!=snapshotVersion{return errors.New("registered runtime absent or projection mismatch")}
 return r.reconcileVerified(ctx,tenant,generation,m,true)
}

// ReconcileBound recovers the already recorded generation target without a
// caller-retained manifest or digest. It never chooses an unbound target or
// replaces the historical identity with the latest desired configuration.
// Require the immutable registered-generation link, not merely a matching
// manifest elsewhere in the registry. Legacy raw binds require an explicit
// registered reconciliation of the same current exact target first.
// ReconcileRegistered revalidates the documents and fences current generation.
func(r *ProjectionReconciler) ReconcileBound(ctx context.Context,tenant string,generation int64,registry *RuntimeRegistryReader)error{
 if r==nil||registry==nil||registry.db==nil||!validID(tenant)||generation<=0{
  return errors.New("invalid bound reconciliation identity")
 }
 tx,err:=registry.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return err};defer tx.Rollback()
 var snapshotVersion,runtimeVersion string
 err=tx.QueryRowContext(ctx,"SELECT snapshot_version,runtime_version FROM adtech_config.read_registered_binding($1,$2)",tenant,generation).Scan(&snapshotVersion,&runtimeVersion)
 if err==sql.ErrNoRows{return errors.New("no registered runtime bound to generation")}
 if err!=nil{return err}
 if err:=tx.Commit();err!=nil{return err}
 if err:=ctx.Err();err!=nil{return err}
 // Registered binding link and registry rows are immutable; the separate source operation
 // still performs canonical restore and checks the publication fence.
 return r.ReconcileRegistered(ctx,tenant,generation,snapshotVersion,runtimeVersion,registry)
}

// ReconcileVerified validates the manifest against the current canonical
// desired snapshot before any control binding or source mutation. SQL
// still fences bind and confirm separately; a superseded attempt may
// leave immutable staged source rows but cannot confirm a stale generation.
// The caller must retain the exact manifest for retries. The registered
// entry point is required for durable historical recovery. This is not activation.
func(r *ProjectionReconciler) ReconcileVerified(ctx context.Context,tenant string,generation int64,m *RuntimeManifest)error{
 return r.reconcileVerified(ctx,tenant,generation,m,false)
}

func(r *ProjectionReconciler) reconcileVerified(ctx context.Context,tenant string,generation int64,m *RuntimeManifest,registered bool)error{
 if r==nil||r.reader==nil||r.installer==nil||r.verifier==nil||r.db==nil||
  !validID(tenant)||generation<=0||m==nil||m.TenantID()!=tenant{
  return errors.New("invalid verified reconciliation identity")
 }
 current,s,found,err:=r.reader.Desired(ctx,tenant)
 if err!=nil{return fmt.Errorf("read desired: %w",err)}
 if !found||current!=generation{return errors.New("desired projection superseded or mismatched")}
 verified,err:=RestoreRuntime(s,tenant,m.Version(),m.Canonical())
 if err!=nil{return fmt.Errorf("verify runtime manifest: %w",err)}
 runtime:=verified.Version()
 if registered{
  if err:=r.record(ctx,generation,"SELECT adtech_config.bind_registered_projection($1,$2,$3,$4)",tenant,generation,s.Version(),runtime);err!=nil{return fmt.Errorf("bind registered projection: %w",err)}
 }else if err:=r.bind(ctx,generation,s,runtime);err!=nil{return fmt.Errorf("bind verified projection: %w",err)}
 if _,err:=r.installer.InstallVerified(ctx,verified,s);err!=nil{return fmt.Errorf("install verified projection: %w",err)}
 count,err:=r.verifier.Verify(ctx,runtime,s)
 if err!=nil{return fmt.Errorf("verify projection: %w",err)}
 if err:=r.confirm(ctx,generation,s,runtime,count);err!=nil{return fmt.Errorf("confirm verified projection: %w",err)}
 return nil
}

func(r *ProjectionReconciler) bind(ctx context.Context,generation int64,s *Snapshot,runtime string)error{
 return r.record(ctx,generation,"SELECT adtech_config.bind_projection($1,$2,$3,$4)",s.TenantID(),generation,s.Version(),runtime)
}
func(r *ProjectionReconciler) confirm(ctx context.Context,generation int64,s *Snapshot,runtime string,count int)error{
 if count!=len(s.Routes()){return errors.New("unexpected verified route count")}
 return r.record(ctx,generation,"SELECT adtech_config.confirm_projection($1,$2,$3,$4,$5)",s.TenantID(),generation,s.Version(),runtime,count)
}
func(r *ProjectionReconciler) record(ctx context.Context,generation int64,q string,args ...any)error{
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err};defer tx.Rollback()
 var recorded int64
 if err:=tx.QueryRowContext(ctx,q,args...).Scan(&recorded);err!=nil{return err}
 if recorded!=generation{return errors.New("unexpected recorded projection generation")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// CurrentProjectionConfirmation returns evidence only for the desired
// generation visible in this read snapshot; absence does not imply source
// rows are absent. Never use this observational result as activation authority.
func(r *RegistryReader) CurrentProjectionConfirmation(ctx context.Context,tenant string)(ProjectionConfirmation,bool,error){
 if !validID(tenant){return ProjectionConfirmation{},false,errors.New("invalid projection tenant")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return ProjectionConfirmation{},false,err};defer tx.Rollback()
 var c ProjectionConfirmation
 err=tx.QueryRowContext(ctx,"SELECT generation,snapshot_version,runtime_version,route_count FROM adtech_config.read_current_projection_confirmation($1)",tenant).Scan(&c.Generation,&c.SnapshotVersion,&c.RuntimeVersion,&c.RouteCount)
 if err!=nil&&err!=sql.ErrNoRows{return ProjectionConfirmation{},false,err}
 found:=err==nil
 if found{
  if c.Generation<=0||!validVersion(c.SnapshotVersion)||!validRuntimeTarget(c.RuntimeVersion)||c.RouteCount<1||c.RouteCount>MaxRoutes{
   return ProjectionConfirmation{},false,errors.New("invalid projection confirmation")
  }
  // The trusted SQL capability cannot enforce full canonical semantics.
  // Do not return a confirmation for a malformed registered snapshot.
  var raw []byte
  if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.read_snapshot($1,$2)",tenant,c.SnapshotVersion).Scan(&raw);err!=nil{return ProjectionConfirmation{},false,err}
  s,err:=Restore(tenant,c.SnapshotVersion,raw)
  if err!=nil{return ProjectionConfirmation{},false,err}
  if c.RouteCount!=len(s.Routes()){return ProjectionConfirmation{},false,errors.New("projection confirmation count mismatch")}
 }
 if err:=tx.Commit();err!=nil{return ProjectionConfirmation{},false,err}
 if err:=ctx.Err();err!=nil{return ProjectionConfirmation{},false,err}
 return c,found,nil
}
