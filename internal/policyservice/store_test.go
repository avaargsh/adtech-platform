package policyservice

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

func TestInputValidation(t *testing.T) {
	key:=Key{TenantID:"service-test",AuctionID:"a",ImpressionID:"i"}
	e:=Impression{Key:key,AuthorizationID:"12345678-1234-4234-8234-123456789abc",EventID:"e",CreativeID:"creative",OccurredAt:time.Date(2026,1,1,0,0,0,123456000,time.UTC),PayloadSHA256:strings.Repeat("a",64)}
	if !key.valid()||!e.valid(){t.Fatal("valid input rejected")}
	x:=e;x.AuthorizationID="not-a-uuid";if x.valid(){t.Fatal("invalid grant")}
	x=e;x.PayloadSHA256=strings.Repeat("A",64);if x.valid(){t.Fatal("noncanonical digest")}
	x=e;x.OccurredAt=x.OccurredAt.Add(time.Nanosecond);if x.valid(){t.Fatal("sub-microsecond ambiguity")}
	x=e;x.OccurredAt=time.Time{};if x.valid(){t.Fatal("missing timestamp")}
	x=e;x.CreativeID=" ";if x.valid(){t.Fatal("missing creative")}
	if _,err:=NewDelivery(nil);err==nil{t.Fatal("nil delivery DB")}
	if _,err:=NewBilling(nil);err==nil{t.Fatal("nil billing DB")}
}

func TestPostgresPolicyServices(t *testing.T){
	deliveryDSN,billingDSN,adminDSN:=os.Getenv("ADTECH_POLICY_DELIVERY_DSN"),os.Getenv("ADTECH_POLICY_BILLING_DSN"),os.Getenv("ADTECH_POLICY_ADMIN_DSN")
	if deliveryDSN==""&&billingDSN==""&&adminDSN==""{t.Skip("explicit integration environment required")}
	if deliveryDSN==""||billingDSN==""||adminDSN==""{t.Fatal("all three DSNs required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
	admin,deliveryDB,billingDB:=open(adminDSN),open(deliveryDSN),open(billingDSN)
	for _,q:=range []string{
		"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('go-policy-service','c','USD',1000)",
		"INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('go-policy-service','cfg','dsp','c','v1','policy-publisher','creative',1500,300)",
		"SELECT adtech_budget.record_auction_decision('go-policy-service','a','i','USD',1,'cfg','dsp','bid','c','v1',101)",
		"SELECT adtech_budget.reserve_candidate('go-policy-service','c','a','i','USD',101,'v1','dsp','bid')",
	}{if _,err:=admin.ExecContext(ctx,q);err!=nil{t.Fatal(err)}}
	d,err:=NewDelivery(deliveryDB);if err!=nil{t.Fatal(err)}
	b,err:=NewBilling(billingDB);if err!=nil{t.Fatal(err)}
	key:=Key{TenantID:"go-policy-service",AuctionID:"a",ImpressionID:"i"}
	grant,err:=d.Authorize(ctx,key)
	if err!=nil||!validUUID(grant){t.Fatalf("grant %q %v",grant,err)}
	replay,err:=d.Authorize(ctx,key);if err!=nil||replay!=grant{t.Fatalf("replay %q %v",replay,err)}
	wrongDelivery,err:=NewDelivery(billingDB);if err!=nil{t.Fatal(err)}
	if g,err:=wrongDelivery.Authorize(ctx,key);err==nil||g!=""{t.Fatal("billing role issued grant")}
	var occurred time.Time
	if err:=admin.QueryRowContext(ctx,"SELECT issued_at FROM adtech_budget.delivery_authorization WHERE tenant_id='go-policy-service'").Scan(&occurred);err!=nil{t.Fatal(err)}
	e:=Impression{Key:key,AuthorizationID:grant,EventID:"e",CreativeID:"creative",OccurredAt:occurred,PayloadSHA256:strings.Repeat("a",64)}
	wrongBilling,err:=NewBilling(deliveryDB);if err!=nil{t.Fatal(err)}
	if err:=wrongBilling.Post(ctx,e);err==nil{t.Fatal("delivery role billed")}
	x:=e;x.CreativeID="forged";if err:=b.Post(ctx,x);err==nil{t.Fatal("wrong creative accepted")}
	if err:=b.Post(ctx,e);err!=nil{t.Fatal(err)}
	if err:=b.Post(ctx,e);err!=nil{t.Fatal("exact replay",err)}
	x=e;x.PayloadSHA256=strings.Repeat("b",64);if err:=b.Post(ctx,x);err==nil{t.Fatal("digest conflict accepted")}
	if g,err:=d.Authorize(ctx,key);err==nil||g!=""{t.Fatal("consumed grant reauthorized")}
	dead,stop:=context.WithCancel(ctx);stop()
	if g,err:=d.Authorize(dead,key);err==nil||g!=""{t.Fatal("cancelled authorization")}
	if err:=b.Post(dead,e);err==nil{t.Fatal("cancelled post")}
	var ledger string
	if err:=admin.QueryRowContext(ctx,"SELECT publisher_id||':'||fee_bps||':'||amount_nano||':'||fee_nano||':'||publisher_nano FROM adtech_budget.journal WHERE tenant_id='go-policy-service'").Scan(&ledger);err!=nil||ledger!="policy-publisher:1500:101:15:86"{t.Fatalf("journal %q %v",ledger,err)}
	if err:=billingDB.Close();err!=nil{t.Fatal(err)}
	if err:=b.Post(ctx,e);err==nil{t.Fatal("closed DB post succeeded")}
}
