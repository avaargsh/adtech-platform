package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
)

type Publisher struct{db *sql.DB}
func NewPublisher(db *sql.DB)(*Publisher,error){
 if db==nil{return nil,errors.New("missing publisher database")}
 return &Publisher{db},nil
}

// Request records only a desired configuration generation. It is not an
// active version, policy publication, runtime ACK, or authorization grant.
// Retry an uncertain result with the same operation ID, expected generation,
// and snapshot; a returned historical generation is not the current head.
func(p *Publisher) Request(ctx context.Context,operationID string,expected int64,s *Snapshot)(int64,error){
 if !validID(operationID)||expected<0||s==nil{return 0,errors.New("invalid publication request")}
 verified,err:=Restore(s.TenantID(),s.Version(),s.Canonical())
 if err!=nil{return 0,err}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return 0,err};defer tx.Rollback()
 var generation int64
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,$2,$3,$4)",verified.TenantID(),operationID,expected,verified.Version()).Scan(&generation);err!=nil{return 0,err}
 if generation<=0||generation-1!=expected{return 0,errors.New("unexpected publication generation")}
 if err:=tx.Commit();err!=nil{return 0,err}
 if err:=ctx.Err();err!=nil{return 0,err}
 return generation,nil
}

// Desired is a control-plane observation, never permission to activate.
// Resolve the referenced immutable snapshot in the same read-only MVCC
// snapshot and verify its exact bytes before returning.
func(r *RegistryReader) Desired(ctx context.Context,tenant string)(int64,*Snapshot,bool,error){
 if !validID(tenant){return 0,nil,false,errors.New("invalid desired tenant")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return 0,nil,false,err};defer tx.Rollback()
 var generation int64
 var version string
 err=tx.QueryRowContext(ctx,"SELECT generation,version FROM adtech_config.read_desired_publication($1)",tenant).Scan(&generation,&version)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return 0,nil,false,err}
  if err:=ctx.Err();err!=nil{return 0,nil,false,err}
  return 0,nil,false,nil
 }
 if err!=nil{return 0,nil,false,err}
 if generation<=0||!validVersion(version){return 0,nil,false,errors.New("invalid desired identity")}
 var raw []byte
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.read_snapshot($1,$2)",tenant,version).Scan(&raw);err!=nil{return 0,nil,false,err}
 s,err:=Restore(tenant,version,raw)
 if err!=nil{return 0,nil,false,err}
 if err:=tx.Commit();err!=nil{return 0,nil,false,err}
 if err:=ctx.Err();err!=nil{return 0,nil,false,err}
 return generation,s,true,nil
}
