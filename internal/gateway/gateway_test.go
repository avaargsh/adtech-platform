package gateway

import (
 "context"
 "encoding/json"
 "fmt"
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
 "github.com/avaargsh/adtech-platform/internal/demand"
)

const valid = `{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.1}`

type stub func(context.Context, demand.Request) (demand.Quote, bool, error)
func (f stub) Bid(ctx context.Context,r demand.Request)(demand.Quote,bool,error){return f(ctx,r)}

func handler(t *testing.T,b demand.Bidder) http.Handler {
 t.Helper()
 e,err:=demand.New(2,time.Second,[]demand.Adapter{{ID:"trusted",Bidder:b}})
 if err!=nil {t.Fatal(err)}
 h,err:=New(e,1)
 if err!=nil {t.Fatal(err)}
 return h
}
func send(h http.Handler,method,path,media,body string)*httptest.ResponseRecorder{
 r:=httptest.NewRequest(method,path,strings.NewReader(body))
 r.Header.Set("Content-Type",media)
 w:=httptest.NewRecorder()
 h.ServeHTTP(w,r)
 return w
}
func TestHTTPRoundTrip(t *testing.T){
 s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Content-Type","application/json")
 fmt.Fprint(w,`{"auction_id":"a","impression_id":"i","bid_id":"b","currency":"USD","price":0.123456}`)
 }))
 defer s.Close()
 b,err:=httpdsp.New(s.URL,time.Second)
 if err!=nil{t.Fatal(err)}
 w:=send(handler(t,b),"POST","/v1/auction","application/json",valid)
 var out struct{Status string `json:"status"`; BidderID string `json:"bidder_id"`; Price int64 `json:"price_micro_cpm"`; Authorized bool `json:"delivery_authorized"`}
 if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||out.Status!="CANDIDATE"||out.BidderID!="trusted"||out.Price!=123456||out.Authorized{
 t.Fatalf("unexpected response %d %s",w.Code,w.Body.String())
 }
}
func TestRejectsInvalidIngress(t *testing.T){
 h:=handler(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){t.Error("invalid request reached DSP");return demand.Quote{},false,nil}))
 for _,tc:=range []struct{method,path,media,body string; code int}{
 {"GET","/v1/auction","application/json",valid,405},
 {"POST","/unknown","application/json",valid,404},
 {"POST","/v1/auction","text/plain",valid,415},
 {"POST","/v1/auction","application/json",valid+"{}",400},
 {"POST","/v1/auction","application/json",strings.Replace(valid,`"floor":0.1`,`"floor":0.1,"floor":0`,1),400},
 {"POST","/v1/auction","application/json",strings.Replace(valid,`"floor":0.1`,`"floor":null`,1),400},
 {"POST","/v1/auction","application/json",strings.Replace(valid,`"floor":0.1`,`"floor":0.0000001`,1),400},
 {"POST","/v1/auction","application/json",strings.Replace(valid,`"USD"`,`"usd"`,1),400},
 {"POST","/v1/auction","application/json",strings.Replace(valid,`"a"`,`""`,1),400},
 {"POST","/v1/auction","application/json",valid+strings.Repeat(" ",MaxRequestBytes),413},
 }{
 w:=send(h,tc.method,tc.path,tc.media,tc.body)
 if w.Code!=tc.code{t.Errorf("want %d got %d: %s",tc.code,w.Code,w.Body.String())}
 }
}
func TestNoFill(t *testing.T){
 h:=handler(t,stub(func(context.Context,demand.Request)(demand.Quote,bool,error){return demand.Quote{},false,nil}))
 w:=send(h,"POST","/v1/auction","application/json",valid)
 if w.Code!=200||!strings.Contains(w.Body.String(),`"status":"NO_FILL"`)||!strings.Contains(w.Body.String(),`"delivery_authorized":false`){t.Fatalf("%d %s",w.Code,w.Body.String())}
}
func TestAdmissionRejectsOverloadAndRecovers(t *testing.T){
 entered:=make(chan struct{},2)
 release:=make(chan struct{})
 h:=handler(t,stub(func(ctx context.Context,_ demand.Request)(demand.Quote,bool,error){
 entered<-struct{}{}
 select{case <-release:case <-ctx.Done():}
 return demand.Quote{},false,nil
 }))
 defer close(release)
 done:=make(chan *httptest.ResponseRecorder,1)
 go func(){done<-send(h,"POST","/v1/auction","application/json",valid)}()
 select{case <-entered:case <-time.After(time.Second):t.Fatal("first request did not enter")}
 w:=send(h,"POST","/v1/auction","application/json",valid)
 if w.Code!=503{t.Fatalf("want 503 got %d",w.Code)}
 select{case w:=<-done:if w.Code!=200{t.Fatalf("first request %d",w.Code)};case <-time.After(3*time.Second):t.Fatal("first request stuck")}
 w=send(h,"POST","/v1/auction","application/json",valid)
 if w.Code!=200{t.Fatalf("slot not recovered: %d",w.Code)}
}
func TestInvalidConfig(t *testing.T){
 if _,err:=New(nil,1);err==nil{t.Fatal("nil engine accepted")}
}
