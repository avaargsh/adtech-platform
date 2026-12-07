package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
)

// PutRuntime stores the exact verified runtime bytes and references an
// existing immutable partial snapshot. Retry uncertain outcomes with the
// same manifest and snapshot. This is not a desired or active pointer.
func(w *RegistryWriter) PutRuntime(ctx context.Context,s *Snapshot,m *RuntimeManifest)error{
 if w==nil||w.db==nil||m==nil||s==nil{return errors.New("missing runtime registry input")}
 verified,err:=RestoreRuntime(s,m.TenantID(),m.Version(),m.Canonical())
 if err!=nil{return err}
 tx,err:=w.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err};defer tx.Rollback()
 var state string
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",verified.TenantID(),verified.Version(),s.Version(),verified.Canonical()).Scan(&state);err!=nil{return err}
 if state!="stored"{return errors.New("unexpected runtime registry store state")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// GetRuntime restores both immutable documents in a single read-only MVCC
// snapshot. Absence is distinct from corruption, missing referenced content,
// cancellation or unavailable authority. No usable content escapes on error.
func(r *RegistryReader) GetRuntime(ctx context.Context,tenant,version string)(*RuntimeManifest,*Snapshot,bool,error){
 if r==nil||r.db==nil||!validID(tenant)||!validRuntimeTarget(version){return nil,nil,false,errors.New("invalid runtime registry lookup")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return nil,nil,false,err};defer tx.Rollback()
 var snapshotVersion string
 var raw []byte
 err=tx.QueryRowContext(ctx,"SELECT snapshot_version,canonical_bytes FROM adtech_config.read_runtime_manifest($1,$2)",tenant,version).Scan(&snapshotVersion,&raw)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return nil,nil,false,err}
  if err:=ctx.Err();err!=nil{return nil,nil,false,err}
  return nil,nil,false,nil
 }
 if err!=nil{return nil,nil,false,err}
 if !validVersion(snapshotVersion){return nil,nil,false,errors.New("invalid registered snapshot version")}
 var partial []byte
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.read_snapshot($1,$2)",tenant,snapshotVersion).Scan(&partial);err!=nil{return nil,nil,false,err}
 s,err:=Restore(tenant,snapshotVersion,partial)
 if err!=nil{return nil,nil,false,err}
 m,err:=RestoreRuntime(s,tenant,version,raw)
 if err!=nil{return nil,nil,false,err}
 if err:=tx.Commit();err!=nil{return nil,nil,false,err}
 if err:=ctx.Err();err!=nil{return nil,nil,false,err}
 return m,s,true,nil
}
