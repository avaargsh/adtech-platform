package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "time"
)

// RuntimeACKTarget is an exact preparation assertion, not worker authentication.
type RuntimeACKTarget struct {
 Tenant string
 Generation int64
 SnapshotVersion, RuntimeVersion, WorkerID, Incarnation string
}

type RuntimeACKReceipt struct {
 Target RuntimeACKTarget
 AcknowledgedAt time.Time
}

type RuntimeACKWriter struct{db *sql.DB}
type RuntimeACKReader struct{db *sql.DB}

func NewRuntimeACKWriter(db *sql.DB)(*RuntimeACKWriter,error){
 if db==nil{return nil,errors.New("missing ACK writer database")}
 return &RuntimeACKWriter{db},nil
}
func NewRuntimeACKReader(db *sql.DB)(*RuntimeACKReader,error){
 if db==nil{return nil,errors.New("missing ACK reader database")}
 return &RuntimeACKReader{db},nil
}
func validACKKey(tenant string,generation int64,worker,incarnation string)bool{
 return validID(tenant)&&generation>0&&validID(worker)&&validID(incarnation)
}
func validACKTarget(t RuntimeACKTarget)bool{
 return validACKKey(t.Tenant,t.Generation,t.WorkerID,t.Incarnation)&&validVersion(t.SnapshotVersion)&&validRuntimeTarget(t.RuntimeVersion)
}

// Record atomically fences the exact generation under the publication lock.
// A receipt is point-in-time preparation evidence only, never serving authority.
// Retry an uncertain result with the same target; stale writes fail closed.
func(w *RuntimeACKWriter) Record(ctx context.Context,t RuntimeACKTarget)(RuntimeACKReceipt,error){
 if w==nil||w.db==nil||!validACKTarget(t){return RuntimeACKReceipt{},errors.New("invalid ACK writer or target")}
 tx,err:=w.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{return RuntimeACKReceipt{},err};defer tx.Rollback()
 var at time.Time
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.record_runtime_ack($1,$2,$3,$4,$5,$6)",t.Tenant,t.Generation,t.SnapshotVersion,t.RuntimeVersion,t.WorkerID,t.Incarnation).Scan(&at);err!=nil{return RuntimeACKReceipt{},err}
 if at.IsZero(){return RuntimeACKReceipt{},errors.New("invalid ACK timestamp")}
 if err:=tx.Commit();err!=nil{return RuntimeACKReceipt{},err}
 if err:=ctx.Err();err!=nil{return RuntimeACKReceipt{},err}
 return RuntimeACKReceipt{Target:t,AcknowledgedAt:at},nil
}

// Get returns exact historical evidence. Absence is distinct from errors;
// this observation must not be used as a liveness or activation check.
func(r *RuntimeACKReader) Get(ctx context.Context,tenant string,generation int64,worker,incarnation string)(RuntimeACKReceipt,bool,error){
 if r==nil||r.db==nil||!validACKKey(tenant,generation,worker,incarnation){return RuntimeACKReceipt{},false,errors.New("invalid ACK reader or key")}
 tx,err:=r.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
 if err!=nil{return RuntimeACKReceipt{},false,err};defer tx.Rollback()
 t:=RuntimeACKTarget{Tenant:tenant,Generation:generation,WorkerID:worker,Incarnation:incarnation}
 var at time.Time
 err=tx.QueryRowContext(ctx,"SELECT snapshot_version,runtime_version,acknowledged_at FROM adtech_config.read_runtime_ack($1,$2,$3,$4)",tenant,generation,worker,incarnation).Scan(&t.SnapshotVersion,&t.RuntimeVersion,&at)
 if err==sql.ErrNoRows{
  if err:=tx.Commit();err!=nil{return RuntimeACKReceipt{},false,err}
  if err:=ctx.Err();err!=nil{return RuntimeACKReceipt{},false,err}
  return RuntimeACKReceipt{},false,nil
 }
 if err!=nil{return RuntimeACKReceipt{},false,err}
 if !validACKTarget(t)||at.IsZero(){return RuntimeACKReceipt{},false,errors.New("invalid historical ACK")}
 if err:=tx.Commit();err!=nil{return RuntimeACKReceipt{},false,err}
 if err:=ctx.Err();err!=nil{return RuntimeACKReceipt{},false,err}
 return RuntimeACKReceipt{Target:t,AcknowledgedAt:at},true,nil
}
