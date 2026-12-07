package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
)

// BoundRuntime restores the immutable manifest and its exact projection for
// a specified historical or current generation. The tuple is observational,
// not authority to activate or to reconcile a superseded generation.
// No raw hash-only binding is treated as a persisted full manifest.
func(r *RegistryReader) BoundRuntime(ctx context.Context,tenant string,generation int64)(*Snapshot,*RuntimeManifest,bool,error){
 if r==nil||r.db==nil||!validID(tenant)||generation<=0{
  return nil,nil,false,errors.New("invalid bound runtime lookup")
 }
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return nil,nil,false,err};defer tx.Rollback()
 var snapshotVersion,runtimeVersion string
 var manifestBytes []byte
 err=tx.QueryRowContext(ctx,"SELECT snapshot_version,runtime_version,canonical_bytes FROM adtech_config.read_bound_runtime_manifest($1,$2)",tenant,generation).Scan(&snapshotVersion,&runtimeVersion,&manifestBytes)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return nil,nil,false,err}
  if err:=ctx.Err();err!=nil{return nil,nil,false,err}
  return nil,nil,false,nil
 }
 if err!=nil{return nil,nil,false,err}
 if !validVersion(snapshotVersion)||!validRuntimeTarget(runtimeVersion){
  return nil,nil,false,errors.New("invalid persisted runtime identity")
 }
 var snapshotBytes []byte
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.read_snapshot($1,$2)",tenant,snapshotVersion).Scan(&snapshotBytes);err!=nil{return nil,nil,false,err}
 s,err:=Restore(tenant,snapshotVersion,snapshotBytes)
 if err!=nil{return nil,nil,false,err}
 m,err:=RestoreRuntime(s,tenant,runtimeVersion,manifestBytes)
 if err!=nil{return nil,nil,false,err}
 if err:=tx.Commit();err!=nil{return nil,nil,false,err}
 if err:=ctx.Err();err!=nil{return nil,nil,false,err}
 return s,m,true,nil
}

// ReconcileStored recovers exact persisted inputs after a failed or
// uncertain reconciliation. ReconcileVerified rechecks the current desired
// generation and re-enters both SQL fences. Historical readability never
// permits advancing an old generation. No lookup or source write is done
// when no full manifest is bound.
func(r *ProjectionReconciler) ReconcileStored(ctx context.Context,tenant string,generation int64)error{
 if r==nil||r.reader==nil{return errors.New("missing projection reconciler")}
 _,m,found,err:=r.reader.BoundRuntime(ctx,tenant,generation)
 if err!=nil{return fmt.Errorf("read bound runtime: %w",err)}
 if !found{return errors.New("no bound runtime manifest")}
 return r.ReconcileVerified(ctx,tenant,generation,m)
}
