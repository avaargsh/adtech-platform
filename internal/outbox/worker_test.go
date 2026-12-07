package outbox

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "os"
 "testing"
 "time"

 _ "github.com/lib/pq"
)

type publisherFunc func(context.Context, Event) error
func (f publisherFunc) Publish(ctx context.Context, e Event) error { return f(ctx,e) }

func TestPostgresPublisherRetry(t *testing.T) {
 dsn,adminDSN:=os.Getenv("ADTECH_OUTBOX_DSN"),os.Getenv("ADTECH_OUTBOX_ADMIN_DSN")
 if dsn==""&&adminDSN=="" { t.Skip("explicit PostgreSQL integration environment required") }
 if dsn==""||adminDSN=="" { t.Fatal("both DSNs required") }
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};defer db.Close()
 admin,err:=sql.Open("postgres",adminDSN);if err!=nil{t.Fatal(err)};defer admin.Close()
 store,err:=NewPostgres(db);if err!=nil{t.Fatal(err)}
 var first Event
 calls:=0
 pub:=publisherFunc(func(ctx context.Context,e Event)error{
  calls++
  var payload map[string]any
  if err:=json.Unmarshal(e.Payload,&payload);err!=nil{return err}
  if e.TenantID!="signed-ingress"||e.EventID!="e"||payload["amount_nano"]!="101"||payload["fee_nano"]!="15"||payload["publisher_nano"]!="86"{return errors.New("wrong event")}
  if calls==1{first=e;return errors.New("synthetic publish failure")}
  if e.Token==first.Token||string(e.Payload)!=string(first.Payload)||e.Attempt!=2{return errors.New("retry changed identity or did not fence")}
  return nil
 })
 w,err:=NewWorker(store,pub,"signed-ingress",1,30,0,2*time.Second);if err!=nil{t.Fatal(err)}
 if got,err:=w.Run(ctx);err==nil||got.Claimed!=1||got.Retried!=1||got.Acked!=0{t.Fatalf("failed publish: %+v %v",got,err)}
 if got,err:=w.Run(ctx);err!=nil||got.Claimed!=1||got.Acked!=1||got.Retried!=0{t.Fatalf("retry: %+v %v",got,err)}
 if got,err:=w.Run(ctx);err!=nil||got.Claimed!=0||calls!=2{t.Fatalf("acked replay: %+v %v calls=%d",got,err,calls)}
 var count int
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.billing_outbox WHERE tenant_id='signed-ingress' AND event_id='e' AND acked_at IS NOT NULL AND attempts=2").Scan(&count);err!=nil||count!=1{t.Fatalf("terminal count %d %v",count,err)}
 var balance string
 if err:=admin.QueryRowContext(ctx,"SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='signed-ingress'").Scan(&balance);err!=nil||balance!="0:101"{t.Fatalf("balance %q %v",balance,err)}
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&count);err!=nil||count!=0{t.Fatalf("drift %d %v",count,err)}
}

func TestWorkerConfiguration(t *testing.T){
 if _,err:=NewPostgres(nil);err==nil{t.Fatal("nil DB accepted")}
 db,err:=sql.Open("postgres","postgres://unused:unused@127.0.0.1:1/unused?sslmode=disable");if err!=nil{t.Fatal(err)};defer db.Close()
 store,err:=NewPostgres(db);if err!=nil{t.Fatal(err)}
 pub:=publisherFunc(func(context.Context,Event)error{return nil})
 if _,err:=NewWorker(store,pub,"t",1,1,0,2*time.Second);err==nil{t.Fatal("lease shorter than bounded operations accepted")}
 if _,err:=NewWorker(store,pub,"t",101,30,0,time.Second);err==nil{t.Fatal("unbounded work accepted")}
 if _,err:=NewWorker(store,nil,"t",1,30,0,time.Second);err==nil{t.Fatal("nil publisher accepted")}
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 w,err:=NewWorker(store,pub,"t",1,30,0,time.Second);if err!=nil{t.Fatal(err)}
 if got,err:=w.Run(ctx);err==nil||got.Claimed!=0{t.Fatalf("canceled pass: %+v %v",got,err)}
}
