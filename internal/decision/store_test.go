package decision

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	_ "github.com/lib/pq"
)

func request() Request {
	return Request{TenantID:"decision-go",AuctionID:"a",ImpressionID:"i",ConfigVersion:"cfg1",Auction:auction.Request{Currency:"USD",Floor:100}}
}
func winner() Winner {
	return Winner{CampaignID:"c",ContractVersion:"v1",Bid:auction.Bid{BidderID:"dsp",BidID:"bid",Currency:"USD",Price:1234567}}
}

func TestValidation(t *testing.T) {
	r,w:=request(),winner()
	if !r.valid()||!w.valid(r){t.Fatal("valid input rejected")}
	x:=r;x.ConfigVersion=" "
	if x.valid(){t.Fatal("invalid config accepted")}
	x=r;x.Auction.Floor=-1
	if x.valid(){t.Fatal("negative floor accepted")}
	y:=w;y.Bid.Currency="EUR"
	if y.valid(r){t.Fatal("currency mismatch accepted")}
	y=w;y.Bid.Price=99
	if y.valid(r){t.Fatal("below floor accepted")}
	y=w;y.Bid.BidID=""
	if y.valid(r){t.Fatal("missing bid identity accepted")}
	if _,err:=New(nil);err==nil{t.Fatal("nil database accepted")}
}

func TestPostgresDecision(t *testing.T) {
	dsn:=os.Getenv("ADTECH_PG_TRADER_DSN")
	if dsn==""{t.Skip("explicit PostgreSQL integration environment required")}
	db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};defer db.Close()
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	s,err:=New(db);if err!=nil{t.Fatal(err)}
	r,w:=request(),winner()
	if got,found,err:=s.Read(ctx,r);err!=nil||found||got.Winner!=nil{t.Fatalf("missing decision: %+v %v %v",got,found,err)}
	got,err:=s.Record(ctx,r,&w)
	if err!=nil||got.Winner==nil||*got.Winner!=w{t.Fatalf("record: %+v %v",got,err)}
	other:=w;other.Bid.BidID="changed";other.Bid.Price++
	got,err=s.Record(ctx,r,&other)
	if err!=nil||got.Winner==nil||*got.Winner!=w{t.Fatalf("canonical record: %+v %v",got,err)}
	got,found,err:=s.Read(ctx,r)
	if err!=nil||!found||got.Winner==nil||*got.Winner!=w{t.Fatalf("recovered: %+v %v %v",got,found,err)}
	x:=r;x.Auction.Floor++
	if _,found,err:=s.Read(ctx,x);err==nil||found{t.Fatal("request conflict accepted")}
	x=r;x.ConfigVersion="cfg2"
	if _,err:=s.Record(ctx,x,&w);err==nil{t.Fatal("configuration conflict accepted")}
	x=r;x.AuctionID="no-fill"
	got,err=s.Record(ctx,x,nil)
	if err!=nil||got.Winner!=nil{t.Fatalf("no fill: %+v %v",got,err)}
	got,found,err=s.Read(ctx,x)
	if err!=nil||!found||got.Winner!=nil{t.Fatalf("no-fill replay: %+v %v %v",got,found,err)}
	got,err=s.Record(ctx,x,&w)
	if err!=nil||got.Winner!=nil{t.Fatalf("no-fill reopened: %+v %v",got,err)}
	dead,stop:=context.WithCancel(ctx);stop()
	if _,found,err:=s.Read(dead,r);err==nil||found{t.Fatal("cancelled read interpreted as success")}
	if _,err:=s.Record(dead,r,&w);err==nil{t.Fatal("cancelled write accepted")}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	if _,found,err:=s.Read(ctx,r);err==nil||found{t.Fatal("closed DB interpreted as success")}
	if _,err:=s.Record(ctx,r,&w);err==nil{t.Fatal("closed DB write accepted")}
}
