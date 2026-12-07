package reclaim

import (
 "fmt"
 "net/http"
 "sync"
 "time"
)

// Metrics records observed process-local outcomes, never authoritative money.
// A failed or canceled sweep can contain committed work; released outcomes
// include exact replay and must not be treated as unique fund releases.
type Metrics struct{
 mu sync.Mutex
 sweeps [2]uint64
 candidates [4]uint64
 buckets [7]uint64
 duration float64
 lastSuccess,lastCompleted int64
}
var sweepBounds=[7]float64{0.01,0.1,0.5,1,2,5,30}
func NewMetrics()*Metrics{return &Metrics{}}
func(m *Metrics)Observe(s Summary,err error,elapsed time.Duration,completed time.Time){
 m.mu.Lock();defer m.mu.Unlock()
 if err==nil{m.sweeps[0]++;m.lastSuccess=completed.Unix()}else{m.sweeps[1]++}
 m.lastCompleted=completed.Unix()
 for i,n:=range []int{s.Listed,s.Released,s.Skipped,s.Failed}{if n>0{m.candidates[i]+=uint64(n)}}
 seconds:=elapsed.Seconds();if seconds<0{seconds=0}
 m.duration+=seconds
 for i,b:=range sweepBounds{if seconds<=b{m.buckets[i]++}}
}
func(m *Metrics)ServeHTTP(w http.ResponseWriter,r *http.Request){
 if r.URL.Path!="/metrics"||r.URL.RawQuery!=""{http.NotFound(w,r);return}
 if r.Method!=http.MethodGet{w.Header().Set("Allow","GET");http.Error(w,"method not allowed",405);return}
 m.mu.Lock()
 sweeps,candidates,buckets,duration,lastSuccess,lastCompleted:=m.sweeps,m.candidates,m.buckets,m.duration,m.lastSuccess,m.lastCompleted
 m.mu.Unlock()
 w.Header().Set("Content-Type","text/plain; version=0.0.4; charset=utf-8")
 w.Header().Set("Cache-Control","no-store")
 fmt.Fprintln(w,"# HELP adtech_reclaim_sweeps_total Observed completed sweep attempts by outcome.")
 fmt.Fprintln(w,"# TYPE adtech_reclaim_sweeps_total counter")
 for i,v:=range []string{"success","incomplete"}{fmt.Fprintf(w,"adtech_reclaim_sweeps_total{outcome=%q} %d\n",v,sweeps[i])}
 fmt.Fprintln(w,"# HELP adtech_reclaim_candidates_total Observed candidate outcomes including repeated releases.")
 fmt.Fprintln(w,"# TYPE adtech_reclaim_candidates_total counter")
 for i,v:=range []string{"listed","released","skipped","failed"}{fmt.Fprintf(w,"adtech_reclaim_candidates_total{outcome=%q} %d\n",v,candidates[i])}
 fmt.Fprintln(w,"# HELP adtech_reclaim_sweep_duration_seconds Elapsed time of completed sweep attempts.")
 fmt.Fprintln(w,"# TYPE adtech_reclaim_sweep_duration_seconds histogram")
 for i,b:=range sweepBounds{fmt.Fprintf(w,"adtech_reclaim_sweep_duration_seconds_bucket{le=\"%g\"} %d\n",b,buckets[i])}
 count:=sweeps[0]+sweeps[1]
 fmt.Fprintf(w,"adtech_reclaim_sweep_duration_seconds_bucket{le=\"+Inf\"} %d\n",count)
 fmt.Fprintf(w,"adtech_reclaim_sweep_duration_seconds_count %d\n",count)
 fmt.Fprintf(w,"adtech_reclaim_sweep_duration_seconds_sum %.9f\n",duration)
 fmt.Fprintln(w,"# HELP adtech_reclaim_last_success_timestamp_seconds Last complete successful sweep, zero before first success.")
 fmt.Fprintln(w,"# TYPE adtech_reclaim_last_success_timestamp_seconds gauge")
 fmt.Fprintf(w,"adtech_reclaim_last_success_timestamp_seconds %d\n",lastSuccess)
 fmt.Fprintln(w,"# HELP adtech_reclaim_last_completed_timestamp_seconds Last completed attempt, zero before first attempt.")
 fmt.Fprintln(w,"# TYPE adtech_reclaim_last_completed_timestamp_seconds gauge")
 fmt.Fprintf(w,"adtech_reclaim_last_completed_timestamp_seconds %d\n",lastCompleted)
}
