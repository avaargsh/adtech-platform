// adtech-publisher delivers source outbox events to the reference durable inbox.
package main

import (
 "context"
 "database/sql"
 "errors"
 "flag"
 "log"
 "os"
 "os/signal"
 "syscall"
 "time"

 "github.com/avaargsh/adtech-platform/internal/outbox"
 _ "github.com/lib/pq"
)

func main(){if err:=run();err!=nil{log.Fatal(err)}}
func run()error{
 tenant:=flag.String("tenant","","trusted source tenant")
 batch:=flag.Int("batch",32,"maximum events per pass (1-100)")
 lease:=flag.Int("lease",30,"lease seconds (1-300)")
 delay:=flag.Int("retry-delay",5,"retry delay seconds (0-3600)")
 timeout:=flag.Duration("timeout",2*time.Second,"per-operation timeout")
 interval:=flag.Duration("interval",5*time.Second,"delay between passes")
 once:=flag.Bool("once",false,"run one pass then exit")
 flag.Parse()
 if *interval<time.Second||*interval>time.Hour{return errors.New("invalid publisher interval")}
 sourceDSN,inboxDSN:=os.Getenv("ADTECH_OUTBOX_DSN"),os.Getenv("ADTECH_INBOX_DSN")
 if sourceDSN==""||inboxDSN==""||sourceDSN==inboxDSN{return errors.New("distinct source and inbox DSNs required")}
 source,err:=sql.Open("postgres",sourceDSN);if err!=nil{return errors.New("invalid source database configuration")};defer source.Close()
 inbox,err:=sql.Open("postgres",inboxDSN);if err!=nil{return errors.New("invalid inbox database configuration")};defer inbox.Close()
 for _,db:=range []*sql.DB{source,inbox}{db.SetMaxOpenConns(2);db.SetMaxIdleConns(1);db.SetConnMaxLifetime(5*time.Minute)}
 s,err:=outbox.NewPostgres(source);if err!=nil{return err}
 p,err:=outbox.NewInboxPublisher(inbox);if err!=nil{return err}
 w,err:=outbox.NewWorker(s,p,*tenant,*batch,*lease,*delay,*timeout);if err!=nil{return err}
 ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM);defer stop()
 for{
  result,err:=w.Run(ctx)
  log.Printf("publish claimed=%d acked=%d retried=%d success=%t",result.Claimed,result.Acked,result.Retried,err==nil)
  if ctx.Err()!=nil{return nil}
  if *once{if err!=nil{return errors.New("publisher pass incomplete")};return nil}
  timer:=time.NewTimer(*interval)
  select{case <-ctx.Done():timer.Stop();return nil;case <-timer.C:}
 }
}
