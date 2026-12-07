// Package outbox delivers durable LedgerPosted events at least once.
// A publish result is authoritative only under the Publisher contract.
package outbox

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "regexp"
 "strings"
 "time"
)

type Event struct {
 TenantID,EventID,Token string
 Deadline time.Time
 Attempt int64
 Payload json.RawMessage
}
var uuid=regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
func validID(s string)bool{return len(s)>0&&len(s)<=128&&strings.TrimSpace(s)==s&&!strings.ContainsRune(s,0)}
func(e Event)valid()bool{
 if !validID(e.TenantID)||!validID(e.EventID)||!uuid.MatchString(e.Token)||e.Token=="00000000-0000-0000-0000-000000000000"||e.Deadline.IsZero()||e.Attempt<1{return false}
 var p struct{TenantID string `json:"tenant_id"`;EventID string `json:"event_id"`;EventType string `json:"event_type"`}
 return json.Unmarshal(e.Payload,&p)==nil&&p.TenantID==e.TenantID&&p.EventID==e.EventID&&p.EventType=="LedgerPosted"
}
type Store interface {
 Claim(context.Context,string,int)(*Event,error)
 Ack(context.Context,Event)(bool,error)
 Retry(context.Context,Event,int)(bool,error)
}
// Publisher returns nil ONLY after downstream durable acceptance. Delivery
// may be repeated across leases; consumers deduplicate by tenant + event ID,
// never by the per-attempt token. Implementations must honor cancellation.
type Publisher interface{Publish(context.Context,Event)error}
type Postgres struct{db *sql.DB}
func NewPostgres(db *sql.DB)(*Postgres,error){
 if db==nil{return nil,errors.New("outbox database required")}
 return &Postgres{db:db},nil
}
func(p *Postgres)Claim(ctx context.Context,tenant string,lease int)(*Event,error){
 if !validID(tenant)||lease<1||lease>300{return nil,errors.New("invalid claim bounds")}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{return nil,err};defer tx.Rollback()
 rows,err:=tx.QueryContext(ctx,"SELECT tenant_id,event_id,token::text,deadline,attempt,event_payload FROM adtech_budget.claim_billing_outbox($1,1,$2)",tenant,lease)
 if err!=nil{return nil,err};defer rows.Close()
 var out *Event
 if rows.Next(){
  e:=new(Event)
  if err:=rows.Scan(&e.TenantID,&e.EventID,&e.Token,&e.Deadline,&e.Attempt,&e.Payload);err!=nil{return nil,err}
  if !e.valid()||e.TenantID!=tenant{return nil,errors.New("invalid authoritative event")}
  out=e
  if rows.Next(){return nil,errors.New("claim exceeded one event")}
 }
 if err:=rows.Err();err!=nil{return nil,err}
 if err:=rows.Close();err!=nil{return nil,err}
 if err:=tx.Commit();err!=nil{return nil,fmt.Errorf("claim commit outcome uncertain: %w",err)}
 if err:=ctx.Err();err!=nil{return nil,err}
 return out,nil
}
func(p *Postgres)Ack(ctx context.Context,e Event)(bool,error){return p.transition(ctx,e,false,0)}
func(p *Postgres)Retry(ctx context.Context,e Event,delay int)(bool,error){return p.transition(ctx,e,true,delay)}
func(p *Postgres)transition(ctx context.Context,e Event,retry bool,delay int)(bool,error){
 if !e.valid()||delay<0||delay>3600{return false,errors.New("invalid transition")}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{return false,err};defer tx.Rollback()
 var ok bool
 if retry{err=tx.QueryRowContext(ctx,"SELECT adtech_budget.retry_billing_outbox($1,$2,$3::uuid,$4)",e.TenantID,e.EventID,e.Token,delay).Scan(&ok)}else{err=tx.QueryRowContext(ctx,"SELECT adtech_budget.ack_billing_outbox($1,$2,$3::uuid)",e.TenantID,e.EventID,e.Token).Scan(&ok)}
 if err!=nil{return false,err}
 if err:=tx.Commit();err!=nil{return false,fmt.Errorf("outbox transition outcome uncertain: %w",err)}
 if err:=ctx.Err();err!=nil{return false,err}
 return ok,nil
}

type Summary struct{Claimed,Acked,Retried int}
type Worker struct{store Store;publisher Publisher;tenant string;limit,lease,delay int;timeout time.Duration}
func NewWorker(store Store,publisher Publisher,tenant string,limit,lease,delay int,timeout time.Duration)(*Worker,error){
 if store==nil||publisher==nil||!validID(tenant)||limit<1||limit>100||lease<1||lease>300||delay<0||delay>3600||timeout<=0||timeout>5*time.Second||time.Duration(lease)*time.Second<=3*timeout{return nil,errors.New("invalid outbox worker configuration")}
 return &Worker{store:store,publisher:publisher,tenant:tenant,limit:limit,lease:lease,delay:delay,timeout:timeout},nil
}
// Run claims one event at a time, so no batch waits in a local queue while
// leases expire. Stop after a failed publish/transition; a later pass retries.
// No claim or ACK error is interpreted as a confirmed rollback or success.
func(w *Worker)Run(parent context.Context)(Summary,error){
 var s Summary
 for i:=0;i<w.limit;i++{
  if err:=parent.Err();err!=nil{return s,err}
  ctx,cancel:=context.WithTimeout(parent,w.timeout)
  e,err:=w.store.Claim(ctx,w.tenant,w.lease)
  if err==nil{err=ctx.Err()};cancel()
  if err!=nil{return s,err}
  if e==nil{return s,nil}
  s.Claimed++
  if !e.valid()||e.TenantID!=w.tenant{return s,errors.New("invalid claimed event")}
  ctx,cancel=context.WithTimeout(parent,w.timeout)
  // Copy payload so a publisher cannot mutate the retained authority identity.
  delivery:=*e;delivery.Payload=append(json.RawMessage(nil),e.Payload...)
  pubErr:=w.publisher.Publish(ctx,delivery)
  if pubErr==nil{pubErr=ctx.Err()};cancel()
  if pubErr!=nil{
   if err:=parent.Err();err!=nil{return s,errors.Join(pubErr,err)}
   ctx,cancel=context.WithTimeout(parent,w.timeout)
   ok,err:=w.store.Retry(ctx,*e,w.delay)
   if err==nil{err=ctx.Err()};cancel()
   if err!=nil{return s,errors.Join(pubErr,err)}
   if !ok{return s,errors.Join(pubErr,errors.New("retry authority lost"))}
   s.Retried++
   return s,pubErr
  }
  ctx,cancel=context.WithTimeout(parent,w.timeout)
  ok,err:=w.store.Ack(ctx,*e)
  if err==nil{err=ctx.Err()};cancel()
  if err!=nil{return s,err}
  if !ok{return s,errors.New("ACK authority lost; downstream may have accepted")}
  s.Acked++
 }
 return s,nil
}
