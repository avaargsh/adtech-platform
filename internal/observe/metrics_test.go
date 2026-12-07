package observe

import (
 "database/sql"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync"
 "testing"
)

func TestFixedLabelsAndHTTPResults(t *testing.T){
 m:=New(Pools{})
 h:=m.Wrap(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.URL.Path=="/v1/auction"{w.WriteHeader(200);w.WriteHeader(503);return}
  http.Error(w,"secret-event-id",401)
 }))
 for _,path:=range []string{"/v1/auction","/v1/impressions","/unknown/secret-tenant","/v1/auction?tenant=secret-tenant"}{
  h.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest("POST",path,nil))
 }
 w:=httptest.NewRecorder()
 m.ServeHTTP(w,httptest.NewRequest("GET","/metrics",nil))
 body:=w.Body.String()
 for _,want:=range []string{
  `adtech_http_requests_total{route="auction",outcome="2xx"} 2`,
  `adtech_http_requests_total{route="impression",outcome="4xx"} 1`,
  `adtech_http_request_duration_seconds_bucket{route="auction",le="+Inf"} 2`,
  `adtech_http_request_duration_seconds_count{route="auction"} 2`,
  `adtech_http_in_flight{route="auction"} 0`,
 }{if !strings.Contains(body,want){t.Fatalf("missing %s",want)}}
 if strings.Contains(body,"secret")||strings.Contains(body,"unknown"){t.Fatal("unbounded request data in metrics")}
 if w.Code!=200||!strings.Contains(w.Header().Get("Content-Type"),"version=0.0.4"){t.Fatal("invalid exposition")}
 w=httptest.NewRecorder();m.ServeHTTP(w,httptest.NewRequest("POST","/metrics",nil));if w.Code!=405{t.Fatal(w.Code)}
}

func TestConcurrentObservationsAndPoolStats(t *testing.T){
 db:=&sql.DB{}
 m:=New(Pools{Trader:db})
 h:=m.Wrap(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){_,_=w.Write([]byte("ok"))}))
 var wg sync.WaitGroup
 for i:=0;i<50;i++{wg.Add(1);go func(){defer wg.Done();h.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest("POST","/v1/auction",nil));m.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest("GET","/metrics",nil))}()}
 wg.Wait()
 w:=httptest.NewRecorder();m.ServeHTTP(w,httptest.NewRequest("GET","/metrics",nil))
 if !strings.Contains(w.Body.String(),`adtech_http_requests_total{route="auction",outcome="2xx"} 50`)||!strings.Contains(w.Body.String(),`adtech_db_open_connections{pool="trader"} 0`){t.Fatal(w.Body.String())}
}

func TestPanicIsNotReportedAsSuccess(t *testing.T){
 m:=New(Pools{})
 h:=m.Wrap(http.HandlerFunc(func(http.ResponseWriter,*http.Request){panic("synthetic panic")}))
 func(){defer func(){if recover()==nil{t.Error("panic swallowed")}}();h.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest("POST","/v1/auction",nil))}()
 w:=httptest.NewRecorder();m.ServeHTTP(w,httptest.NewRequest("GET","/metrics",nil))
 if !strings.Contains(w.Body.String(),`adtech_http_requests_total{route="auction",outcome="aborted"} 1`)||!strings.Contains(w.Body.String(),`adtech_http_in_flight{route="auction"} 0`){t.Fatal(w.Body.String())}
}
