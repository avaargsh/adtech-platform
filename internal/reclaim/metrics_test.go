package reclaim

import (
 "errors"
 "net/http/httptest"
 "strings"
 "sync"
 "testing"
 "time"
)

func TestSweepMetrics(t *testing.T){
 m:=NewMetrics()
 m.Observe(Summary{Listed:3,Released:1,Skipped:1,Failed:1},errors.New("database secret"),time.Second,time.Unix(100,0))
 m.Observe(Summary{Listed:2,Released:2},nil,2*time.Second,time.Unix(200,0))
 m.Observe(Summary{},errors.New("unknown outcome"),time.Second,time.Unix(300,0))
 w:=httptest.NewRecorder()
 m.ServeHTTP(w,httptest.NewRequest("GET","/metrics",nil))
 for _,want:=range []string{
  `adtech_reclaim_sweeps_total{outcome="success"} 1`,
  `adtech_reclaim_sweeps_total{outcome="incomplete"} 2`,
  `adtech_reclaim_candidates_total{outcome="listed"} 5`,
  `adtech_reclaim_candidates_total{outcome="released"} 3`,
  `adtech_reclaim_candidates_total{outcome="failed"} 1`,
  `adtech_reclaim_last_success_timestamp_seconds 200`,
  `adtech_reclaim_last_completed_timestamp_seconds 300`,
  `adtech_reclaim_sweep_duration_seconds_count 3`,
 }{if !strings.Contains(w.Body.String(),want){t.Fatalf("missing %s",want)}}
 if strings.Contains(w.Body.String(),"database secret"){t.Fatal("error detail leaked")}
 w=httptest.NewRecorder();m.ServeHTTP(w,httptest.NewRequest("POST","/metrics",nil));if w.Code!=405{t.Fatal(w.Code)}
}
func TestMetricsConcurrent(t *testing.T){
 m:=NewMetrics()
 var wg sync.WaitGroup
 for i:=0;i<50;i++{wg.Add(1);go func(){defer wg.Done();m.Observe(Summary{},nil,time.Millisecond,time.Now());m.ServeHTTP(httptest.NewRecorder(),httptest.NewRequest("GET","/metrics",nil))}()}
 wg.Wait()
 w:=httptest.NewRecorder();m.ServeHTTP(w,httptest.NewRequest("GET","/metrics",nil))
 if !strings.Contains(w.Body.String(),`adtech_reclaim_sweeps_total{outcome="success"} 50`){t.Fatal(w.Body.String())}
}
