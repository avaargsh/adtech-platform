package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "sort"

 "github.com/lib/pq"
)

// RuntimeActivation is durable controller evidence, not worker liveness,
// approval, a lease, or permission for a handler to accept requests.
type RuntimeActivation struct {
 Generation, ExpectedEffectiveGeneration int64
 OperationID, SnapshotVersion, RuntimeVersion string
 WorkerIDs []string
}
type RuntimeActivator struct {
 db *sql.DB
 registry *RuntimeRegistryReader
}
func NewRuntimeActivator(db *sql.DB,registry *RuntimeRegistryReader)(*RuntimeActivator,error){
 if db==nil||registry==nil||registry.db==nil{return nil,errors.New("missing runtime activation authority")}
 return &RuntimeActivator{db,registry},nil
}
func activationWorkers(ids []string)([]string,error){
 if len(ids)<1||len(ids)>32{return nil,errors.New("invalid activation worker count")}
 copyIDs:=append([]string(nil),ids...);sort.Strings(copyIDs)
 for i,id:=range copyIDs{
  if !validID(id)||(i>0&&id==copyIDs[i-1]){return nil,errors.New("invalid activation worker identity")}
 }
 return copyIDs,nil
}
func validActivation(a RuntimeActivation)bool{
 return a.Generation>0&&a.ExpectedEffectiveGeneration>=0&&a.ExpectedEffectiveGeneration<a.Generation&&
  validID(a.OperationID)&&validVersion(a.SnapshotVersion)&&validRuntimeTarget(a.RuntimeVersion)
}

// Activate validates the canonical bound target before invoking the SQL
// capability; the SQL transaction independently checks the publication
// fence, effective CAS, explicit ACK set and exact operation retry.
// The pools must target the same intended control database.
func(a *RuntimeActivator) Activate(ctx context.Context,tenant string,req RuntimeActivation)error{
 if a==nil||a.db==nil||a.registry==nil||!validID(tenant)||!validActivation(req){
  return errors.New("invalid runtime activation identity")
 }
 workers,err:=activationWorkers(req.WorkerIDs);if err!=nil{return err}
 m,s,found,err:=a.registry.BoundRuntime(ctx,tenant,req.Generation)
 if err!=nil{return err}
 if !found||m.Version()!=req.RuntimeVersion||s.Version()!=req.SnapshotVersion{return errors.New("bound activation target missing or mismatched")}
 tx,err:=a.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{return err};defer tx.Rollback()
 var g int64
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5,$6,$7)",tenant,req.Generation,req.OperationID,req.ExpectedEffectiveGeneration,req.SnapshotVersion,req.RuntimeVersion,pq.Array(workers)).Scan(&g);err!=nil{return err}
 if g!=req.Generation{return errors.New("unexpected activation generation")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// EffectiveRuntime reads the last committed effective generation, even
// when desired has advanced. This is not a serving or health observation.
func(r *RuntimeRegistryReader) EffectiveRuntime(ctx context.Context,tenant string)(RuntimeActivation,*RuntimeManifest,*Snapshot,bool,error){
 if r==nil||r.db==nil||!validID(tenant){return RuntimeActivation{},nil,nil,false,errors.New("invalid effective runtime lookup")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true});if err!=nil{return RuntimeActivation{},nil,nil,false,err};defer tx.Rollback()
 var a RuntimeActivation
 var rawM,rawS []byte
 err=tx.QueryRowContext(ctx,"SELECT generation,operation_id,expected_effective_generation,snapshot_version,runtime_version,worker_ids,manifest_bytes,snapshot_bytes FROM adtech_config.read_effective_runtime($1)",tenant).Scan(&a.Generation,&a.OperationID,&a.ExpectedEffectiveGeneration,&a.SnapshotVersion,&a.RuntimeVersion,pq.Array(&a.WorkerIDs),&rawM,&rawS)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return RuntimeActivation{},nil,nil,false,err}
  if err:=ctx.Err();err!=nil{return RuntimeActivation{},nil,nil,false,err}
  return RuntimeActivation{},nil,nil,false,nil
 }
 if err!=nil{return RuntimeActivation{},nil,nil,false,err}
 canonical,err:=activationWorkers(a.WorkerIDs)
 if err!=nil||!validActivation(a){return RuntimeActivation{},nil,nil,false,errors.New("invalid effective activation receipt")}
 for i,id:=range canonical{if a.WorkerIDs[i]!=id{return RuntimeActivation{},nil,nil,false,errors.New("noncanonical effective worker set")}}
 s,err:=Restore(tenant,a.SnapshotVersion,rawS);if err!=nil{return RuntimeActivation{},nil,nil,false,err}
 m,err:=RestoreRuntime(s,tenant,a.RuntimeVersion,rawM);if err!=nil{return RuntimeActivation{},nil,nil,false,err}
 if err:=tx.Commit();err!=nil{return RuntimeActivation{},nil,nil,false,err}
 if err:=ctx.Err();err!=nil{return RuntimeActivation{},nil,nil,false,err}
 return a,m,s,true,nil
}
