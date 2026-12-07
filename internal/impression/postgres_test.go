package impression

import (
 "context"
 "database/sql"
 "encoding/json"
 "net/http/httptest"
 "os"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/policyservice"
 _ "github.com/lib/pq"
)

func TestPostgresAuthenticatedIngress(t *testing.T){
 dd,bd,ad:=os.Getenv("ADTECH_POLICY_DELIVERY_DSN"),os.Getenv("ADTECH_POLICY_BILLING_DSN"),os.Getenv("ADTECH_POLICY_ADMIN_DSN")
 if dd==""&&bd==""&&ad==""{t.Skip("explicit PostgreSQL integration environment required")}
 if dd==""||bd==""||ad==""{t.Fatal("all three DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 admin,deliveryDB,billingDB:=open(ad),open(dd),open(bd)
 for _,q:=range []string{
  "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('signed-ingress','c','USD',1000)",
  "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('signed-ingress','cfg','dsp','c','v1','pub','creative',1500,300)",
  "SELECT adtech_budget.record_auction_decision('signed-ingress','a','i','USD',1,'cfg','dsp','bid','c','v1',101)",
  "SELECT adtech_budget.reserve_candidate('signed-ingress','c','a','i','USD',101,'v1','dsp','bid')",
 }{if _,err:=admin.ExecContext(ctx,q);err!=nil{t.Fatal(err)}}
 d,err:=policyservice.NewDelivery(deliveryDB);if err!=nil{t.Fatal(err)}
 b,err:=policyservice.NewBilling(billingDB);if err!=nil{t.Fatal(err)}
 id,err:=d.Authorize(ctx,policyservice.Key{TenantID:"signed-ingress",AuctionID:"a",ImpressionID:"i"});if err!=nil{t.Fatal(err)}
 var occurred time.Time
 if err:=admin.QueryRowContext(ctx,"SELECT issued_at FROM adtech_budget.delivery_authorization WHERE tenant_id='signed-ingress'").Scan(&occurred);err!=nil{t.Fatal(err)}
 raw,err:=json.Marshal(map[string]string{"tenant_id":"signed-ingress","auction_id":"a","impression_id":"i","authorization_id":id,"event_id":"e","creative_id":"creative","occurred_at":occurred.UTC().Format(time.RFC3339Nano)});if err!=nil{t.Fatal(err)}
 key:=[]byte("synthetic-ci-key-0123456789abcdef")
 h,err:=New(b,map[string]Credential{"producer":{TenantID:"signed-ingress",CreativeID:"creative",Secret:key}},8,5*time.Second);if err!=nil{t.Fatal(err)}
 send:=func(raw,keyID string,want int){t.Helper();w:=httptest.NewRecorder();h.ServeHTTP(w,signedRequest(raw,keyID,key,time.Now()));if w.Code!=want{t.Fatalf("status %d want %d body=%s",w.Code,want,w.Body.String())}}
 send(string(raw),"unknown",401)
 send(string(raw),"producer",200)
 send(string(raw),"producer",200)
 send(strings.Replace(string(raw),`"event_id":"e"`,`"event_id":"e2"`,1),"producer",503)
 var ledger string
 if err:=admin.QueryRowContext(ctx,"SELECT publisher_id||':'||fee_bps||':'||amount_nano||':'||fee_nano||':'||publisher_nano FROM adtech_budget.journal WHERE tenant_id='signed-ingress'").Scan(&ledger);err!=nil||ledger!="pub:1500:101:15:86"{t.Fatalf("journal %q %v",ledger,err)}
}
