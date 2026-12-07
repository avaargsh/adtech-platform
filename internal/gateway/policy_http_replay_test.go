package gateway

import (
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/hex"
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "os"
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
 "github.com/avaargsh/adtech-platform/internal/decision"
 "github.com/avaargsh/adtech-platform/internal/demand"
 "github.com/avaargsh/adtech-platform/internal/policyservice"
 "github.com/avaargsh/adtech-platform/internal/reservation"
)

// Exercise existing private auction HTTP and trusted Go billing boundaries.
// Synthetic evidence is NOT authenticated external impression traffic.
func TestPostgresHTTPPolicyReplay(t *testing.T) {
 td,dd,bd,ad:=os.Getenv("ADTECH_POLICY_GATEWAY_TRADER_DSN"),os.Getenv("ADTECH_POLICY_DELIVERY_DSN"),os.Getenv("ADTECH_POLICY_BILLING_DSN"),os.Getenv("ADTECH_POLICY_ADMIN_DSN")
 if td==""&&dd==""&&bd==""&&ad=="" {t.Skip("explicit replay integration environment required")}
 if td==""||dd==""||bd==""||ad=="" {t.Fatal("all four DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 admin,trader,deliveryDB,billingDB:=open(ad),open(td),open(dd),open(bd)
 for _,q:=range []string{
  "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('http-policy-replay','c','USD',101)",
  "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('http-policy-replay','cfg','trusted','c','v1','policy-publisher','creative',1500,300)",
 }{if _,err:=admin.ExecContext(ctx,q);err!=nil{t.Fatal(err)}}
 var calls atomic.Int32
 dsp:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  calls.Add(1)
  var q struct{AuctionID string `json:"auction_id"`;ImpressionID string `json:"impression_id"`}
  if err:=json.NewDecoder(r.Body).Decode(&q);err!=nil{http.Error(w,"invalid request",400);return}
  w.Header().Set("Content-Type","application/json")
  _=json.NewEncoder(w).Encode(map[string]any{"auction_id":q.AuctionID,"impression_id":q.ImpressionID,"bid_id":"bid-"+q.AuctionID,"currency":"USD","price":json.Number("0.000101")})
 }))
 defer dsp.Close()
 bidder,err:=httpdsp.New(dsp.URL,2*time.Second);if err!=nil{t.Fatal(err)}
 engine,err:=demand.New(2,2*time.Second,[]demand.Adapter{{ID:"trusted",Bidder:bidder}});if err!=nil{t.Fatal(err)}
 d,err:=decision.New(trader);if err!=nil{t.Fatal(err)}
 s,err:=reservation.New(trader);if err!=nil{t.Fatal(err)}
 a,err:=policyservice.NewDelivery(deliveryDB);if err!=nil{t.Fatal(err)}
 b,err:=policyservice.NewBilling(billingDB);if err!=nil{t.Fatal(err)}
 h,err:=NewPolicyDelivery(engine,2,s,d,a,map[string]Route{"trusted":{TenantID:"http-policy-replay",CampaignID:"c",ContractVersion:"v1",Currency:"USD"}},"http-policy-replay","cfg",5*time.Second)
 if err!=nil{t.Fatal(err)}
 server:=httptest.NewServer(h);defer server.Close()
 request:=func(body string)result{
  t.Helper()
  req,err:=http.NewRequestWithContext(ctx,http.MethodPost,server.URL+"/v1/auction",strings.NewReader(body));if err!=nil{t.Fatal(err)}
  req.Header.Set("Content-Type","application/json")
  resp,err:=server.Client().Do(req);if err!=nil{t.Fatal(err)};defer resp.Body.Close()
  var out result
  if resp.StatusCode!=200{t.Fatalf("unexpected status %d",resp.StatusCode)}
  if err:=json.NewDecoder(resp.Body).Decode(&out);err!=nil{t.Fatal(err)}
  return out
 }
 const body=`{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.000001}`
 first:=request(body)
 if first.Status!="DELIVERY_AUTHORIZED"||!first.DeliveryAuthorized||first.AuthorizationID==""||first.Price!=101||first.BidID!="bid-a"{t.Fatalf("unexpected grant %+v",first)}
 retry:=request(body)
 if retry.AuthorizationID!=first.AuthorizationID||!retry.DeliveryAuthorized||calls.Load()!=1{t.Fatalf("grant replay %+v calls=%d",retry,calls.Load())}
 var occurred time.Time
 if err:=admin.QueryRowContext(ctx,"SELECT issued_at FROM adtech_budget.delivery_authorization WHERE tenant_id='http-policy-replay' AND authorization_id=$1::uuid",first.AuthorizationID).Scan(&occurred);err!=nil{t.Fatal(err)}
 // Fixture timestamp is the database-issued time, not evidence of real display.
 digest:=sha256.Sum256([]byte("synthetic fixture impression a/i/creative"))
 e:=policyservice.Impression{Key:policyservice.Key{TenantID:"http-policy-replay",AuctionID:"a",ImpressionID:"i"},AuthorizationID:first.AuthorizationID,EventID:"event",CreativeID:"creative",OccurredAt:occurred,PayloadSHA256:hex.EncodeToString(digest[:])}
 assertCounts:=func(wantReserved,wantConsumed,wantPosted int64){
  t.Helper()
  var reserved,consumed,decisions,reservations,candidates,grants,bindings,evidence,journal,outbox int64
  err:=admin.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
   (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.candidate_binding WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.delivery_policy_binding WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.impression_evidence WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='http-policy-replay'),
   (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='http-policy-replay')
   FROM adtech_budget.account WHERE tenant_id='http-policy-replay' AND campaign_id='c'`).Scan(&reserved,&consumed,&decisions,&reservations,&candidates,&grants,&bindings,&evidence,&journal,&outbox)
  if err!=nil||reserved!=wantReserved||consumed!=wantConsumed||decisions!=1||reservations!=1||candidates!=1||grants!=1||bindings!=1||evidence!=wantPosted||journal!=wantPosted||outbox!=wantPosted{t.Fatalf("invariants reserved=%d consumed=%d decisions=%d reservations=%d candidates=%d grants=%d bindings=%d evidence=%d journal=%d outbox=%d err=%v",reserved,consumed,decisions,reservations,candidates,grants,bindings,evidence,journal,outbox,err)}
 }
 assertCounts(101,0,0)
 bad:=e;bad.CreativeID="wrong"
 if err:=b.Post(ctx,bad);err==nil{t.Fatal("wrong creative accepted")}
 assertCounts(101,0,0)
 if err:=b.Post(ctx,e);err!=nil{t.Fatal(err)}
 // Recreate billing pool and store to exercise durable replay after response loss.
 // First successful response is intentionally ignored by this synthetic caller.
 if err:=billingDB.Close();err!=nil{t.Fatal(err)}
 b,err=policyservice.NewBilling(open(bd));if err!=nil{t.Fatal(err)}
 if err:=b.Post(ctx,e);err!=nil{t.Fatal("exact replay",err)}
 bad=e;bad.EventID="second"
 if err:=b.Post(ctx,bad);err==nil{t.Fatal("duplicate charge accepted")}
 terminal:=request(body)
 if terminal.Status!="NO_FILL"||terminal.DeliveryAuthorized||terminal.AuthorizationID!=""||calls.Load()!=1{t.Fatalf("terminal replay %+v calls=%d",terminal,calls.Load())}
 assertCounts(0,101,1)
 var ledger,state,actualDigest string
 err=admin.QueryRowContext(ctx,`SELECT j.publisher_id||':'||j.fee_bps||':'||j.amount_nano||':'||j.fee_nano||':'||j.publisher_nano,r.state,e.payload_sha256
  FROM adtech_budget.journal j JOIN adtech_budget.reservation r USING(tenant_id,auction_id,impression_id)
  JOIN adtech_budget.impression_evidence e USING(tenant_id,event_id)
  WHERE j.tenant_id='http-policy-replay' AND j.event_id='event'`).Scan(&ledger,&state,&actualDigest)
 if err!=nil||ledger!="policy-publisher:1500:101:15:86"||state!="consumed"||actualDigest!=e.PayloadSHA256{t.Fatalf("posted record %q %q %q %v",ledger,state,actualDigest,err)}
 t.Log("synthetic HTTP auction -> committed grant -> trusted Go billing -> exact replay; 101=15+86; one DSP call")
}
