// Package reclaim orchestrates bounded, tenant-scoped maintenance passes.
// Discovery is advisory; database transitions are authoritative.
package reclaim

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "regexp"
 "strings"
 "sync/atomic"
 "time"
)

type Kind string
const(Unissued Kind="unissued";Issued Kind="issued")
const MaxBatch=100
type Candidate struct {
 TenantID,AuctionID,ImpressionID string
 Kind Kind
 AuthorizationID string
}
var uuid=regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
func validID(s string)bool{return len(s)>0&&len(s)<=128&&strings.TrimSpace(s)==s&&!strings.ContainsRune(s,0)}
func(c Candidate)valid()bool{
 return validID(c.TenantID)&&validID(c.AuctionID)&&validID(c.ImpressionID)&&
 ((c.Kind==Unissued&&c.AuthorizationID=="")||(c.Kind==Issued&&uuid.MatchString(c.AuthorizationID)&&c.AuthorizationID!="00000000-0000-0000-0000-000000000000"))
}
type Store interface {
 List(context.Context,string,int)([]Candidate,error)
 Reclaim(context.Context,Candidate)(string,error)
}
type Postgres struct{db *sql.DB}
func NewPostgres(db *sql.DB)(*Postgres,error){if db==nil{return nil,errors.New("reclaimer database required")};return &Postgres{db:db},nil}
func(p *Postgres)List(ctx context.Context,tenant string,limit int)([]Candidate,error){
 if !validID(tenant)||limit<1||limit>MaxBatch{return nil,errors.New("invalid discovery bounds")}
 rows,err:=p.db.QueryContext(ctx,"SELECT tenant_id,auction_id,impression_id,kind,authorization_id::text FROM adtech_budget.list_reclaim_candidates($1,$2)",tenant,limit)
 if err!=nil{return nil,err};defer rows.Close()
 out:=make([]Candidate,0,limit)
 for rows.Next(){
  var c Candidate;var id sql.NullString
  if err:=rows.Scan(&c.TenantID,&c.AuctionID,&c.ImpressionID,&c.Kind,&id);err!=nil{return nil,err}
  if id.Valid{c.AuthorizationID=id.String}
  if !c.valid()||c.TenantID!=tenant||len(out)>=limit{return nil,errors.New("invalid authoritative candidate")}
  out=append(out,c)
 }
 if err:=rows.Err();err!=nil{return nil,err}
 if err:=ctx.Err();err!=nil{return nil,err}
 return out,nil
}
func(p *Postgres)Reclaim(ctx context.Context,c Candidate)(string,error){
 if !c.valid(){return "",errors.New("invalid reclaim identity")}
 tx,err:=p.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{return "",err};defer tx.Rollback()
 var state string
 if c.Kind==Unissued{
  err=tx.QueryRowContext(ctx,"SELECT adtech_budget.reclaim_unissued_reservation($1,$2,$3)",c.TenantID,c.AuctionID,c.ImpressionID).Scan(&state)
 }else{
  err=tx.QueryRowContext(ctx,"SELECT adtech_budget.reclaim_expired_authorization($1,$2,$3,$4::uuid)",c.TenantID,c.AuctionID,c.ImpressionID,c.AuthorizationID).Scan(&state)
 }
 if err!=nil{return "",err}
 switch state{case "released","consumed","active":case "authorized":if c.Kind!=Unissued{return "",errors.New("unexpected reclaim state")};default:return "",errors.New("unexpected reclaim state")}
 if err:=tx.Commit();err!=nil{return "",fmt.Errorf("reclaim commit outcome uncertain: %w",err)}
 if err:=ctx.Err();err!=nil{return "",err}
 return state,nil
}

// Released counts observed released outcomes, including idempotent replays,
// not necessarily new releases. Failed outcomes are not assumed rolled back.
type Summary struct{Listed,Released,Skipped,Failed int}
// rotationCursor is an advisory position, not a claim. A process restart
// begins again at the oldest due item.
type rotationCursor struct{due time.Time;auction,impression string;kind Kind}
type rotationItem struct{candidate Candidate;cursor rotationCursor}
type rotatingStore interface {
 listRotated(context.Context,string,int,*rotationCursor)([]rotationItem,error)
}
func(p *Postgres)listRotated(ctx context.Context,tenant string,limit int,after *rotationCursor)([]rotationItem,error){
 if !validID(tenant)||limit<1||limit>MaxBatch{return nil,errors.New("invalid discovery bounds")}
 var due,auctionID,impressionID,kind any
 if after!=nil{due=after.due;auctionID=after.auction;impressionID=after.impression;kind=string(after.kind)}
 rows,err:=p.db.QueryContext(ctx,"SELECT tenant_id,auction_id,impression_id,kind,authorization_id::text,due_at FROM adtech_budget.list_reclaim_candidates_rotated($1,$2,$3,$4,$5,$6)",tenant,limit,due,auctionID,impressionID,kind)
 if err!=nil{return nil,err};defer rows.Close()
 out:=make([]rotationItem,0,limit)
 for rows.Next(){
  var c Candidate;var id sql.NullString;var at time.Time
  if err:=rows.Scan(&c.TenantID,&c.AuctionID,&c.ImpressionID,&c.Kind,&id,&at);err!=nil{return nil,err}
  if id.Valid{c.AuthorizationID=id.String}
  if !c.valid()||c.TenantID!=tenant||len(out)>=limit||at.IsZero(){return nil,errors.New("invalid rotated discovery result")}
  out=append(out,rotationItem{c,rotationCursor{at,c.AuctionID,c.ImpressionID,c.Kind}})
 }
 if err:=rows.Err();err!=nil{return nil,err}
 if err:=ctx.Err();err!=nil{return nil,err}
 return out,nil
}
type Worker struct{store Store;tenant string;limit int;timeout time.Duration;after *rotationCursor;inSweep atomic.Bool}
func NewWorker(store Store,tenant string,limit int,timeout time.Duration)(*Worker,error){
 if store==nil||!validID(tenant)||limit<1||limit>MaxBatch||timeout<=0||timeout>5*time.Second{return nil,errors.New("invalid sweep configuration")}
 return &Worker{store:store,tenant:tenant,limit:limit,timeout:timeout},nil
}
func(w *Worker)Sweep(parent context.Context)(Summary,error){
 var out Summary
 if !w.inSweep.CompareAndSwap(false,true){return out,errors.New("sweep already in progress")}
 defer w.inSweep.Store(false)
 ctx,cancel:=context.WithTimeout(parent,w.timeout)
 var items []Candidate
 var page []rotationItem
 var err error
 if rotating,ok:=w.store.(rotatingStore);ok{
  page,err=rotating.listRotated(ctx,w.tenant,w.limit,w.after)
  if err==nil{for _,item:=range page{items=append(items,item.candidate)}}
 }else{items,err=w.store.List(ctx,w.tenant,w.limit)}
 if err==nil{err=ctx.Err()};cancel()
 if err!=nil{return out,err}
 if len(items)>w.limit{return out,errors.New("discovery exceeded batch limit")}
 out.Listed=len(items)
 var failures []error
 for i,c:=range items{
  if err:=parent.Err();err!=nil{return out,errors.Join(append(failures,err)...)}
  if !c.valid()||c.TenantID!=w.tenant{out.Failed++;failures=append(failures,errors.New("invalid discovered candidate"));continue}
  // Advance for each attempted candidate, including uncertain outcomes.
  // Never advance past unattempted work on parent cancellation.
  if page!=nil{cursor:=page[i].cursor;w.after=&cursor}
  ctx,cancel:=context.WithTimeout(parent,w.timeout)
  state,err:=w.store.Reclaim(ctx,c)
  if err==nil{err=ctx.Err()};cancel()
  if err!=nil{out.Failed++;failures=append(failures,err);continue}
  switch state{case "released":out.Released++;case "consumed","active":out.Skipped++;case "authorized":if c.Kind==Unissued{out.Skipped++}else{out.Failed++;failures=append(failures,errors.New("unexpected reclaim state"))};default:out.Failed++;failures=append(failures,errors.New("unexpected reclaim state"))}
 }
 return out,errors.Join(failures...)
}
