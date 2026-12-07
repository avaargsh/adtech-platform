package reclaim

import (
 "context"
 "database/sql"
 "net/url"
 "os"
 "testing"
 "time"
)

// Batch=1 must rotate past a failed oldest candidate without releasing its lock.
// After wrap, the oldest candidate remains eligible for recovery.
func TestPostgresSweepRotation(t *testing.T) {
 rd,ad:=os.Getenv("ADTECH_RECLAIMER_DSN"),os.Getenv("ADTECH_RECLAIMER_ADMIN_DSN")
 if rd==""&&ad==""{t.Skip("explicit integration environment required")}
 if rd==""||ad==""{t.Fatal("both DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),25*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 admin:=open(ad)
 u,err:=url.Parse(rd);if err!=nil||(u.Scheme!="postgres"&&u.Scheme!="postgresql"){t.Fatal("expected PostgreSQL URL DSN")}
 q:=u.Query();q.Set("application_name","adtech-reclaim-rotation");u.RawQuery=q.Encode()
 db:=open(u.String());db.SetMaxOpenConns(1)
 exec:=func(q string,args ...any){t.Helper();if _,err:=admin.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 const tenant="sweep-rotation"
 for _,k:=range []string{"blocked","healthy"}{
  exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,$2,'USD',100)",tenant,k)
  exec("SELECT adtech_budget.record_auction_decision($1,$2,'i','USD',1,'cfg','dsp','bid',$2,'v1',100)",tenant,k)
  exec("SELECT adtech_budget.reserve_candidate($1,$2,$2,'i','USD',100,'v1','dsp','bid')",tenant,k)
 }
 // Test-only historical timestamps. Preserve the exact 30-second invariant.
 exec("BEGIN; ALTER TABLE adtech_budget.reservation_lease DISABLE TRIGGER reservation_lease_immutable; WITH stamp AS (SELECT clock_timestamp() AS t) UPDATE adtech_budget.reservation_lease SET created_at=stamp.t-CASE WHEN auction_id='blocked' THEN interval '90 seconds' ELSE interval '60 seconds' END,deadline=stamp.t-CASE WHEN auction_id='blocked' THEN interval '60 seconds' ELSE interval '30 seconds' END FROM stamp WHERE tenant_id='sweep-rotation'; ALTER TABLE adtech_budget.reservation_lease ENABLE TRIGGER reservation_lease_immutable; COMMIT")
 store,err:=NewPostgres(db);if err!=nil{t.Fatal(err)}
 items,err:=store.List(ctx,tenant,2);if err!=nil||len(items)!=2||items[0].AuctionID!="blocked"||items[1].AuctionID!="healthy"{t.Fatalf("fixture ordering: %+v %v",items,err)}
 w,err:=NewWorker(store,tenant,1,3*time.Second);if err!=nil{t.Fatal(err)}
 holder,err:=admin.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)}
 defer holder.Rollback()
 var holderPID int
 if err:=holder.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&holderPID);err!=nil{t.Fatal(err)}
 var limit int64
 if err:=holder.QueryRowContext(ctx,"SELECT limit_nano FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='blocked' FOR UPDATE",tenant).Scan(&limit);err!=nil{t.Fatal(err)}
 type result struct{s Summary;err error}
 done:=make(chan result,1)
 go func(){s,err:=w.Sweep(ctx);done<-result{s,err}}()
 ticker:=time.NewTicker(20*time.Millisecond);defer ticker.Stop()
 deadline:=time.NewTimer(2500*time.Millisecond);defer deadline.Stop()
 observed:=false
 for !observed{
  select{
  case got:=<-done:t.Fatalf("worker completed without observed lock: %+v",got)
  case <-deadline.C:t.Fatal("worker lock wait not observed")
  case <-ticker.C:
   if err:=admin.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='adtech-reclaim-rotation' AND usename='adtech_reclaimer_test' AND wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid)))`,holderPID).Scan(&observed);err!=nil{t.Fatal(err)}
  }
 }
 t.Log("observed restricted reclaimer blocked on oldest account")
 var first result
 select{case first=<-done:case <-ctx.Done():t.Fatal(ctx.Err())}
 if first.err==nil||first.s!=(Summary{Listed:1,Failed:1}){t.Fatalf("incomplete sweep: %+v err=%v",first.s,first.err)}
 // Holder remains open: first sweep did not attempt healthy yet.
 assertState:=func(k,state string,reserved int64){
  t.Helper()
  var got string;var r,c int64
  err:=admin.QueryRowContext(ctx,`SELECT r.state,a.reserved_nano,a.consumed_nano FROM adtech_budget.reservation r JOIN adtech_budget.account a USING(tenant_id,campaign_id) WHERE r.tenant_id=$1 AND r.auction_id=$2`,tenant,k).Scan(&got,&r,&c)
  if err!=nil||got!=state||r!=reserved||c!=0{t.Fatalf("%s: %q %d %d %v",k,got,r,c,err)}
 }
 assertState("blocked","reserved",100)
 assertState("healthy","reserved",100)
 second,err:=w.Sweep(ctx);if err!=nil||second!=(Summary{Listed:1,Released:1}){t.Fatalf("rotation failed %+v %v",second,err)}
 assertState("blocked","reserved",100)
 assertState("healthy","released",0)
 if err:=holder.Commit();err!=nil{t.Fatal(err)}
 recovered,err:=w.Sweep(ctx);if err!=nil||recovered!=(Summary{Listed:1,Released:1}){t.Fatalf("recovery %+v %v",recovered,err)}
 assertState("blocked","released",0)
 empty,err:=w.Sweep(ctx);if err!=nil||empty!=(Summary{}){t.Fatalf("terminal scan %+v %v",empty,err)}
 var journals,outbox,evidence,violations int64
 if err:=admin.QueryRowContext(ctx,`SELECT
 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.impression_evidence WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.reconciliation_violations)`,tenant).Scan(&journals,&outbox,&evidence,&violations);err!=nil||journals!=0||outbox!=0||evidence!=0||violations!=0{t.Fatalf("financial side effects %d %d %d %d %v",journals,outbox,evidence,violations,err)}
 t.Log("PASS: batch=1 rotated past still-locked oldest, released healthy, wrapped and recovered oldest; no billing")
}
