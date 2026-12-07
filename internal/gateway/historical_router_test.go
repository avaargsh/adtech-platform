package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/demand"
)

func TestHistoricalFirstSelectsOnlyOnCleanAbsence(t *testing.T) {
	for _,tc:=range []struct{
		name string
		found bool
		historical http.Handler
		err error
		want, firstCalls int
	}{
		{"history",true,http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(201)}),nil,201,0},
		{"absent",false,nil,nil,202,1},
		{"history failure",false,nil,errors.New("unavailable"),503,0},
		{"reported found without handler",true,nil,nil,503,0},
		{"reported absence with handler",false,http.HandlerFunc(func(http.ResponseWriter,*http.Request){t.Fatal("invalid selector result dispatched")}),nil,503,0},
	}{
		t.Run(tc.name,func(t *testing.T){
			reads,firsts:=0,0
			h,err:=NewHistoricalFirst(2,func(_ context.Context,r demand.Request)(http.Handler,bool,error){
				reads++
				if r.AuctionID!="a"||r.ImpressionID!="i"||r.Auction.Currency!="USD"||r.Auction.Floor!=100000{t.Fatal("request was not normalized")}
				return tc.historical,tc.found,tc.err
			},func(_ context.Context,r demand.Request)(http.Handler,error){
				firsts++
				return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
					got,err:=decodeRequest(r.Body)
					if err!=nil||got.AuctionID!="a"||got.Auction.Floor!=100000{t.Fatal("forwarded body differs from normalized selection")}
					w.WriteHeader(202)
				}),nil
			})
			if err!=nil{t.Fatal(err)}
			if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=tc.want||reads!=1||firsts!=tc.firstCalls{t.Fatalf("status %d reads=%d firsts=%d",w.Code,reads,firsts)}
			for _,x:=range []struct{method,path,body string;code int}{
				{"GET","/v1/auction",valid,405},
				{"POST","/v1/impressions",valid,404},
				{"POST","/v1/auction",valid+"{}",400},
				{"POST","/v1/auction",valid+strings.Repeat(" ",MaxRequestBytes),413},
			}{
				if w:=send(h,x.method,x.path,"application/json",x.body);w.Code!=x.code{t.Fatalf("invalid ingress %d",w.Code)}
			}
			if reads!=1||firsts!=tc.firstCalls{t.Fatal("malformed request reached selector")}
		})
	}
}

func TestHistoricalFirstSerializesSameKey(t *testing.T){
	var committed atomic.Bool
	var reads,firsts atomic.Int32
	entered,release:=make(chan struct{}),make(chan struct{})
	history:=func(ctx context.Context,r demand.Request)(http.Handler,bool,error){
		if r.AuctionID!="a"{return nil,false,nil}
		reads.Add(1)
		if !committed.Load(){return nil,false,nil}
		return http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(201)}),true,nil
	}
	first:=func(ctx context.Context,r demand.Request)(http.Handler,error){
		if r.AuctionID!="a"{return http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(204)}),nil}
		firsts.Add(1)
		return http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){
			close(entered)
			select{case <-release:case <-ctx.Done():w.WriteHeader(408);return}
			committed.Store(true)
			w.WriteHeader(201)
		}),nil
	}
	h,err:=NewHistoricalFirst(4,history,first)
	if err!=nil{t.Fatal(err)}
	results:=make(chan int,2)
	ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
	request:=func(){
		r:=httptest.NewRequest("POST","/v1/auction",strings.NewReader(valid)).WithContext(ctx)
		r.Header.Set("Content-Type","application/json")
		w:=httptest.NewRecorder();h.ServeHTTP(w,r);results<-w.Code
	}
	go request()
	select{case <-entered:case <-ctx.Done():t.Fatal("first request not entered")}
	go request()
	// A different key is independent while the first key is held.
	different:=httptest.NewRequest("POST","/v1/auction",strings.NewReader(strings.Replace(valid,`"a"`,`"different"`,1))).WithContext(ctx)
	different.Header.Set("Content-Type","application/json")
	w:=httptest.NewRecorder();h.ServeHTTP(w,different)
	if w.Code!=204{t.Fatalf("different key blocked %d",w.Code)}
	close(release)
	for i:=0;i<2;i++{select{case code:=<-results:if code!=201{t.Fatalf("request %d",code)};case <-ctx.Done():t.Fatal("dispatch did not complete")}}
	if reads.Load()!=2||firsts.Load()!=1{t.Fatalf("duplicate first selection reads=%d firsts=%d",reads.Load(),firsts.Load())}
	h.mu.Lock();defer h.mu.Unlock();if len(h.active)!=0{t.Fatal("key entries leaked")}
}

func TestHistoricalFirstCancellationAndAdmission(t *testing.T){
	h,err:=NewHistoricalFirst(1,func(context.Context,demand.Request)(http.Handler,bool,error){t.Fatal("unexpected lookup");return nil,false,nil},func(context.Context,demand.Request)(http.Handler,error){t.Fatal("unexpected first selection");return nil,nil})
	if err!=nil{t.Fatal(err)}
	r:=demand.Request{AuctionID:"a",ImpressionID:"i"}
	release,err:=h.acquire(context.Background(),r);if err!=nil{t.Fatal(err)}
	// A different currency/floor cannot evade serialization; the key is
	// auction/impression only. The wait is context cancellable.
	other:=r;other.Auction.Currency="EUR";other.Auction.Floor=2
	ctx,cancel:=context.WithTimeout(context.Background(),50*time.Millisecond);defer cancel()
	if got,err:=h.acquire(ctx,other);got!=nil||!errors.Is(err,context.DeadlineExceeded){t.Fatal("canceled wait acquired key")}
	release()
	h.mu.Lock();if len(h.active)!=0{t.Fatal("key leaked")};h.mu.Unlock()
	h.slots<-struct{}{}
	if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=503{t.Fatal("overload admitted")}
	<-h.slots
}

func TestHistoricalFirstUncertainFirstSelection(t *testing.T){
	for _,failure:=range []error{nil,errors.New("unavailable")}{
		h,err:=NewHistoricalFirst(1,func(context.Context,demand.Request)(http.Handler,bool,error){return nil,false,nil},func(context.Context,demand.Request)(http.Handler,error){return nil,failure})
		if err!=nil{t.Fatal(err)}
		if w:=send(h,"POST","/v1/auction","application/json",valid);w.Code!=503{t.Fatal("missing or failed first handler was accepted")}
	}
}
