package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "strings"
)

type RegistryWriter struct{db *sql.DB}
type RegistryReader struct{db *sql.DB}

func NewRegistryWriter(db *sql.DB)(*RegistryWriter,error){
 if db==nil{return nil,errors.New("missing registry writer database")}
 return &RegistryWriter{db},nil
}
func NewRegistryReader(db *sql.DB)(*RegistryReader,error){
 if db==nil{return nil,errors.New("missing registry reader database")}
 return &RegistryReader{db},nil
}
func validVersion(s string)bool{
 if len(s)!=71||!strings.HasPrefix(s,"sha256:"){return false}
 for _,c:=range s[7:]{if !(c>='0'&&c<='9'||c>='a'&&c<='f'){return false}}
 return true
}

// Put records compiled bytes, not a mutable active pointer. A failed or
// uncertain commit is retried with exactly the same tenant and version.
func(w *RegistryWriter) Put(ctx context.Context,s *Snapshot)error{
 if s==nil{return errors.New("missing snapshot")}
 verified,err:=Restore(s.TenantID(),s.Version(),s.Canonical())
 if err!=nil{return err}
 tx,err:=w.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return err};defer tx.Rollback()
 var state string
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.put_snapshot($1,$2,$3)",verified.TenantID(),verified.Version(),verified.Canonical()).Scan(&state);err!=nil{return err}
 if state!="stored"{return errors.New("unexpected snapshot store state")}
 if err:=tx.Commit();err!=nil{return err}
 return ctx.Err()
}

// Get distinguishes authoritative absence from failed verification/read.
// expectedTenant and expectedVersion must come from trusted metadata.
func(r *RegistryReader) Get(ctx context.Context,expectedTenant,expectedVersion string)(*Snapshot,bool,error){
 if !validID(expectedTenant)||!validVersion(expectedVersion){return nil,false,errors.New("invalid registry lookup identity")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted,ReadOnly:true})
 if err!=nil{return nil,false,err};defer tx.Rollback()
 var raw []byte
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.read_snapshot($1,$2)",expectedTenant,expectedVersion).Scan(&raw);err!=nil{return nil,false,err}
 var s *Snapshot
 if raw!=nil{
  s,err=Restore(expectedTenant,expectedVersion,raw)
  if err!=nil{return nil,false,err}
 }
 if err:=tx.Commit();err!=nil{return nil,false,err}
 if err:=ctx.Err();err!=nil{return nil,false,err}
 return s,s!=nil,nil
}
