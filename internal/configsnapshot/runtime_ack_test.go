package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "os"
 "sync"
 "testing"
 "time"

 "github.com/lib/pq"
)

func TestPostgresRuntimeACK(t *testing.T) {
 if os.Getenv("ADTECH_RUNTIME_ACK_TEST")!="1"{t.Skip("disposable control DB required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(key string)*sql.DB{t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)};db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db}
 wd,pd,cd,admin:=open("ADTECH_PROJECTION_WRITER_DSN"),open("ADTECH_PROJECTION_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONTROLLER_DSN"),open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
 rwdb,awdb,ardb:=open("ADTECH_RUNTIME_WRITER_DSN"),open("ADTECH_ACK_WRITER_DSN"),open("ADTECH_ACK_READER_DSN")
 writer,_:=NewRegistryWriter(wd);publisher,_:=NewPublisher(pd);rw,_:=NewRuntimeRegistryWriter(rwdb)
 aw,err:=NewRuntimeACKWriter(awdb);if err!=nil{t.Fatal(err)}
 ar,err:=NewRuntimeACKReader(ardb);if err!=nil{t.Fatal(err)}
 original,d:=runtimeFixture(t)
 s,err:=Compile(Draft{TenantID:"runtime-ack-go",Routes:original.Routes()});if err!=nil{t.Fatal(err)}
 m,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 target:=RuntimeACKTarget{Tenant:s.TenantID(),Generation:1,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),WorkerID:"worker-a",Incarnation:"boot-1"}
 if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
 if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}
 request:=func(op string,g int64){t.Helper();if got,err:=publisher.Request(ctx,op,g,s);err!=nil||got!=g+1{t.Fatalf("request %d %v",got,err)}}
 code:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 count:=func(want int){t.Helper();var n int;if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_ack WHERE tenant_id=$1",target.Tenant).Scan(&n);err!=nil||n!=want{t.Fatalf("ACK count %d want %d: %v",n,want,err)}}
 exec:=func(db *sql.DB,q string,args ...any){t.Helper();if _,err:=db.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 absent:=func(a *RuntimeACKReader,tenant string,g int64){t.Helper();got,found,err:=a.Get(ctx,tenant,g,target.WorkerID,target.Incarnation);if err!=nil||found||!got.AcknowledgedAt.IsZero(){t.Fatalf("unexpected ACK %v %v",found,err)}}
 record:=func(a RuntimeACKTarget)error{_,err:=aw.Record(ctx,a);return err}
 request("one",0)
 absent(ar,target.Tenant,1)
 code(record(target),"23514");count(0)
 // Legacy raw binding plus confirmation is not a registered link.
 exec(cd,"SELECT adtech_config.bind_projection($1,1,$2,$3)",target.Tenant,target.SnapshotVersion,target.RuntimeVersion)
 exec(cd,"SELECT adtech_config.confirm_projection($1,1,$2,$3,$4)",target.Tenant,target.SnapshotVersion,target.RuntimeVersion,len(s.Routes()))
 code(record(target),"23514");count(0)
 exec(cd,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",target.Tenant,target.SnapshotVersion,target.RuntimeVersion)
 // Receipt must be scoped to the exact manifest, not just generation.
 wrong:=target;wrong.RuntimeVersion="runtime-"+contentVersion([]byte("wrong"))
 code(record(wrong),"23514")
 wrong=target;wrong.SnapshotVersion=contentVersion([]byte("wrong"))
 code(record(wrong),"23514");count(0)
 wrong=target;wrong.Incarnation=""
 if err:=record(wrong);err==nil{t.Fatal("invalid incarnation accepted")}
 // Roll back an actual ACK transaction: no receipt may escape.
 tx,err:=awdb.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer tx.Rollback()
 var at time.Time
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.record_runtime_ack($1,$2,$3,$4,$5,$6)",target.Tenant,target.Generation,target.SnapshotVersion,target.RuntimeVersion,target.WorkerID,target.Incarnation).Scan(&at);err!=nil{t.Fatal(err)}
 if err:=tx.Rollback();err!=nil{t.Fatal(err)};count(0)
 var wg sync.WaitGroup
 type result struct{receipt RuntimeACKReceipt;err error}
 results:=make(chan result,4)
 for i:=0;i<4;i++{wg.Add(1);go func(){defer wg.Done();v,e:=aw.Record(ctx,target);results<-result{v,e}}()}
 wg.Wait();close(results)
 var first time.Time
 for v:=range results{if v.err!=nil||v.receipt.Target!=target||v.receipt.AcknowledgedAt.IsZero(){t.Fatalf("ACK failed: %v",v.err)};if first.IsZero(){first=v.receipt.AcknowledgedAt};if !first.Equal(v.receipt.AcknowledgedAt){t.Fatal("retry changed timestamp")}}
 count(1)
 second:=target;second.Incarnation="boot-2";if err:=record(second);err!=nil{t.Fatal(err)}
 count(2)
 fresh,_:=NewRuntimeACKReader(open("ADTECH_ACK_READER_DSN"))
 got,found,err:=fresh.Get(ctx,target.Tenant,1,target.WorkerID,target.Incarnation);if err!=nil||!found||got.Target!=target||!got.AcknowledgedAt.Equal(first){t.Fatalf("historical ACK %v %v",found,err)}
 absent(fresh,"other-tenant",1)
 request("two",1)
 code(record(target),"40001")
 absent(fresh,target.Tenant,2)
 next:=target;next.Generation=2
 exec(cd,"SELECT adtech_config.bind_registered_projection($1,2,$2,$3)",target.Tenant,target.SnapshotVersion,target.RuntimeVersion)
 code(record(next),"23514");count(2)
 for _,p:=range []struct{db *sql.DB;q string;args []any}{
  {ardb,"SELECT adtech_config.record_runtime_ack($1,$2,$3,$4,$5,$6)",[]any{target.Tenant,1,target.SnapshotVersion,target.RuntimeVersion,target.WorkerID,target.Incarnation}},
  {awdb,"SELECT * FROM adtech_config.read_runtime_ack($1,$2,$3,$4)",[]any{target.Tenant,1,target.WorkerID,target.Incarnation}},
  {awdb,"SELECT adtech_config.request_publication($1,'forbidden',2,$2)",[]any{target.Tenant,target.SnapshotVersion}},
  {awdb,"SELECT adtech_config.confirm_projection($1,2,$2,$3,1)",[]any{target.Tenant,target.SnapshotVersion,target.RuntimeVersion}},
  {awdb,"DELETE FROM adtech_config.runtime_ack",nil},
  {ardb,"SELECT * FROM adtech_config.runtime_ack",nil},
 }{_,err:=p.db.ExecContext(ctx,p.q,p.args...);code(err,"42501")}
 _,err=admin.ExecContext(ctx,"DELETE FROM adtech_config.runtime_ack WHERE tenant_id=$1",target.Tenant);code(err,"23514");count(2)
 // Observe real lock contention in both directions, not just goroutine
 // overlap. All sessions use the restricted publisher/ACK writer roles.
 const publishSQL="SELECT adtech_config.request_publication($1,$2,$3,$4)"
 const ackSQL="SELECT adtech_config.record_runtime_ack($1,$2,$3,$4,$5,$6)"
 race:=func(heldDB,waitDB *sql.DB,heldSQL,waitSQL string,heldArgs,waitArgs []any,commit bool,wantCode string){
  t.Helper()
  blocker,err:=heldDB.Conn(ctx);if err!=nil{t.Fatal(err)};defer blocker.Close()
  contender,err:=waitDB.Conn(ctx);if err!=nil{t.Fatal(err)};defer contender.Close()
  var blockerPID,contenderPID int
  if err:=blocker.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&blockerPID);err!=nil{t.Fatal(err)}
  if err:=contender.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&contenderPID);err!=nil{t.Fatal(err)}
  if blockerPID==contenderPID{t.Fatal("expected independent sessions")}
  tx,err:=blocker.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{t.Fatal(err)};defer tx.Rollback()
  if _,err:=tx.ExecContext(ctx,heldSQL,heldArgs...);err!=nil{t.Fatal(err)}
  waitCtx,stop:=context.WithCancel(ctx);defer stop()
  done:=make(chan error,1)
  go func(){_,err:=contender.ExecContext(waitCtx,waitSQL,waitArgs...);done<-err}()
  observed:=false
  deadline:=time.Now().Add(5*time.Second)
  for time.Now().Before(deadline){
   select{case err:=<-done:t.Fatalf("contender completed before observed lock: %v",err);default:}
   if err:=admin.QueryRowContext(ctx,"SELECT $1::integer = ANY(pg_blocking_pids($2::integer))",blockerPID,contenderPID).Scan(&observed);err!=nil{t.Fatal(err)}
   if observed{break}
   select{case <-ctx.Done():t.Fatal(ctx.Err());case <-time.After(20*time.Millisecond):}
  }
  if !observed{t.Fatal("no observed ACK/publication lock overlap")}
  if commit{if err:=tx.Commit();err!=nil{t.Fatal(err)}}else if err:=tx.Rollback();err!=nil{t.Fatal(err)}
  select{case err:=<-done:if wantCode!=""{code(err,wantCode)}else if err!=nil{t.Fatal(err)};case <-ctx.Done():t.Fatal(ctx.Err())}
 }
 pubArgs:=func(op string,g int64)[]any{return []any{target.Tenant,op,g,target.SnapshotVersion}}
 ackArgs:=func(g int64,incarnation string)[]any{return []any{target.Tenant,g,target.SnapshotVersion,target.RuntimeVersion,target.WorkerID,incarnation}}
 bindConfirm:=func(g int64){t.Helper();exec(cd,"SELECT adtech_config.bind_registered_projection($1,$2,$3,$4)",target.Tenant,g,target.SnapshotVersion,target.RuntimeVersion);exec(cd,"SELECT adtech_config.confirm_projection($1,$2,$3,$4,$5)",target.Tenant,g,target.SnapshotVersion,target.RuntimeVersion,len(s.Routes()))}
 bindConfirm(2)
 race(pd,awdb,publishSQL,ackSQL,pubArgs("rolled-back-publish",2),ackArgs(2,"after-rollback"),false,"")
 count(3)
 race(pd,awdb,publishSQL,ackSQL,pubArgs("publish-three",2),ackArgs(2,"stale-after-commit"),true,"40001")
 count(3)
 bindConfirm(3)
 race(awdb,pd,ackSQL,publishSQL,ackArgs(3,"rolled-back-ack"),pubArgs("publish-four",3),false,"")
 count(3)
 bindConfirm(4)
 race(awdb,pd,ackSQL,publishSQL,ackArgs(4,"committed-ack"),pubArgs("publish-five",4),true,"")
 count(4)
 got,found,err=fresh.Get(ctx,target.Tenant,4,target.WorkerID,"committed-ack")
 if err!=nil||!found||got.Target.Generation!=4{t.Fatalf("committed historical ACK: %v %v",found,err)}
 t.Log("PASS: exact immutable worker ACK, explicit link and confirmation, rollback, concurrent retry, historical restore, stale rejection, role boundaries and observed bidirectional publication contention")
}
