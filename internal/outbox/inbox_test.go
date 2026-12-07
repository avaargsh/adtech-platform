package outbox

import (
 "context"
 "database/sql"
 "errors"
 "os"
 "testing"
 "time"
)

type lostAckStore struct{*Postgres}
func(s lostAckStore) Ack(context.Context,Event)(bool,error){return false,errors.New("injected loss before source ACK")}

func TestPostgresInboxRecovery(t *testing.T){
 sourceDSN,inboxDSN,adminDSN:=os.Getenv("ADTECH_OUTBOX_DSN"),os.Getenv("ADTECH_INBOX_DSN"),os.Getenv("ADTECH_OUTBOX_ADMIN_DSN")
 if inboxDSN==""{t.Skip("explicit downstream database integration environment required")}
 if sourceDSN==""||adminDSN==""{t.Fatal("source and observer DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 source,admin,downstream:=open(sourceDSN),open(adminDSN),open(inboxDSN)
 store,err:=NewPostgres(source);if err!=nil{t.Fatal(err)}
 sink,err:=NewInboxPublisher(downstream);if err!=nil{t.Fatal(err)}
 const tenant="policy-process-post-lease"
 w,err:=NewWorker(lostAckStore{store},sink,tenant,1,8,0,2*time.Second);if err!=nil{t.Fatal(err)}
 got,err:=w.Run(ctx)
 if err==nil||got.Claimed!=1||got.Acked!=0{t.Fatalf("missing injected ACK loss: %+v %v",got,err)}
 var count int
 var accepted time.Time
 // Read via the separate downstream receipt API, not the source journal.
 if err:=downstream.QueryRowContext(ctx,"SELECT count(*),min(accepted_at) FROM adtech_inbox.ledger_receipt WHERE tenant_id=$1 AND event_id='e'",tenant).Scan(&count,&accepted);err!=nil||count!=1{t.Fatalf("durable receipt %d %v",count,err)}
 var live bool
 if err:=admin.QueryRowContext(ctx,"SELECT acked_at IS NULL AND attempts=1 FROM adtech_budget.billing_outbox WHERE tenant_id=$1 AND event_id='e'",tenant).Scan(&live);err!=nil||!live{t.Fatalf("source not pending %v %v",live,err)}
 for {
  var expired bool
  if err:=admin.QueryRowContext(ctx,"SELECT lease_until<=clock_timestamp() FROM adtech_budget.billing_outbox WHERE tenant_id=$1 AND event_id='e'",tenant).Scan(&expired);err!=nil{t.Fatal(err)}
  if expired{break}
  select{case <-ctx.Done():t.Fatal(ctx.Err());case <-time.After(100*time.Millisecond):}
 }
 // Reopen both pools to prove replay uses durable state, not process memory.
 if err:=source.Close();err!=nil{t.Fatal(err)}
 if err:=downstream.Close();err!=nil{t.Fatal(err)}
 store,err=NewPostgres(open(sourceDSN));if err!=nil{t.Fatal(err)}
 downstream=open(inboxDSN)
 sink,err=NewInboxPublisher(downstream);if err!=nil{t.Fatal(err)}
 w,err=NewWorker(store,sink,tenant,1,8,0,2*time.Second);if err!=nil{t.Fatal(err)}
 if got,err=w.Run(ctx);err!=nil||got.Claimed!=1||got.Acked!=1{t.Fatalf("recover: %+v %v",got,err)}
 var replayed time.Time
 if err:=downstream.QueryRowContext(ctx,"SELECT count(*),min(accepted_at) FROM adtech_inbox.ledger_receipt WHERE tenant_id=$1 AND event_id='e'",tenant).Scan(&count,&replayed);err!=nil||count!=1||!replayed.Equal(accepted){t.Fatalf("receipt changed: %d %v %v",count,replayed,err)}
 if err:=admin.QueryRowContext(ctx,"SELECT acked_at IS NOT NULL AND attempts=2 FROM adtech_budget.billing_outbox WHERE tenant_id=$1 AND event_id='e'",tenant).Scan(&live);err!=nil||!live{t.Fatalf("source not acked %v %v",live,err)}
 if _,err:=downstream.ExecContext(ctx,"SELECT adtech_inbox.accept_ledger_posted($1,'e',jsonb_set(payload,'{publisher_id}',to_jsonb('conflict'::text))) FROM adtech_inbox.ledger_receipt WHERE tenant_id=$1",tenant);err==nil{t.Fatal("changed payload accepted")}
 if _,err:=downstream.ExecContext(ctx,"DELETE FROM adtech_inbox.ledger_receipt WHERE tenant_id=$1",tenant);err==nil{t.Fatal("consumer direct deletion allowed")}
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&count);err!=nil||count!=0{t.Fatalf("drift %d %v",count,err)}
}
