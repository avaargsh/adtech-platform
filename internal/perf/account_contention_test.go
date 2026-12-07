// Package perf contains disposable PostgreSQL performance experiments.
package perf

import (
 "context"
 "database/sql"
 "encoding/json"
 "fmt"
 "net/url"
 "os"
 "sort"
 "sync"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/auction"
 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
 _ "github.com/lib/pq"
)

type latency struct {
 P50 float64 `json:"p50_ms"`
 P95 float64 `json:"p95_ms"`
 P99 float64 `json:"p99_ms"`
 Max float64 `json:"max_ms"`
}
func summarize(values []float64)latency{
 sort.Float64s(values)
 at:=func(p int)float64{return values[(len(values)*p+99)/100-1]}
 return latency{at(50),at(95),at(99),values[len(values)-1]}
}

// Finite closed-loop experiment. Account cardinality is the intended variable;
// timings include transaction/pool/driver overhead, not just server lock time.
func TestPostgresAccountContention(t *testing.T){
 td,dd,ad:=os.Getenv("ADTECH_PERF_TRADER_DSN"),os.Getenv("ADTECH_PERF_DELIVERY_DSN"),os.Getenv("ADTECH_PERF_ADMIN_DSN")
 if td==""&&dd==""&&ad==""{t.Skip("explicit disposable performance database required")}
 if td==""||dd==""||ad==""||os.Getenv("ADTECH_PERF_DISPOSABLE_DB")!="1"{t.Fatal("all DSNs and disposable opt-in required")}
 ctx,cancel:=context.WithTimeout(context.Background(),60*time.Second);defer cancel()
 open:=func(dsn,tag string)*sql.DB{
  t.Helper()
  u,err:=url.Parse(dsn);if err!=nil||(u.Scheme!="postgres"&&u.Scheme!="postgresql"){t.Fatal("expected PostgreSQL URL DSN")}
  q:=u.Query();q.Set("application_name",tag);u.RawQuery=q.Encode()
  db,err:=sql.Open("postgres",u.String());if err!=nil{t.Fatal(err)}
  db.SetMaxOpenConns(8);db.SetMaxIdleConns(8)
  t.Cleanup(func(){db.Close()})
  if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  return db
 }
 admin:=open(ad,"perf-account-admin")
 exec:=func(q string,args ...any){t.Helper();if _,err:=admin.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 const n=64
 const concurrency=8
 const price=101
 var reports []map[string]any
 // Alternate cohort order to reduce simple first/second run bias.
 for trial:=0;trial<2;trial++{
  order:=[]int{1,8};if trial==1{order=[]int{8,1}}
  for _,accounts:=range order{
   tenant:=fmt.Sprintf("perf-acct-t%d-a%d",trial,accounts)
   trader:=open(td,"perf-account-trader")
   deliveryDB:=open(dd,"perf-account-delivery")
   s,err:=reservation.New(trader);if err!=nil{t.Fatal(err)}
   d,err:=policyservice.NewDelivery(deliveryDB);if err!=nil{t.Fatal(err)}
   // Preseed decisions and policies outside measured interval.
   for i:=0;i<accounts;i++{
    campaign:=fmt.Sprintf("c%d",i)
    exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,$2,'USD',$3)",tenant,campaign,(n/accounts)*price)
    exec("INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ($1,'cfg','dsp',$2,'v1','pub','creative',1500,300)",tenant,campaign)
   }
   for i:=0;i<n;i++{
    exec("SELECT adtech_budget.record_auction_decision($1,$2,'i','USD',1,'cfg','dsp','bid',$3,'v1',$4)",tenant,fmt.Sprintf("a%d",i),fmt.Sprintf("c%d",i%accounts),price)
   }
   // Establish all eight connections per service outside timing.
   for _,db:=range []*sql.DB{trader,deliveryDB}{
    var conns []*sql.Conn
    for i:=0;i<8;i++{c,err:=db.Conn(ctx);if err!=nil{t.Fatal(err)};conns=append(conns,c);if err:=c.PingContext(ctx);err!=nil{t.Fatal(err)}}
    for _,c:=range conns{c.Close()}
   }
   tb,dbb:=trader.Stats(),deliveryDB.Stats()
   // Sample actual wait-event snapshots: counts are observations, NOT
   // accumulated lock duration; short waits can be missed.
   type sample struct{polls,lockSessionSamples,maxLockSessions int;err error}
   sampling,cancelSample:=context.WithCancel(ctx)
   sampled:=make(chan sample,1)
   go func(){
    tick:=time.NewTicker(5*time.Millisecond);defer tick.Stop()
    var out sample
    for {
     select{
     case <-sampling.Done():sampled<-out;return
     case <-tick.C:
      var waiting int
      err:=admin.QueryRowContext(sampling,`SELECT count(*) FROM pg_stat_activity WHERE application_name IN ('perf-account-trader','perf-account-delivery') AND wait_event_type='Lock' AND cardinality(pg_blocking_pids(pid))>0`).Scan(&waiting)
      if err!=nil{if sampling.Err()==nil{out.err=err};sampled<-out;return}
      out.polls++;out.lockSessionSamples+=waiting
      if waiting>out.maxLockSessions{out.maxLockSessions=waiting}
     }
    }
   }()
   reserveMS,grantMS,totalMS:=make([]float64,n),make([]float64,n),make([]float64,n)
   errs:=make(chan error,n)
   var wg sync.WaitGroup
   start:=make(chan struct{})
   for w:=0;w<concurrency;w++{
    wg.Add(1)
    go func(worker int){
     defer wg.Done();<-start
     for i:=worker;i<n;i+=concurrency{
      aid,campaign:=fmt.Sprintf("a%d",i),fmt.Sprintf("c%d",i%accounts)
      begin:=time.Now()
      st,err:=s.Reserve(ctx,reservation.Candidate{TenantID:tenant,CampaignID:campaign,AuctionID:aid,ImpressionID:"i",ContractVersion:"v1",Bid:auction.Bid{BidderID:"dsp",BidID:"bid",Currency:"USD",Price:price}})
      reservedAt:=time.Now()
      if err!=nil||st!=reservation.Reserved{errs<-fmt.Errorf("reserve %s: %s %v",aid,st,err);continue}
      grant,err:=d.Authorize(ctx,policyservice.Key{TenantID:tenant,AuctionID:aid,ImpressionID:"i"})
      end:=time.Now()
      if err!=nil||grant==""{errs<-fmt.Errorf("grant %s: %v",aid,err);continue}
      reserveMS[i]=float64(reservedAt.Sub(begin))/float64(time.Millisecond)
      grantMS[i]=float64(end.Sub(reservedAt))/float64(time.Millisecond)
      totalMS[i]=float64(end.Sub(begin))/float64(time.Millisecond)
     }
    }(w)
   }
   begin:=time.Now();close(start);wg.Wait();elapsed:=time.Since(begin)
   cancelSample();obs:=<-sampled
   if obs.err!=nil{t.Fatal(obs.err)}
   close(errs);for err:=range errs{t.Error(err)};if t.Failed(){t.FailNow()}
   ta,da:=trader.Stats(),deliveryDB.Stats()
   var reserved,consumed,decisions,reservations,leases,grants,bindings,candidates,evidence,journal,outbox int64
   err=admin.QueryRowContext(ctx,`SELECT
    (SELECT sum(reserved_nano) FROM adtech_budget.account WHERE tenant_id=$1),
    (SELECT sum(consumed_nano) FROM adtech_budget.account WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1 AND state='reserved'),
    (SELECT count(*) FROM adtech_budget.reservation_lease WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.delivery_policy_binding WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.impression_evidence WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id=$1)`,tenant).Scan(&reserved,&consumed,&decisions,&reservations,&leases,&grants,&bindings,&candidates,&evidence,&journal,&outbox)
   if err!=nil||reserved!=n*price||consumed!=0||decisions!=n||reservations!=n||leases!=n||grants!=n||bindings!=n||candidates!=n||evidence!=0||journal!=0||outbox!=0{t.Fatalf("financial invariants failed: %s %v",tenant,err)}
   var drift int
   if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("reconciliation %d %v",drift,err)}
   report:=map[string]any{"trial":trial,"accounts":accounts,"concurrency":concurrency,"requests":n,"successful":n,"elapsed_s":elapsed.Seconds(),"successful_per_s":n/elapsed.Seconds(),"reservation":summarize(reserveMS),"authorization":summarize(grantMS),"combined":summarize(totalMS),"trader_pool_wait_count":ta.WaitCount-tb.WaitCount,"trader_pool_wait_ms":float64(ta.WaitDuration-tb.WaitDuration)/float64(time.Millisecond),"delivery_pool_wait_count":da.WaitCount-dbb.WaitCount,"delivery_pool_wait_ms":float64(da.WaitDuration-dbb.WaitDuration)/float64(time.Millisecond),"lock_poll_count":obs.polls,"lock_session_samples":obs.lockSessionSamples,"max_sampled_lock_sessions":obs.maxLockSessions,"reserved_nano":reserved,"reconciliation_violations":drift}
   raw,err:=json.Marshal(report);if err!=nil{t.Fatal(err)}
   t.Logf("ACCOUNT_PERF %s",raw)
   reports=append(reports,report)
   trader.Close();deliveryDB.Close()
  }
 }
 if path:=os.Getenv("ADTECH_PERF_REPORT");path!=""{
  raw,err:=json.MarshalIndent(map[string]any{"commit":os.Getenv("GITHUB_SHA"),"scope":"go_db_stages_only","runs":reports},"","  ");if err!=nil{t.Fatal(err)}
  if err:=os.WriteFile(path,raw,0600);err!=nil{t.Fatal(err)}
 }
}
