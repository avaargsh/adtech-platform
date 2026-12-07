package demo

import (
 "context"
 "crypto/sha256"
 "encoding/hex"
 "database/sql"
 "errors"
 "os"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
 "github.com/lib/pq"
)

func TestPostgresRuntimePreparationACK(t *testing.T){
 if os.Getenv("ADTECH_RUNTIME_ACK_TEST")!="1"{t.Skip("explicit disposable runtime ACK integration required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(key string)*sql.DB{
  t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db
 }
 writerDB,readerDB,publisherDB,controllerDB,controlAdmin:=open("ADTECH_PROJECTION_WRITER_DSN"),open("ADTECH_PROJECTION_READER_DSN"),open("ADTECH_PROJECTION_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONTROLLER_DSN"),open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
 runtimeWriterDB,runtimeReaderDB,ackDB:=open("ADTECH_RUNTIME_WRITER_DSN"),open("ADTECH_RUNTIME_READER_DSN"),open("ADTECH_RUNTIME_ACK_DSN")
 writer,_:=configsnapshot.NewRegistryWriter(writerDB);reader,_:=configsnapshot.NewRegistryReader(readerDB);publisher,_:=configsnapshot.NewPublisher(publisherDB)
 rw,_:=configsnapshot.NewRuntimeRegistryWriter(runtimeWriterDB);rr,_:=configsnapshot.NewRuntimeRegistryReader(runtimeReaderDB)
 installer,_:=configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"));verifier,_:=configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
 reconciler,err:=configsnapshot.NewProjectionReconciler(controllerDB,reader,installer,verifier);if err!=nil{t.Fatal(err)}
 acker,err:=configsnapshot.NewRuntimePreparationAcker(ackDB);if err!=nil{t.Fatal(err)}
 trader,delivery,billing:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN"),open("ADTECH_POLICY_BILLING_DSN")
 sourceAdmin:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
 publisherDB.SetMaxOpenConns(1);ackDB.SetMaxOpenConns(1)
 const tenant="runtime-preparation-ack-go"
 s,d:=policyManifestFixture(t,tenant,"http://127.0.0.1:8080/bid")
 m,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 d.CredentialRevision="rev2"
 next,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
 for _,v:=range []*configsnapshot.RuntimeManifest{m,next}{if err:=rw.Put(ctx,v,s);err!=nil{t.Fatal(err)}}
 if _,err:=sourceAdmin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
 code:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 request:=func(op string,expected int64){t.Helper();if g,err:=publisher.Request(ctx,op,expected,s);err!=nil||g!=expected+1{t.Fatalf("request %d %v",g,err)}}
 count:=func(want int){t.Helper();var n int;if err:=controlAdmin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_preparation_ack WHERE tenant_id=$1",tenant).Scan(&n);err!=nil||n!=want{t.Fatalf("ack count %d want %d: %v",n,want,err)}}
 current:=func(worker string,want int64,version string){
  t.Helper();got,found,err:=rr.CurrentPreparationACK(ctx,tenant,worker)
  if err!=nil{t.Fatal(err)}
  if want==0{if found||got!=(configsnapshot.RuntimePreparationACK{}){t.Fatalf("unexpected current ACK %+v",got)};return}
  if !found||got!=(configsnapshot.RuntimePreparationACK{Generation:want,WorkerID:worker,SnapshotVersion:s.Version(),RuntimeVersion:version}){t.Fatalf("ACK %+v found=%v",got,found)}
 }
 resolve:=func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){return CredentialMaterial{Reference:ref,Secret:[]byte(strings.Repeat("a",32))},nil}
 request("one",0);current("worker-1",0,"")
 // Even trusted SQL acknowledgement requires both the registered binding
 // and a committed matching source confirmation at this generation.
 code(acker.Record(ctx,tenant,1,"worker-1",s.Version(),m.Version()),"23514")
 var bound int64
 if err:=controllerDB.QueryRowContext(ctx,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",tenant,s.Version(),m.Version()).Scan(&bound);err!=nil||bound!=1{t.Fatalf("bind %d %v",bound,err)}
 code(acker.Record(ctx,tenant,1,"worker-1",s.Version(),m.Version()),"23514");count(0)
 if err:=reconciler.ReconcileRegistered(ctx,tenant,1,s.Version(),m.Version(),rr);err!=nil{t.Fatal(err)}
 historical,err:=PreparePolicyRuntime(ctx,tenant,m.Version(),m,s,resolve);if err!=nil{t.Fatal(err)}
 if h,err:=historical.BuildAndAcknowledge(ctx,"worker-1",acker,trader,delivery,billing);err==nil||h!=nil{t.Fatal("historical preparation ACKed")}
 p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,1,rr,reader,verifier,resolve);if err!=nil{t.Fatal(err)}
 if h,err:=p.BuildAndAcknowledge(ctx,"worker-1",acker,nil,delivery,billing);err==nil||h!=nil{t.Fatal("failed handler construction ACKed")};count(0)
 // A valid handler build is not enough when the ACK authority is unavailable.
 // This is a closed-pool failure, not a simulated lost commit response.
 unavailableDB:=open("ADTECH_RUNTIME_ACK_DSN")
 unavailable,err:=configsnapshot.NewRuntimePreparationAcker(unavailableDB);if err!=nil{t.Fatal(err)}
 if err:=unavailableDB.Close();err!=nil{t.Fatal(err)}
 if h,err:=p.BuildAndAcknowledge(ctx,"unavailable-worker",unavailable,trader,delivery,billing);err==nil||h!=nil{t.Fatal("handler escaped unavailable ACK authority")}
 current("unavailable-worker",0,"");count(0)
 for i:=0;i<2;i++{if h,err:=p.BuildAndAcknowledge(ctx,"worker-1",acker,trader,delivery,billing);err!=nil||h==nil{t.Fatalf("build/ACK %v",err)}}
 current("worker-1",1,m.Version());count(1)
 code(acker.Record(ctx,tenant,1,"worker-1",s.Version(),next.Version()),"23514")
 if err:=acker.Record(ctx,tenant,1,"worker-2",s.Version(),m.Version());err!=nil{t.Fatal(err)}
 count(2);current("worker-2",1,m.Version())
 // Observe the real ACK backend waiting for an uncommitted publisher.
 var publisherPID,ackPID int
 if err:=publisherDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&publisherPID);err!=nil{t.Fatal(err)}
 if err:=ackDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&ackPID);err!=nil{t.Fatal(err)}
 held,err:=publisherDB.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer held.Rollback()
 var g int64
 if err:=held.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,'two',1,$2)",tenant,s.Version()).Scan(&g);err!=nil||g!=2{t.Fatalf("held generation %d %v",g,err)}
 result:=make(chan error,1);go func(){result<-acker.Record(ctx,tenant,1,"late-worker",s.Version(),m.Version())}()
 deadline:=time.Now().Add(5*time.Second)
 for {
  var blocked bool
  if err:=controlAdmin.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",publisherPID,ackPID).Scan(&blocked);err!=nil{t.Fatal(err)}
  if blocked{break};select{case err:=<-result:t.Fatalf("no observed ACK fence overlap: %v",err);default:}
  if time.Now().After(deadline){t.Fatal("ACK backend did not wait on publisher")}
  time.Sleep(20*time.Millisecond)
 }
 current("worker-1",1,m.Version())
 if err:=held.Commit();err!=nil{t.Fatal(err)}
 code(<-result,"40001")
 current("worker-1",0,"");current("late-worker",0,"");count(2)
 // The final advisory preparation read has already passed; the durable
 // ACK, not that read, rejects the old handler after supersession.
 h,err:=p.BuildAndAcknowledge(ctx,"worker-1",acker,trader,delivery,billing)
 if h!=nil{t.Fatal("stale handler escaped ACK fence")};code(err,"40001")
 if err:=reconciler.ReconcileRegistered(ctx,tenant,2,s.Version(),next.Version(),rr);err!=nil{t.Fatal(err)}
 p2,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,2,rr,reader,verifier,resolve);if err!=nil{t.Fatal(err)}
 if h,err:=p2.BuildAndAcknowledge(ctx,"worker-1",acker,trader,delivery,billing);err!=nil||h==nil{t.Fatalf("new ACK %v",err)}
 current("worker-1",2,next.Version());current("worker-2",0,"");count(3)
 // The inverse interleaving: an uncommitted successor must not permanently
 // reject the current generation when its publication transaction rolls back.
 rolled,err:=publisherDB.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer rolled.Rollback()
 if err:=rolled.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,'three-rollback',2,$2)",tenant,s.Version()).Scan(&g);err!=nil||g!=3{t.Fatalf("held rollback generation %d %v",g,err)}
 if err:=rolled.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&publisherPID);err!=nil{t.Fatal(err)}
 if err:=ackDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&ackPID);err!=nil{t.Fatal(err)}
 resumed:=make(chan error,1)
 go func(){resumed<-acker.Record(ctx,tenant,2,"rollback-worker",s.Version(),next.Version())}()
 deadline=time.Now().Add(5*time.Second)
 for {
  var blocked bool
  if err:=controlAdmin.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",publisherPID,ackPID).Scan(&blocked);err!=nil{t.Fatal(err)}
  if blocked{break};select{case err:=<-resumed:t.Fatalf("no observed rollback fence overlap: %v",err);default:}
  if time.Now().After(deadline){t.Fatal("ACK backend did not wait on rollback publisher")}
  time.Sleep(20*time.Millisecond)
 }
 current("worker-1",2,next.Version());current("rollback-worker",0,"");count(3)
 if err:=rolled.Rollback();err!=nil{t.Fatal(err)}
 if err:=<-resumed;err!=nil{t.Fatalf("ACK failed after publication rollback: %v",err)}
 current("rollback-worker",2,next.Version());count(4)
 if err:=acker.Record(ctx,tenant,2,"rollback-worker",s.Version(),next.Version());err!=nil{t.Fatal(err)}
 count(4)
 t.Log("PASS: observed publication rollback releases waiting current ACK, exact retry and unavailable ACK handler suppression")
 for _,db:=range []*sql.DB{writerDB,readerDB,publisherDB,controllerDB,runtimeWriterDB,runtimeReaderDB}{
  _,err:=db.ExecContext(ctx,"SELECT adtech_config.record_runtime_preparation_ack($1,2,'forged',$2,$3)",tenant,s.Version(),next.Version());code(err,"42501")
 }
 _,err=ackDB.ExecContext(ctx,"SELECT * FROM adtech_config.runtime_preparation_ack");code(err,"42501")
 _,err=ackDB.ExecContext(ctx,"SELECT * FROM adtech_config.read_current_runtime_preparation_ack($1,'worker-1')",tenant);code(err,"42501")
 _,err=controlAdmin.ExecContext(ctx,"DELETE FROM adtech_config.runtime_preparation_ack WHERE tenant_id=$1",tenant);code(err,"23514")
 count(4)
 // A publish of the SAME snapshot and runtime digest still creates a new
 // fence. A raw projection confirmation is not a registered target.
 request("three",2)
 current("worker-1",0,"")
 if err:=reconciler.ReconcileVerified(ctx,tenant,3,next);err!=nil{t.Fatal(err)}
 code(acker.Record(ctx,tenant,3,"worker-1",s.Version(),next.Version()),"23514")
 count(4)
 if err:=reconciler.ReconcileRegistered(ctx,tenant,3,s.Version(),next.Version(),rr);err!=nil{t.Fatal(err)}
 // ACK rollback is not adoption and must remain invisible to a separate reader.
 ackTx,err:=ackDB.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer ackTx.Rollback()
 var tentative int64
 if err:=ackTx.QueryRowContext(ctx,"SELECT adtech_config.record_runtime_preparation_ack($1,3,'worker-1',$2,$3)",tenant,s.Version(),next.Version()).Scan(&tentative);err!=nil||tentative!=3{t.Fatalf("tentative ACK %d %v",tentative,err)}
 current("worker-1",0,"")
 if err:=ackTx.Rollback();err!=nil{t.Fatal(err)}
 current("worker-1",0,"");count(4)
 // Reusing the old prepared handler is refused even with the same digest.
 h,err=p2.BuildAndAcknowledge(ctx,"worker-1",acker,trader,delivery,billing)
 if h!=nil{t.Fatal("same-digest stale handler escaped ACK fence")};code(err,"40001")
 code(acker.Record(ctx,tenant,2,"worker-1",s.Version(),next.Version()),"40001")
 p3,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,3,rr,reader,verifier,resolve);if err!=nil{t.Fatal(err)}
 if h,err:=p3.BuildAndAcknowledge(ctx,"worker-1",acker,trader,delivery,billing);err!=nil||h==nil{t.Fatalf("same-digest generation ACK: %v",err)}
 independent,err:=configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"));if err!=nil{t.Fatal(err)}
 if a,found,err:=independent.CurrentPreparationACK(ctx,tenant,"worker-1");err!=nil||!found||a.Generation!=3||a.RuntimeVersion!=next.Version()||a.SnapshotVersion!=s.Version(){t.Fatalf("fresh same-digest ACK %+v %v %v",a,found,err)}
 count(5)
 if a,found,err:=independent.CurrentPreparationACK(ctx,"unrelated-ack-tenant","worker-1");err!=nil||found||a!=(configsnapshot.RuntimePreparationACK{}){t.Fatalf("cross-tenant receipt %+v %v %v",a,found,err)}
 // Trusted SQL writers may assert structurally correlated but noncanonical
 // bytes. Even an ACK and a matching digest must not make those usable.
 badTenant:="runtime-ack-noncanonical"
 bs,bd:=policyManifestFixture(t,badTenant,"http://127.0.0.1:8080/bid")
 bm,err:=configsnapshot.CompileRuntime(bs,bd);if err!=nil{t.Fatal(err)}
 if err:=writer.Put(ctx,bs);err!=nil{t.Fatal(err)}
 raw:=append([]byte(" "),bm.Canonical()...)
 digest:=sha256.Sum256(raw);badRuntime:="runtime-sha256:"+hex.EncodeToString(digest[:])
 if _,err:=runtimeWriterDB.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",badTenant,badRuntime,bs.Version(),raw);err!=nil{t.Fatal(err)}
 if g,err:=publisher.Request(ctx,"noncanonical-ack",0,bs);err!=nil||g!=1{t.Fatalf("bad publication %d %v",g,err)}
 if _,err:=controllerDB.ExecContext(ctx,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",badTenant,bs.Version(),badRuntime);err!=nil{t.Fatal(err)}
 if _,err:=controllerDB.ExecContext(ctx,"SELECT adtech_config.confirm_projection($1,1,$2,$3,1)",badTenant,bs.Version(),badRuntime);err!=nil{t.Fatal(err)}
 if err:=acker.Record(ctx,badTenant,1,"worker-1",bs.Version(),badRuntime);err!=nil{t.Fatal(err)}
 if a,found,err:=independent.CurrentPreparationACK(ctx,badTenant,"worker-1");err==nil||found||a!=(configsnapshot.RuntimePreparationACK{}){t.Fatalf("noncanonical ACK became usable %+v %v %v",a,found,err)}
 var n int
 if err:=sourceAdmin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",tenant).Scan(&n);err!=nil||n!=0{t.Fatalf("unexpected funds %d %v",n,err)}
 if err:=sourceAdmin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&n);err!=nil||n!=0{t.Fatalf("financial drift %d %v",n,err)}
 t.Log("PASS: confirmed handler build then durable restricted ACK, exact retry, observed publisher/ACK fence, stale handler rejection, immutable worker generation history, same-digest fence, rollback invisibility, noncanonical rejection, zero funds drift")
}
