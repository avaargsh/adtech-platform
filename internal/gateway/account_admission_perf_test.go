package gateway

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net/http"
 "net/http/httptest"
 "net/url"
 "os"
 "sort"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/decision"
 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
)

type admissionLatency struct{P50,P95,P99,Max float64}
func admissionQuantiles(values []float64) admissionLatency {
 sort.Float64s(values)
 at:=func(p int)float64{return values[(len(values)*p+99)/100-1]}
 return admissionLatency{at(50),at(95),at(99),values[len(values)-1]}
}

// Compare successful unique grants, not attempts or fast 503 responses.
// All canonical decisions exist before timing; synthetic loopback HTTP,
// no external DSP/billing/reclaimer workload. Every retry uses the same ID.
func TestPostgresAdmissionRetryBaseline(t *testing.T){
 td,dd,ad:=os.Getenv("ADTECH_ADMISSION_TRADER_DSN"),os.Getenv("ADTECH_ADMISSION_DELIVERY_DSN"),os.Getenv("ADTECH_ADMISSION_ADMIN_DSN")
 if td==""&&dd==""&&ad==""{t.Skip("explicit disposable integration environment required")}
 if td==""||dd==""||ad==""||os.Getenv("ADTECH_PERF_DISPOSABLE_DB")!="1"{t.Fatal("all DSNs and disposable opt-in required")}
 ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second);defer cancel()
 open:=func(dsn,tag string)*sql.DB{
  t.Helper()
  u,err:=url.Parse(dsn);if err!=nil{t.Fatal(err)}
  q:=u.Query();q.Set("application_name",tag);u.RawQuery=q.Encode()
  db,err:=sql.Open("postgres",u.String());if err!=nil{t.Fatal(err)}
  db.SetMaxOpenConns(8);db.SetMaxIdleConns(8)
  t.Cleanup(func(){db.Close()})
  if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  return db
 }
 admin:=open(ad,"admission-perf-admin")
 exec:=func(q string,args ...any){t.Helper();if _,err:=admin.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 const n=64
 const clients=8
 const maxAttempts=40
 const price=101
 var reports []map[string]any
 for trial:=0;trial<2;trial++{
  order:=[]int{0,1,2,4};if trial==1{order=[]int{4,2,1,0}}
  for _,limit:=range order{
   tenant:=fmt.Sprintf("admission-perf-t%d-l%d",trial,limit)
   trader,deliveryDB:=open(td,"admission-perf-trader"),open(dd,"admission-perf-delivery")
   exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',$2)",tenant,n*price)
   exec("INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ($1,'cfg','trusted','c','v1','pub','creative',1500,300)",tenant)
   for i:=0;i<n;i++{exec("SELECT adtech_budget.record_auction_decision($1,$2,'i','USD',0,'cfg','trusted','bid','c','v1',$3)",tenant,fmt.Sprintf("a%d",i),price)}
   for _,db:=range []*sql.DB{trader,deliveryDB}{
    var conns []*sql.Conn
    for i:=0;i<clients;i++{c,err:=db.Conn(ctx);if err!=nil{t.Fatal(err)};conns=append(conns,c);if err:=c.PingContext(ctx);err!=nil{t.Fatal(err)}}
    for _,c:=range conns{c.Close()}
   }
   ds,err:=decision.New(trader);if err!=nil{t.Fatal(err)}
   funds,err:=reservation.New(trader);if err!=nil{t.Fatal(err)}
   auth,err:=policyservice.NewDelivery(deliveryDB);if err!=nil{t.Fatal(err)}
   var dspCalls atomic.Int32
   engine:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){dspCalls.Add(1);return demand.Quote{},false,errors.New("unexpected DSP call")}))
   routes:=map[string]Route{"trusted":{TenantID:tenant,CampaignID:"c",ContractVersion:"v1",Currency:"USD"}}
   var h *Gateway
   if limit==0{h,err=NewPolicyDelivery(engine,clients,funds,ds,auth,routes,tenant,"cfg",time.Second)}else{h,err=NewPolicyDeliveryWithAccountLimit(engine,clients,limit,funds,ds,auth,routes,tenant,"cfg",time.Second)}
   if err!=nil{t.Fatal(err)}
   server:=httptest.NewServer(h)
   // Keep HTTP transport identical across cohorts; persistent connections.
   transport:=&http.Transport{MaxIdleConns:clients,MaxIdleConnsPerHost:clients,MaxConnsPerHost:clients}
   client:=&http.Client{Transport:transport,Timeout:3*time.Second}
   type observed struct{attempts,rejected int;success bool;elapsed float64;grant string;err error}
   outcomes:=make([]observed,n)
   var wg sync.WaitGroup
   start:=make(chan struct{})
   for w:=0;w<clients;w++{
    wg.Add(1)
    go func(worker int){
     defer wg.Done();<-start
     for i:=worker;i<n;i+=clients{
      aid:=fmt.Sprintf("a%d",i)
      body:=fmt.Sprintf(`{"auction_id":"%s","impression_id":"i","currency":"USD","floor":0}`,aid)
      begun:=time.Now()
      var obs observed
      for attempt:=1;attempt<=maxAttempts;attempt++{
       req,err:=http.NewRequestWithContext(ctx,http.MethodPost,server.URL+"/v1/auction",strings.NewReader(body))
       if err!=nil{obs.err=err;break}
       req.Header.Set("Content-Type","application/json")
       obs.attempts++
       resp,err:=client.Do(req)
       if err!=nil{obs.err=err;break}
       if resp.StatusCode==503{
        obs.rejected++
        // Drain the small error response for connection reuse.
        _,err=io.Copy(io.Discard,resp.Body);resp.Body.Close()
        if err!=nil{obs.err=err;break}
        if attempt==maxAttempts{break}
        // Deterministic bounded stagger; delay is included in completion time.
        delay:=time.Duration(2+(worker+attempt)%7)*time.Millisecond
        timer:=time.NewTimer(delay)
        select{case <-ctx.Done():timer.Stop();obs.err=ctx.Err();case <-timer.C:}
        if obs.err!=nil{break}
        continue
       }
       var out result
       err=json.NewDecoder(resp.Body).Decode(&out);resp.Body.Close()
       if resp.StatusCode!=200||err!=nil||out.Status!="DELIVERY_AUTHORIZED"||!out.DeliveryAuthorized||out.AuctionID!=aid||out.ImpressionID!="i"||out.Price!=price||out.AuthorizationID==""{
        obs.err=fmt.Errorf("unexpected response %d: %+v %v",resp.StatusCode,out,err);break
       }
       obs.success=true;obs.grant=out.AuthorizationID;break
      }
      obs.elapsed=float64(time.Since(begun))/float64(time.Millisecond)
      outcomes[i]=obs
     }
    }(w)
   }
   begun:=time.Now();close(start);wg.Wait();elapsed:=time.Since(begun)
   transport.CloseIdleConnections();server.Close()
   var attempts,rejected,completed,exhausted int
   var all,successTimes []float64
   grants:=map[string]bool{}
   for _,obs:=range outcomes{
    attempts+=obs.attempts;rejected+=obs.rejected;all=append(all,obs.elapsed)
    if obs.err!=nil{t.Fatal(obs.err)}
    if obs.success{completed++;successTimes=append(successTimes,obs.elapsed);if grants[obs.grant]{t.Fatal("duplicate grant identity")};grants[obs.grant]=true}else{exhausted++}
   }
   if dspCalls.Load()!=0{t.Fatal("unexpected DSP call")}
   // Exhausted 503s may have committed a reservation before an unrelated
   // authority error; inspect exact persisted identity rather than infer.
   var reserved,consumed,decisions,reservations,leases,bindings,candidates,dbGrants,evidence,journal,outbox,drift int64
   err=admin.QueryRowContext(ctx,`SELECT
    (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id=$1),
    (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1 AND state='reserved'),
    (SELECT count(*) FROM adtech_budget.reservation_lease WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.delivery_policy_binding WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.impression_evidence WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id=$1),
    (SELECT count(*) FROM adtech_budget.reconciliation_violations)`,tenant).Scan(&reserved,&consumed,&decisions,&reservations,&leases,&bindings,&candidates,&dbGrants,&evidence,&journal,&outbox,&drift)
   if err!=nil||consumed!=0||decisions!=n||reservations>n||leases!=reservations||candidates!=reservations||bindings!=dbGrants||dbGrants>reservations||dbGrants<int64(completed)||reserved!=reservations*price||evidence!=0||journal!=0||outbox!=0||drift!=0{t.Fatalf("financial invariants failed: %s %v",tenant,err)}
   // Verify every acknowledged grant against the persisted exact identity.
   for i,obs:=range outcomes{if obs.success{
    var got string
    err:=admin.QueryRowContext(ctx,"SELECT authorization_id::text FROM adtech_budget.delivery_authorization WHERE tenant_id=$1 AND auction_id=$2 AND impression_id='i'",tenant,fmt.Sprintf("a%d",i)).Scan(&got)
    if err!=nil||got!=obs.grant{t.Fatalf("grant identity mismatch: %v",err)}
   }}
   report:=map[string]any{"trial":trial,"account_limit":limit,"clients":clients,"unique_requests":n,"max_attempts_per_identity":maxAttempts,"attempts":attempts,"http_503":rejected,"retry_attempts":attempts-n,"completed_unique":completed,"exhausted":exhausted,"elapsed_s":elapsed.Seconds(),"attempt_qps":float64(attempts)/elapsed.Seconds(),"completed_unique_qps":float64(completed)/elapsed.Seconds(),"all_identity_latency_ms":admissionQuantiles(all),"persisted_grants":dbGrants,"persisted_reservations":reservations,"reserved_nano":reserved,"reconciliation_violations":drift}
   if len(successTimes)>0{report["completed_identity_latency_ms"]=admissionQuantiles(successTimes)}
   raw,err:=json.Marshal(report);if err!=nil{t.Fatal(err)}
   t.Logf("ADMISSION_PERF %s",raw);reports=append(reports,report)
   trader.Close();deliveryDB.Close()
  }
 }
 if path:=os.Getenv("ADTECH_ADMISSION_REPORT");path!=""{
  raw,err:=json.MarshalIndent(map[string]any{"commit":os.Getenv("GITHUB_SHA"),"scope":"loopback_http_preseeded_decision_bounded_retry","runs":reports},"","  ");if err!=nil{t.Fatal(err)}
  if err:=os.WriteFile(path,raw,0600);err!=nil{t.Fatal(err)}
 }
}
