package reservation

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	_ "github.com/lib/pq"
)

func candidate() Candidate {
	return Candidate{TenantID:"go-adapter",CampaignID:"c",AuctionID:"a",ImpressionID:"i",ContractVersion:"v1",Bid:auction.Bid{BidderID:"dsp",BidID:"bid",Currency:"USD",Price:1234567}}
}

func TestValidationAndUnknownState(t *testing.T) {
	c:=candidate()
	if !c.valid(){t.Fatal("valid candidate rejected")}
	for _,mutate:=range []func(*Candidate){
		func(c *Candidate){c.TenantID=""},func(c *Candidate){c.ContractVersion=" "},
		func(c *Candidate){c.Bid.Price=0},func(c *Candidate){c.Bid.Currency="usd"},
		func(c *Candidate){c.Bid.BidID=""},
	}{
		x:=c;mutate(&x)
		if x.valid(){t.Fatal("invalid candidate accepted")}
	}
	if _,err:=New(nil);err==nil{t.Fatal("nil database accepted")}
	for _,s:=range []State{Unknown,Insufficient,Released,Consumed,State("unexpected")}{
		if s.BudgetReserved(){t.Fatalf("incorrect reserved state %q",s)}
	}
	if !Reserved.BudgetReserved(){t.Fatal("reserved state not recognized")}
}

func TestPostgresReservation(t *testing.T){
	dsn:=os.Getenv("ADTECH_PG_TRADER_DSN")
	adminDSN:=os.Getenv("ADTECH_PG_ADMIN_DSN")
	if dsn=="" && adminDSN==""{t.Skip("explicit PostgreSQL integration environment required")}
	if dsn=="" || adminDSN==""{t.Fatal("both DSNs required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	admin,err:=sql.Open("postgres",adminDSN);if err!=nil{t.Fatal(err)};defer admin.Close()
	db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};defer db.Close()
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('go-adapter','c','USD',1234567)");err!=nil{t.Fatal(err)}
	s,err:=New(db);if err!=nil{t.Fatal(err)}
	c:=candidate()
	check:=func(c Candidate,want State,wantErr bool){
		t.Helper()
		got,err:=s.Reserve(ctx,c)
		if got!=want || (err!=nil)!=wantErr{t.Fatalf("got %q %v; want %q err=%v",got,err,want,wantErr)}
	}
	check(c,Reserved,false)
	check(c,Reserved,false)
	x:=c;x.Bid.BidID="different";check(x,Unknown,true)
	x=c;x.AuctionID="over";check(x,Insufficient,false)
	var total int64
	if err:=admin.QueryRowContext(ctx,"SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='go-adapter'").Scan(&total);err!=nil||total!=1234567{t.Fatalf("total %d %v",total,err)}
	var state string
	if err:=admin.QueryRowContext(ctx,"SELECT adtech_budget.release('go-adapter','c','a','i')").Scan(&state);err!=nil||state!="released"{t.Fatalf("release %q %v",state,err)}
	check(c,Released,false)
	dead,stop:=context.WithCancel(ctx);stop()
	if got,err:=s.Reserve(dead,c);got!=Unknown||err==nil{t.Fatalf("cancellation %q %v",got,err)}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	check(c,Unknown,true)
}
