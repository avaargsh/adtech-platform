package delivery

import (
 "context"
 "database/sql"
 "os"
 "testing"
 "time"

 _ "github.com/lib/pq"
)

func TestInvalidAuthorizationInput(t *testing.T) {
 if _,err:=New(nil);err==nil { t.Fatal("nil database accepted") }
 db,err:=sql.Open("postgres","postgres://unused:unused@127.0.0.1:1/unused?sslmode=disable")
 if err!=nil { t.Fatal(err) }
 defer db.Close()
 s,err:=New(db)
 if err!=nil {t.Fatal(err)}
 for _,r:=range []Request{{},{TenantID:" tenant",AuctionID:"a",ImpressionID:"i"},{TenantID:"t",AuctionID:"a",ImpressionID:"i\x00"}} {
  if id,err:=s.Authorize(context.Background(),r);id!=""||err==nil {t.Fatalf("invalid request: %q %v",id,err)}
 }
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 if id,err:=s.Authorize(ctx,Request{TenantID:"t",AuctionID:"a",ImpressionID:"i"});id!=""||err==nil {t.Fatalf("canceled request: %q %v",id,err)}
}

func TestGrantIDValidation(t *testing.T) {
 for _,id:=range []string{"","00000000-0000-0000-0000-000000000000","not-a-uuid","a2345678-1234-1234-1234-12345678901z","a2345678123412341234123456789012"} {
  if validGrantID(id) {t.Fatalf("invalid grant ID accepted: %q",id)}
 }
 if !validGrantID("a2345678-1234-1234-1234-123456789012") {t.Fatal("valid UUID rejected")}
}

func TestPostgresDeliveryStore(t *testing.T) {
 dsn,adminDSN:=os.Getenv("ADTECH_PG_DELIVERY_DSN"),os.Getenv("ADTECH_PG_ADMIN_DSN")
 if dsn==""&&adminDSN=="" {t.Skip("explicit PostgreSQL integration environment required")}
 if dsn==""||adminDSN=="" {t.Fatal("both DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 admin,err:=sql.Open("postgres",adminDSN);if err!=nil {t.Fatal(err)};defer admin.Close()
 db,err:=sql.Open("postgres",dsn);if err!=nil {t.Fatal(err)};defer db.Close()
 s,err:=New(db);if err!=nil {t.Fatal(err)}
 for _,q:=range []string{
  "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('delivery-go','c','USD',1000)",
  "INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('delivery-go','cfg','dsp','c','v1','pub','creative',1500,60)",
  "SELECT * FROM adtech_budget.record_auction_decision('delivery-go','a','i','USD',1,'cfg','dsp','bid','c','v1',101)",
  "SELECT adtech_budget.reserve_candidate('delivery-go','c','a','i','USD',101,'v1','dsp','bid')",
 } {
  if _,err:=admin.ExecContext(ctx,q);err!=nil {t.Fatal(err)}
 }
 r:=Request{TenantID:"delivery-go",AuctionID:"a",ImpressionID:"i"}
 id,err:=s.Authorize(ctx,r);if err!=nil||!validGrantID(string(id)) {t.Fatalf("grant: %q %v",id,err)}
 retry,err:=s.Authorize(ctx,r);if err!=nil||retry!=id {t.Fatalf("replay: %q %v",retry,err)}
 var got string
 var grants,bindings,journals,outbox,reserved,consumed int64
 err=admin.QueryRowContext(ctx,`SELECT
 (SELECT authorization_id::text FROM adtech_budget.delivery_authorization WHERE tenant_id='delivery-go'),
 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id='delivery-go'),
 (SELECT count(*) FROM adtech_budget.delivery_policy_binding WHERE tenant_id='delivery-go'),
 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='delivery-go'),
 (SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='delivery-go'),
 reserved_nano,consumed_nano FROM adtech_budget.account WHERE tenant_id='delivery-go' AND campaign_id='c'`).Scan(&got,&grants,&bindings,&journals,&outbox,&reserved,&consumed)
 if err!=nil||got!=string(id)||grants!=1||bindings!=1||journals!=0||outbox!=0||reserved!=101||consumed!=0 {t.Fatalf("unexpected state: %q %d %d %d %d %d %d %v",got,grants,bindings,journals,outbox,reserved,consumed,err)}
 if id,err:=s.Authorize(ctx,Request{TenantID:"delivery-go",AuctionID:"missing",ImpressionID:"i"});id!=""||err==nil {t.Fatalf("missing decision: %q %v",id,err)}
 if _,err:=admin.ExecContext(ctx,"SELECT adtech_budget.release('delivery-go','c','a','i')");err!=nil {t.Fatal(err)}
 if id,err:=s.Authorize(ctx,r);id!=""||err==nil {t.Fatalf("released grant: %q %v",id,err)}
 if err:=db.Close();err!=nil {t.Fatal(err)}
 if id,err:=s.Authorize(ctx,r);id!=""||err==nil {t.Fatalf("closed DB: %q %v",id,err)}
}
