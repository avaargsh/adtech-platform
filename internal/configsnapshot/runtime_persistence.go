package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
)

// BoundRuntime restores the exact manifest and projection linked by the
// registered binding path. Historical lookup is not authority to activate.
// A legacy hash-only binding does not imply a registered link, even if the
// same runtime version happens to be present in the immutable registry.
func(r *RuntimeRegistryReader) BoundRuntime(ctx context.Context,tenant string,generation int64)(*RuntimeManifest,*Snapshot,bool,error){
 if r==nil||r.db==nil||!validID(tenant)||generation<=0{return nil,nil,false,errors.New("invalid bound runtime lookup")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return nil,nil,false,err};defer tx.Rollback()
 var snapshotVersion,runtimeVersion string
 var manifestBytes,snapshotBytes []byte
 err=tx.QueryRowContext(ctx,"SELECT snapshot_version,runtime_version,manifest_bytes,snapshot_bytes FROM adtech_config.read_bound_runtime_manifest($1,$2)",tenant,generation).Scan(&snapshotVersion,&runtimeVersion,&manifestBytes,&snapshotBytes)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return nil,nil,false,err}
  if err:=ctx.Err();err!=nil{return nil,nil,false,err}
  return nil,nil,false,nil
 }
 if err!=nil{return nil,nil,false,err}
 if !validVersion(snapshotVersion)||!validRuntimeTarget(runtimeVersion){return nil,nil,false,errors.New("invalid bound runtime identity")}
 s,err:=Restore(tenant,snapshotVersion,snapshotBytes)
 if err!=nil{return nil,nil,false,err}
 m,err:=RestoreRuntime(s,tenant,runtimeVersion,manifestBytes)
 if err!=nil{return nil,nil,false,err}
 if err:=tx.Commit();err!=nil{return nil,nil,false,err}
 if err:=ctx.Err();err!=nil{return nil,nil,false,err}
 return m,s,true,nil
}
