package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
)

type RuntimeRegistryWriter struct{db *sql.DB}
type RuntimeRegistryReader struct{db *sql.DB}

func NewRuntimeRegistryWriter(db *sql.DB)(*RuntimeRegistryWriter,error){
 if db==nil{return nil,errors.New("missing runtime registry writer database")}
 return &RuntimeRegistryWriter{db},nil
}
func NewRuntimeRegistryReader(db *sql.DB)(*RuntimeRegistryReader,error){
 if db==nil{return nil,errors.New("missing runtime registry reader database")}
 return &RuntimeRegistryReader{db},nil
}

// Put revalidates the exact typed manifest against its projection. The
// immutable projection must already exist in the same control registry.
// Retry uncertain writes with exactly the same identity and bytes.
func(w *RuntimeRegistryWriter) Put(ctx context.Context,m *RuntimeManifest,s *Snapshot)error{
 if w==nil||w.db==nil||m==nil||s==nil{return errors.New("missing runtime registry input")}
 verified,err:=RestoreRuntime(s,m.TenantID(),m.Version(),m.Canonical())
 if err!=nil{return err}
 tx,err:=w.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err};defer tx.Rollback()
 var state string
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",verified.TenantID(),verified.Version(),s.Version(),verified.Canonical()).Scan(&state);err!=nil{return err}
 if state!="stored"{return errors.New("unexpected runtime registry state")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// Get restores immutable historical content with independently trusted
// tenant and runtime version. It never silently resolves the current desired
// generation. Absence is distinct from a malformed record or failed read.
func(r *RuntimeRegistryReader) Get(ctx context.Context,tenant,runtimeVersion string)(*RuntimeManifest,*Snapshot,bool,error){
 if r==nil||r.db==nil||!validID(tenant)||!validRuntimeTarget(runtimeVersion){return nil,nil,false,errors.New("invalid runtime registry lookup")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return nil,nil,false,err};defer tx.Rollback()
 var snapshotVersion string
 var manifestBytes,snapshotBytes []byte
 err=tx.QueryRowContext(ctx,"SELECT snapshot_version,manifest_bytes,snapshot_bytes FROM adtech_config.read_runtime_manifest($1,$2)",tenant,runtimeVersion).Scan(&snapshotVersion,&manifestBytes,&snapshotBytes)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return nil,nil,false,err}
  if err:=ctx.Err();err!=nil{return nil,nil,false,err}
  return nil,nil,false,nil
 }
 if err!=nil{return nil,nil,false,err}
 s,err:=Restore(tenant,snapshotVersion,snapshotBytes)
 if err!=nil{return nil,nil,false,err}
 m,err:=RestoreRuntime(s,tenant,runtimeVersion,manifestBytes)
 if err!=nil{return nil,nil,false,err}
 if err:=tx.Commit();err!=nil{return nil,nil,false,err}
 if err:=ctx.Err();err!=nil{return nil,nil,false,err}
 return m,s,true,nil
}
