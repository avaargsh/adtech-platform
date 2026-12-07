// adtech-reclaimer periodically reconciles expired synthetic reservations.
package main

import (
 "context"
 "database/sql"
 "errors"
 "flag"
 "log"
 "net"
 "os"
 "os/signal"
 "syscall"
 "time"

 "github.com/avaargsh/adtech-platform/internal/demo"
 "github.com/avaargsh/adtech-platform/internal/reclaim"
 _ "github.com/lib/pq"
)

func main(){if err:=run();err!=nil{log.Fatal(err)}}
func run()(runErr error){
 tenant:=flag.String("tenant","","trusted maintenance tenant")
 batch:=flag.Int("batch",32,"maximum candidates per pass (1-100)")
 interval:=flag.Duration("interval",5*time.Second,"delay between passes")
 once:=flag.Bool("once",false,"run one pass then exit")
 metricsListen:=flag.String("metrics-listen","","optional literal loopback metrics address; disabled by default")
 flag.Parse()
 if *interval<time.Second||*interval>time.Hour{return errors.New("invalid sweep interval")}
 dsn:=os.Getenv("ADTECH_RECLAIMER_DSN")
 if dsn==""{return errors.New("reclaimer DSN required")}
 db,err:=sql.Open("postgres",dsn)
 if err!=nil{return errors.New("invalid reclaimer database configuration")}
 defer db.Close()
 db.SetMaxOpenConns(2);db.SetMaxIdleConns(1)
 s,err:=reclaim.NewPostgres(db);if err!=nil{return err}
 w,err:=reclaim.NewWorker(s,*tenant,*batch,2*time.Second);if err!=nil{return err}
 ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM);defer stop()
 metrics:=reclaim.NewMetrics()
 if *metricsListen!=""{
  if err:=demo.ValidateListen(*metricsListen);err!=nil{return err}
  l,err:=net.Listen("tcp",*metricsListen);if err!=nil{return err}
  done:=make(chan error,1)
  go func(){done<-demo.Serve(ctx,l,metrics);stop()}()
  defer func(){stop();if err:=<-done;err!=nil{runErr=errors.Join(runErr,errors.New("private metrics server failed"))}}()
  log.Printf("private reclaim metrics listening on %s",l.Addr())
 }
 for{
  started:=time.Now()
  result,err:=w.Sweep(ctx)
  metrics.Observe(result,err,time.Since(started),time.Now())
  log.Printf("sweep listed=%d released_outcomes=%d skipped=%d failed=%d success=%t",result.Listed,result.Released,result.Skipped,result.Failed,err==nil)
  if ctx.Err()!=nil{return nil}
  if *once{if err!=nil{return errors.New("reclaim sweep incomplete")};return nil}
  timer:=time.NewTimer(*interval)
  select{case <-ctx.Done():timer.Stop();return nil;case <-timer.C:}
 }
}
