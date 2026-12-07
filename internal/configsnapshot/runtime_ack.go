package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
)

// RuntimePreparationACK is immutable point-in-time worker preparation
// evidence. It is not an active version, health signal or serving grant.
type RuntimePreparationACK struct {
 Generation int64
 WorkerID, SnapshotVersion, RuntimeVersion string
}

type RuntimePreparationAcker struct{db *sql.DB}
func NewRuntimePreparationAcker(db *sql.DB)(*RuntimePreparationAcker,error){
 if db==nil{return nil,errors.New("missing runtime ACK database")}
 return &RuntimePreparationAcker{db:db},nil
}

// Record uses the trusted ACK capability after successful preparation.
// Retry ambiguous commits with the same identity; even exact historical
// replays fail if a newer desired generation has committed.
func(a *RuntimePreparationAcker) Record(ctx context.Context,tenant string,generation int64,worker,snapshotVersion,runtimeVersion string)error{
 if a==nil||a.db==nil||!validID(tenant)||generation<=0||!validID(worker)||!validVersion(snapshotVersion)||!validRuntimeTarget(runtimeVersion){
  return errors.New("invalid runtime preparation ACK identity")
 }
 tx,err:=a.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err};defer tx.Rollback()
 var stored int64
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.record_runtime_preparation_ack($1,$2,$3,$4,$5)",tenant,generation,worker,snapshotVersion,runtimeVersion).Scan(&stored);err!=nil{return err}
 if stored!=generation{return errors.New("unexpected preparation ACK generation")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// CurrentPreparationACK only observes evidence for the current desired
// generation in one MVCC snapshot. Revalidate both canonical documents;
// a trusted SQL ACK writer cannot itself establish semantic validity.
func(r *RuntimeRegistryReader) CurrentPreparationACK(ctx context.Context,tenant,worker string)(RuntimePreparationACK,bool,error){
 if r==nil||r.db==nil||!validID(tenant)||!validID(worker){return RuntimePreparationACK{},false,errors.New("invalid runtime ACK lookup")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return RuntimePreparationACK{},false,err};defer tx.Rollback()
 var a RuntimePreparationACK
 var manifestBytes,snapshotBytes []byte
 err=tx.QueryRowContext(ctx,"SELECT generation,worker_id,snapshot_version,runtime_version,manifest_bytes,snapshot_bytes FROM adtech_config.read_current_runtime_preparation_ack($1,$2)",tenant,worker).Scan(&a.Generation,&a.WorkerID,&a.SnapshotVersion,&a.RuntimeVersion,&manifestBytes,&snapshotBytes)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return RuntimePreparationACK{},false,err}
  if err:=ctx.Err();err!=nil{return RuntimePreparationACK{},false,err}
  return RuntimePreparationACK{},false,nil
 }
 if err!=nil{return RuntimePreparationACK{},false,err}
 if a.Generation<=0||a.WorkerID!=worker||!validVersion(a.SnapshotVersion)||!validRuntimeTarget(a.RuntimeVersion){return RuntimePreparationACK{},false,errors.New("invalid persisted runtime ACK identity")}
 s,err:=Restore(tenant,a.SnapshotVersion,snapshotBytes)
 if err!=nil{return RuntimePreparationACK{},false,err}
 if _,err:=RestoreRuntime(s,tenant,a.RuntimeVersion,manifestBytes);err!=nil{return RuntimePreparationACK{},false,err}
 if err:=tx.Commit();err!=nil{return RuntimePreparationACK{},false,err}
 if err:=ctx.Err();err!=nil{return RuntimePreparationACK{},false,err}
 return a,true,nil
}
