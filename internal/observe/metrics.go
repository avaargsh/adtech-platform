// Package observe provides process-local, fixed-cardinality Prometheus metrics.
// No request identity, signature, body or database credentials enter labels.
package observe

import (
 "database/sql"
 "fmt"
 "net/http"
 "sync"
 "time"
)

type Pools struct { Trader,Delivery,Billing *sql.DB }

var routes=[2]string{"auction","impression"}
var outcomes=[5]string{"2xx","4xx","5xx","other","aborted"}
var bounds=[8]float64{0.005,0.01,0.025,0.05,0.1,0.25,1,5}
type stats struct {
 requests [5]uint64
 buckets [8]uint64
 count uint64
 sum float64
 inflight int64
}
type Metrics struct {
 mu sync.Mutex
 values [2]stats
 pools Pools
}
func New(p Pools)*Metrics{return &Metrics{pools:p}}

type statusWriter struct{http.ResponseWriter;status int}
func(w *statusWriter)WriteHeader(code int){
 if w.status!=0{return}
 w.ResponseWriter.WriteHeader(code)
 if code>=200{w.status=code}
}
func(w *statusWriter)Write(b []byte)(int,error){
 if w.status==0{w.WriteHeader(http.StatusOK)}
 return w.ResponseWriter.Write(b)
}
func category(code int)int{
 switch{
 case code>=200&&code<300:return 0
 case code>=400&&code<500:return 1
 case code>=500&&code<600:return 2
 default:return 3
 }
}

// Wrap instruments only the two fixed private business routes. It is intended
// for these non-streaming handlers; it does not proxy optional writer APIs.
func(m *Metrics)Wrap(next http.Handler)http.Handler{
 return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  var i int
  switch r.URL.Path{case "/v1/auction":i=0;case "/v1/impressions":i=1;default:next.ServeHTTP(w,r);return}
  start:=time.Now()
  m.mu.Lock();m.values[i].inflight++;m.mu.Unlock()
  sw:=&statusWriter{ResponseWriter:w}
  finished:=false
  defer func(){
   elapsed:=time.Since(start).Seconds()
   outcome:=4
   if finished{
    code:=sw.status;if code==0{code=200}
    outcome=category(code)
   }
   m.mu.Lock()
   s:=&m.values[i]
   s.inflight--;s.requests[outcome]++;s.count++;s.sum+=elapsed
   for j,b:=range bounds{if elapsed<=b{s.buckets[j]++}}
   m.mu.Unlock()
  }()
  next.ServeHTTP(sw,r)
  finished=true
 })
}

func(m *Metrics)ServeHTTP(w http.ResponseWriter,r *http.Request){
 if r.URL.Path!="/metrics"||r.URL.RawQuery!=""{http.NotFound(w,r);return}
 if r.Method!=http.MethodGet{w.Header().Set("Allow","GET");http.Error(w,"method not allowed",405);return}
 // One coherent HTTP snapshot; never hold the lock while writing a response.
 m.mu.Lock();v:=m.values;m.mu.Unlock()
 w.Header().Set("Content-Type","text/plain; version=0.0.4; charset=utf-8")
 w.Header().Set("Cache-Control","no-store")
 fmt.Fprintln(w,"# HELP adtech_http_requests_total Observed completed or aborted handler calls.")
 fmt.Fprintln(w,"# TYPE adtech_http_requests_total counter")
 for i,route:=range routes{for j,outcome:=range outcomes{
  fmt.Fprintf(w,"adtech_http_requests_total{route=%q,outcome=%q} %d\n",route,outcome,v[i].requests[j])
 }}
 fmt.Fprintln(w,"# HELP adtech_http_in_flight Business handlers currently executing.")
 fmt.Fprintln(w,"# TYPE adtech_http_in_flight gauge")
 for i,route:=range routes{fmt.Fprintf(w,"adtech_http_in_flight{route=%q} %d\n",route,v[i].inflight)}
 fmt.Fprintln(w,"# HELP adtech_http_request_duration_seconds Handler elapsed time including aborted calls.")
 fmt.Fprintln(w,"# TYPE adtech_http_request_duration_seconds histogram")
 for i,route:=range routes{
  for j,b:=range bounds{fmt.Fprintf(w,"adtech_http_request_duration_seconds_bucket{route=%q,le=\"%g\"} %d\n",route,b,v[i].buckets[j])}
  fmt.Fprintf(w,"adtech_http_request_duration_seconds_bucket{route=%q,le=\"+Inf\"} %d\n",route,v[i].count)
  fmt.Fprintf(w,"adtech_http_request_duration_seconds_sum{route=%q} %.9f\n",route,v[i].sum)
  fmt.Fprintf(w,"adtech_http_request_duration_seconds_count{route=%q} %d\n",route,v[i].count)
 }
 pools:=[]struct{name string;db *sql.DB}{{"trader",m.pools.Trader},{"delivery",m.pools.Delivery},{"billing",m.pools.Billing}}
 for _,metric:=range []struct{name,help,kind string;value func(sql.DBStats)float64}{
  {"open_connections","Current established database connections.","gauge",func(s sql.DBStats)float64{return float64(s.OpenConnections)}},
  {"in_use_connections","Database connections currently in use.","gauge",func(s sql.DBStats)float64{return float64(s.InUse)}},
  {"idle_connections","Idle database connections.","gauge",func(s sql.DBStats)float64{return float64(s.Idle)}},
  {"connection_waits_total","Cumulative waits for a database connection.","counter",func(s sql.DBStats)float64{return float64(s.WaitCount)}},
  {"connection_wait_seconds_total","Cumulative time waiting for a database connection.","counter",func(s sql.DBStats)float64{return s.WaitDuration.Seconds()}},
 }{
  name:="adtech_db_"+metric.name
  fmt.Fprintf(w,"# HELP %s %s\n# TYPE %s %s\n",name,metric.help,name,metric.kind)
  for _,p:=range pools{if p.db!=nil{fmt.Fprintf(w,"%s{pool=%q} %g\n",name,p.name,metric.value(p.db.Stats()))}}
 }
}
