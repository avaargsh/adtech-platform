package gateway

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "net/url"
 "os"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/decision"
 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
)

// Observe actual account-row lock contention and check that the process-local
// gate prevents another request from entering that account's financial path.
func TestPostgresAccountAdmission(t *testing.T){
 td,dd,ad:=os.Getenv("ADTECH_POLICY_GATEWAY_TRADER_DSN"),os.Getenv("ADTECH_POLICY_DELIVERY_DSN"),os.Getenv("ADTECH_POLICY_ADMIN_DSN")
 if td==""&&dd==""&&ad==""{t.Skip("explicit PostgreSQL integration environment required")}
 if td==""||dd==""||ad==""{t.Fatal("all three DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),25*time.Second);defer cancel()
 open:=func(dsn,tag string)*sql.DB{
  t.Helper()
  u,err:=url.Parse(dsn);if err!=nil{t.Fatal(err)}
  q:=u.Query();q.Set("application_name",tag);u.RawQuery=q.Encode()
  db,err:=sql.Open("postgres",u.String());if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});return db
 }
 admin,trader,delivery:=open(ad,"admission-admin"),open(td,"admission-trader"),open(dd,"admission-delivery")
 const tenant="account-admission"
 exec:=func(q string,args ...any){t.Helper();if _,err:=admin.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 for _,campaign:=range []string{"hot","independent"}{
  exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,$2,'USD',2000)",tenant,campaign)
  exec("INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ($1,'cfg',$2,$2,'v1','pub','creative',1500,300)",tenant,campaign)
 }
 for _,id:=range []string{"a","b","c"}{
  campaign:="hot";if id=="c"{campaign="independent"}
  exec("SELECT adtech_budget.record_auction_decision($1,$2,'i','USD',0,'cfg',$3,'bid',$3,'v1',101)",tenant,id,campaign)
 }
 ds,err:=decision.New(trader);if err!=nil{t.Fatal(err)}
 funds,err:=reservation.New(trader);if err!=nil{t.Fatal(err)}
 auth,err:=policyservice.NewDelivery(delivery);if err!=nil{t.Fatal(err)}
 engine:=budgetEngine(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{},false,errors.New("unexpected DSP call")}))
 routes:=map[string]Route{"hot":{TenantID:tenant,CampaignID:"hot",ContractVersion:"v1",Currency:"USD"},"independent":{TenantID:tenant,CampaignID:"independent",ContractVersion:"v1",Currency:"USD"}}
 h,err:=NewPolicyDeliveryWithAccountLimit(engine,8,1,funds,ds,auth,routes,tenant,"cfg",5*time.Second);if err!=nil{t.Fatal(err)}
 holder,err:=admin.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)}
 defer holder.Rollback()
 var pid int;var limit int64
 if err:=holder.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&pid);err!=nil{t.Fatal(err)}
 if err:=holder.QueryRowContext(ctx,"SELECT limit_nano FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='hot' FOR UPDATE",tenant).Scan(&limit);err!=nil{t.Fatal(err)}
 request:=func(id string)(int,string){
  body:=strings.Replace(valid,`"auction_id":"a"`,`"auction_id":"`+id+`"`,1)
  body=strings.Replace(body,`"floor":0.1`,`"floor":0`,1)
  w:=send(h,"POST","/v1/auction","application/json",body)
  return w.Code,w.Body.String()
 }
 type reply struct{code int;body string}
 done:=make(chan reply,1)
 go func(){code,body:=request("a");done<-reply{code,body}}()
 ticker:=time.NewTicker(20*time.Millisecond);defer ticker.Stop()
 deadline:=time.NewTimer(2*time.Second);defer deadline.Stop()
 observed:=false
 for !observed{
  select{
  case got:=<-done:t.Fatalf("first request ended before lock wait: %+v",got)
  case <-deadline.C:t.Fatal("account lock wait not observed")
  case <-ticker.C:
   if err:=admin.QueryRowContext(ctx,`SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='admission-trader' AND usename='adtech_go_trader' AND wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid)))`,pid).Scan(&observed);err!=nil{t.Fatal(err)}
  }
 }
 t.Log("observed actual trader lock wait")
 code,body:=request("b")
 if code!=503||strings.Contains(body,"authorization_id"){t.Fatalf("hot admission did not reject: %d %s",code,body)}
 requireGrant:=func(code int,body string)string{t.Helper();var got result;if code!=200||json.Unmarshal([]byte(body),&got)!=nil||!got.DeliveryAuthorized||got.AuthorizationID==""{t.Fatalf("missing grant: %d %s",code,body)};return got.AuthorizationID}
 code,body=request("c");requireGrant(code,body)
 var count int
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1 AND auction_id='b'",tenant).Scan(&count);err!=nil||count!=0{t.Fatalf("rejected request created reservation: %d %v",count,err)}
 if err:=holder.Commit();err!=nil{t.Fatal(err)}
 select{
 case got:=<-done:requireGrant(got.code,got.body)
 case <-ctx.Done():t.Fatal(ctx.Err())
 }
 code,body=request("b");grant:=requireGrant(code,body)
 code,body=request("b");if requireGrant(code,body)!=grant{t.Fatal("replay changed grant")}
 var reserved,consumed,reservations,grants,journals,outbox,drift int64
 err=admin.QueryRowContext(ctx,`SELECT
 (SELECT sum(reserved_nano) FROM adtech_budget.account WHERE tenant_id=$1),
 (SELECT sum(consumed_nano) FROM adtech_budget.account WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.reconciliation_violations)`,tenant).Scan(&reserved,&consumed,&reservations,&grants,&journals,&outbox,&drift)
 if err!=nil||reserved!=303||consumed!=0||reservations!=3||grants!=3||journals!=0||outbox!=0||drift!=0{t.Fatalf("financial invariant: %d %d %d %d %d %d %d %v",reserved,consumed,reservations,grants,journals,outbox,drift,err)}
 t.Log("PASS: actual lock wait, hot account admission rejected, independent account granted, original identity retry and exact replay; no billing")
}
