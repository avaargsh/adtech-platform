package decision

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/lib/pq"
)

func TestHistoricalReaderValidation(t *testing.T) {
	if r, err := NewHistoricalReader(nil); r != nil || err == nil { t.Fatal("nil database accepted") }
	ctx := context.Background()
	var reader *HistoricalReader
	if version, found, err := reader.Lookup(ctx, HistoricalRequest{}); version != "" || found || err == nil { t.Fatal("nil reader accepted") }
	if version, found, err := (&HistoricalReader{}).Lookup(ctx, HistoricalRequest{}); version != "" || found || err == nil { t.Fatal("zero-value reader accepted") }
}

func TestRuntimeDigestGrammar(t *testing.T) {
	good := "runtime-sha256:" + strings.Repeat("a0", 32)
	if !validRuntimeDigest(good) { t.Fatal("canonical digest rejected") }
	for _, bad := range []string{"", "cfg1", good+" ", good[:len(good)-1], strings.ToUpper(good), "runtime-sha256:"+strings.Repeat("g",64)} {
		if validRuntimeDigest(bad) { t.Fatal("noncanonical runtime identity accepted") }
	}
}

func TestPostgresHistoricalRuntimeReader(t *testing.T) {
	if os.Getenv("ADTECH_HISTORICAL_READER_TEST") != "1" { t.Skip("explicit disposable source database required") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" { t.Fatalf("missing %s", key) }
		db, err := sql.Open("postgres", dsn)
		if err != nil { t.Fatal(err) }
		t.Cleanup(func(){ db.Close() })
		if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
		return db
	}
	trader, readDB := open("ADTECH_POLICY_GATEWAY_TRADER_DSN"), open("ADTECH_HISTORICAL_READER_DSN")
	reader, err := NewHistoricalReader(readDB)
	if err != nil { t.Fatal(err) }
	store, err := New(trader)
	if err != nil { t.Fatal(err) }
	const tenant = "decision-runtime-reader-go"
	req := HistoricalRequest{TenantID: tenant, AuctionID: "a", ImpressionID: "i", Auction: auction.Request{Currency: "USD", Floor: 100}}
	version := "runtime-sha256:"+strings.Repeat("1", 64)
	next := "runtime-sha256:"+strings.Repeat("2", 64)
	asRequest := func(r HistoricalRequest, v string) Request {
		return Request{TenantID:r.TenantID, AuctionID:r.AuctionID, ImpressionID:r.ImpressionID, Auction:r.Auction, ConfigVersion:v}
	}
	check := func(r HistoricalRequest,want string,wantFound bool){
		t.Helper()
		got, found, err := reader.Lookup(ctx,r)
		if err != nil || got!=want || found!=wantFound { t.Fatalf("lookup got %q %v %v",got,found,err) }
	}
	failed := func(r HistoricalRequest, code string){
		t.Helper()
		got, found, err := reader.Lookup(ctx,r)
		if got!="" || found || err==nil { t.Fatalf("lookup must fail closed: %q %v %v",got,found,err) }
		if code!="" { var e *pq.Error; if !errors.As(err,&e)||string(e.Code)!=code { t.Fatalf("want SQLSTATE %s: %v",code,err) } }
	}
	check(req,"",false)
	// The lookup must not observe an uncommitted decision through another login.
	tx,err := trader.BeginTx(ctx,nil)
	if err!=nil { t.Fatal(err) }
	defer tx.Rollback()
	var inserted string
	if err:=tx.QueryRowContext(ctx,"SELECT config_version FROM adtech_budget.record_auction_decision($1,$2,$3,$4,$5,$6,NULL,NULL,NULL,NULL,NULL)",req.TenantID,req.AuctionID,req.ImpressionID,req.Auction.Currency,int64(req.Auction.Floor),version).Scan(&inserted);err!=nil||inserted!=version{t.Fatalf("tentative decision %q %v",inserted,err)}
	check(req,"",false)
	if err:=tx.Commit();err!=nil{t.Fatal(err)}
	check(req,version,true) // explicit no-fill is still a committed record

	other:=req;other.TenantID=tenant+"-other"
	check(other,"",false)
	w:=winner()
	if _,err:=store.Record(ctx,asRequest(other,next),&w);err!=nil{t.Fatal(err)}
	check(other,next,true) // identical auction/impression, different tenant
	check(req,version,true)
	x:=req;x.Auction.Floor++
	failed(x,"23505")
	x=req;x.Auction.Currency="EUR"
	failed(x,"23505")
	x=req;x.AuctionID="legacy"
	if _,err:=store.Record(ctx,asRequest(x,"cfg-legacy"),nil);err!=nil{t.Fatal(err)}
	failed(x,"23514") // present legacy digest is not absence
	x=req;x.AuctionID="uppercase"
	if _,err:=store.Record(ctx,asRequest(x,"runtime-sha256:"+strings.Repeat("A",64)),nil);err!=nil{t.Fatal(err)}
	failed(x,"23514")
	x=req;x.AuctionID=" "
	failed(x,"")
	x=req;x.Auction.Floor=-1
	failed(x,"")
	x=req;x.Auction.Currency="usd"
	failed(x,"")
	var e *pq.Error
	// Actual least-privileged login: even the old read and write functions are denied.
	for _, q:=range []string{
		"SELECT * FROM adtech_budget.auction_decision LIMIT 1",
		"SELECT * FROM adtech_budget.account LIMIT 1",
		"SELECT * FROM adtech_budget.read_auction_decision('t','a','i','USD',0,'cfg')",
		"SELECT * FROM adtech_budget.record_auction_decision('t','a','i','USD',0,'cfg',NULL,NULL,NULL,NULL,NULL)",
		"SELECT adtech_budget.reserve_candidate('t','c','a','i','USD',1,'v','d','b')",
		"SELECT * FROM adtech_budget.authorize_policy_delivery('t','a','i')",
		"DELETE FROM adtech_budget.auction_decision WHERE false",
	}{
		_,err:=readDB.ExecContext(ctx,q)
		e=nil
		if !errors.As(err,&e)||string(e.Code)!="42501"{t.Fatalf("restricted capability not denied: %s: %v",q,err)}
	}
	_,err=trader.ExecContext(ctx,"SELECT * FROM adtech_budget.read_decision_runtime($1,$2,$3,$4,$5)",req.TenantID,req.AuctionID,req.ImpressionID,req.Auction.Currency,int64(req.Auction.Floor))
	e=nil
	if !errors.As(err,&e)||string(e.Code)!="42501"{t.Fatalf("trader inherited recovery capability: %v",err)}
	cctx,stop:=context.WithCancel(ctx);stop()
	if got,found,err:=reader.Lookup(cctx,req);got!=""||found||!errors.Is(err,context.Canceled){t.Fatalf("cancelled lookup %q %v %v",got,found,err)}
	if err:=readDB.Close();err!=nil{t.Fatal(err)}
	failed(req,"")
	t.Log("PASS: committed winner/no-fill runtime identity, concurrent visibility, tenant key correlation, request conflicts and legacy refusal, real least-privilege login, cancellation and closed DB")
}
