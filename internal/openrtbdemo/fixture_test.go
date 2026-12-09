package openrtbdemo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/auction"
)

const request = `{"id":"auction-1","test":1,"at":1,"imp":[{"id":"imp-1","banner":{"w":300,"h":250},"bidfloor":1}],"tmax":500}`

func quote(id string, price int64) *demand.Quote {
	return &demand.Quote{BidID: id, Currency: "USD", Price: auction.Price(price)}
}

func config(s ...Scenario) Config {
	return Config{Currency: "USD", Width: 300, Height: 250, MaxInFlight: 2,
		MaxConcurrentBids: 2, RequestCeiling: time.Second, BidTimeout: 200*time.Millisecond, Scenarios: s}
}

func TestAuctionFixture(t *testing.T) {
	for _, tc := range []struct{
		name string
		scenarios []Scenario
		want string
	}{
		{"highest", []Scenario{{AdapterID:"a", Seat:"seat-a", Quote:quote("a1",1500000)}, {AdapterID:"b", Seat:"seat-b", Quote:quote("b1",2300000)}, {AdapterID:"c", Seat:"seat-c"}}, "b"},
		{"tie", []Scenario{{AdapterID:"b", Seat:"seat-b", Quote:quote("b1",2300000)}, {AdapterID:"a", Seat:"seat-a", Quote:quote("a1",2300000)}}, "a"},
		{"no-fill", []Scenario{{AdapterID:"a", Seat:"seat-a"}, {AdapterID:"b", Seat:"seat-b", Quote:quote("b1",999999)}}, ""},
		{"wire rejection", []Scenario{{AdapterID:"a", Seat:"seat-a", Wire:&WireReply{Status:200, Body:[]byte(`{"id":"wrong"}`)}}, {AdapterID:"b", Seat:"seat-b", Quote:quote("b1",2300000)}}, "b"},
	}{
		t.Run(tc.name, func(t *testing.T){
			f,err:=New(config(tc.scenarios...)); if err!=nil { t.Fatal(err) }
			for i:=0;i<3;i++ {
				r,err:=f.Run(context.Background(),[]byte(request)); if err!=nil { t.Fatal(err) }
				if !r.NonBillable || r.AuctionID!="auction-1" || r.ImpressionID!="imp-1" || r.Currency!="USD" || r.TimedOut { t.Fatal(r) }
				if tc.want=="" { if r.Status!="NO_FILL" || r.Winner!=nil {t.Fatal(r)} } else if r.Status!="CANDIDATE" || r.Winner==nil || r.Winner.AdapterID!=tc.want || r.Winner.PriceMicroCPM!=2300000 {t.Fatal(r)}
			}
		})
	}
}

func TestFixtureBoundaries(t *testing.T) {
	s:=Scenario{AdapterID:"a", Seat:"seat-a", Quote:quote("a1",2000000)}
	if _,err:=New(config(s,s)); err==nil {t.Fatal("duplicate adapter")}
	c:=config(s); c.MaxInFlight=1
	f,err:=New(c); if err!=nil {t.Fatal(err)}
	// A fixture holds its configured admission capacity independently of demand slots.
	f.inFlight<-struct{}{}
	if r,err:=f.Run(context.Background(),[]byte(request)); !errors.Is(err,ErrBusy) || r!=(Result{}) {t.Fatal(r,err)}
	<-f.inFlight
	for _,data:=range []string{`{"test":0}`, `{"id":"a","test":1,"at":1,"imp":[{"id":"i","banner":{"w":1,"h":1}}]}`} {
		if r,err:=f.Run(context.Background(),[]byte(data)); err==nil || r!=(Result{}) {t.Fatal(r,err)}
	}
	// Source configuration may be modified by its caller after New; fixture is immutable.
	s.Quote.Price=1
	r,err:=f.Run(context.Background(),[]byte(request)); if err!=nil || r.Winner==nil || r.Winner.PriceMicroCPM!=2000000 {t.Fatal(r,err)}
	ctx,cancel:=context.WithCancel(context.Background()); cancel()
	if r,err:=f.Run(ctx,[]byte(request)); !errors.Is(err,context.Canceled) || r!=(Result{}) {t.Fatal(r,err)}
}

func TestFixtureTimeout(t *testing.T) {
	s:=Scenario{AdapterID:"a",Seat:"seat-a",Quote:quote("a1",2000000),Delay:time.Second}
	c:=config(s); c.BidTimeout=10*time.Millisecond
	f,err:=New(c); if err!=nil {t.Fatal(err)}
	r,err:=f.Run(context.Background(),[]byte(request)); if err!=nil || r.Status!="NO_FILL" || !r.TimedOut || r.Winner!=nil {t.Fatal(r,err)}
	c.BidTimeout=200*time.Millisecond
	f,err=New(c); if err!=nil {t.Fatal(err)}
	ctx,cancel:=context.WithTimeout(context.Background(),10*time.Millisecond); defer cancel()
	if r,err:=f.Run(ctx,[]byte(request)); !errors.Is(err,context.DeadlineExceeded) || r!=(Result{}) {t.Fatal(r,err)}
}
