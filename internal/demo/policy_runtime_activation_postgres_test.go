package demo

import (
 "context"
 "database/sql"
 "crypto/sha256"
 "fmt"
 "errors"
 "os"
 "reflect"
 "strings"
 "testing"
 "time"

 "github.com/avaargsh/adtech-platform/internal/configsnapshot"
 "github.com/lib/pq"
)

func TestPostgresEffectiveRuntimeActivation(t *testing.T){
 if os.Getenv("ADTECH_RUNTIME_ACTIVATION_TEST")!="1"{t.Skip("explicit disposable control and source databases required")}
 ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second);defer cancel()
 open:=func(key string)*sql.DB{
  t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db
 }
 code:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 writerDB,readerDB,publisherDB,controllerDB,admin:=open("ADTECH_PROJECTION_WRITER_DSN"),open("ADTECH_PROJECTION_READER_DSN"),open("ADTECH_PROJECTION_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONTROLLER_DSN"),open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
 rwDB,rrDB,ackDB,actDB:=open("ADTECH_RUNTIME_WRITER_DSN"),open("ADTECH_RUNTIME_READER_DSN"),open("ADTECH_RUNTIME_ACK_DSN"),open("ADTECH_RUNTIME_ACTIVATOR_DSN")
 writer,_:=configsnapshot.NewRegistryWriter(writerDB);reader,_:=configsnapshot.NewRegistryReader(readerDB);publisher,_:=configsnapshot.NewPublisher(publisherDB)
 rw,_:=configsnapshot.NewRuntimeRegistryWriter(rwDB);rr,_:=configsnapshot.NewRuntimeRegistryReader(rrDB)
 installer,_:=configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"));verifier,_:=configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
 controller,err:=configsnapshot.NewProjectionReconciler(controllerDB,reader,installer,verifier);if err!=nil{t.Fatal(err)}
 acker,_:=configsnapshot.NewRuntimePreparationAcker(ackDB)
 activator,err:=configsnapshot.NewRuntimeActivator(actDB,rr);if err!=nil{t.Fatal(err)}
 source:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN");trader,delivery,billing:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN"),open("ADTECH_POLICY_BILLING_DSN")
 const tenant="effective-activation-go"
 s,d:=policyManifestFixture(t,tenant,"http://127.0.0.1:8080/bid")
 first,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 d.CredentialRevision="rev2";next,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
 for _,m:=range []*configsnapshot.RuntimeManifest{first,next}{if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}}
 if _,err:=source.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
 request:=func(op string,previous int64){t.Helper();if g,err:=publisher.Request(ctx,op,previous,s);err!=nil||g!=previous+1{t.Fatalf("desired generation %d: %v",g,err)}}
 prepare:=func(gen int64,m *configsnapshot.RuntimeManifest)*PreparedPolicyRuntime{
  t.Helper();if err:=controller.ReconcileRegistered(ctx,tenant,gen,s.Version(),m.Version(),rr);err!=nil{t.Fatal(err)}
  p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,gen,rr,reader,verifier,func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){return CredentialMaterial{Reference:ref,Secret:[]byte(strings.Repeat("x",32))},nil})
  if err!=nil{t.Fatal(err)};return p
 }
 ack:=func(p *PreparedPolicyRuntime,worker string){t.Helper();if h,err:=p.BuildAndAcknowledge(ctx,worker,acker,trader,delivery,billing);err!=nil||h==nil{t.Fatalf("build and ACK %v",err)}}
 effective:=func(r *configsnapshot.RuntimeRegistryReader,gen int64,version string,workers []string){
  t.Helper();a,m,sp,found,err:=r.EffectiveRuntime(ctx,tenant);if err!=nil{t.Fatal(err)}
  if gen==0{if found||m!=nil||sp!=nil{t.Fatal("unexpected effective target")};return}
  if !found||m==nil||sp==nil||a.Generation!=gen||a.RuntimeVersion!=version||m.Version()!=version||sp.Version()!=s.Version()||!reflect.DeepEqual(a.WorkerIDs,workers){t.Fatalf("effective target %+v found=%t",a,found)}
 }
 req:=func(g,expected int64,op string,m *configsnapshot.RuntimeManifest,workers ...string)configsnapshot.RuntimeActivation{
  return configsnapshot.RuntimeActivation{Generation:g,ExpectedEffectiveGeneration:expected,OperationID:op,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),WorkerIDs:workers}
 }
 record:=func(db *sql.DB,r configsnapshot.RuntimeActivation)error{
  _,err:=db.ExecContext(ctx,"SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5,$6,$7)",tenant,r.Generation,r.OperationID,r.ExpectedEffectiveGeneration,r.SnapshotVersion,r.RuntimeVersion,pq.Array(r.WorkerIDs));return err
 }
 one:=req(1,0,"activate-one",first,"worker-b","worker-a")
 effective(rr,0,"",nil)
 request("publish-one",0)
 code(record(actDB,one),"23514")
 p:=prepare(1,first)
 code(activator.Activate(ctx,tenant,one),"23514")
 ack(p,"worker-a")
 code(activator.Activate(ctx,tenant,one),"23514")
 effective(rr,0,"",nil)
 ack(p,"worker-b")
 duplicate:=req(1,0,"activate-one",first,"worker-a","worker-a")
 code(record(actDB,duplicate),"23514")
 if err:=activator.Activate(ctx,tenant,one);err!=nil{t.Fatal(err)}
 replay:=req(1,0,"activate-one",first,"worker-a","worker-b")
 if err:=activator.Activate(ctx,tenant,replay);err!=nil{t.Fatal(err)}
 changed:=req(1,0,"activate-one",first,"worker-a")
 code(activator.Activate(ctx,tenant,changed),"23505")
 effective(rr,1,first.Version(),[]string{"worker-a","worker-b"})
 if !reflect.DeepEqual(one.WorkerIDs,[]string{"worker-b","worker-a"}){t.Fatal("caller worker set mutated")}
 // A new desired target does not erase last effective authority.
 request("publish-two",1);effective(rr,1,first.Version(),[]string{"worker-a","worker-b"})
 code(activator.Activate(ctx,tenant,one),"40001")
 p2:=prepare(2,next);ack(p2,"worker-a")
 two:=req(2,1,"activate-two",next,"worker-a")
 wrongCAS:=req(2,0,"activate-two",next,"worker-a")
 code(activator.Activate(ctx,tenant,wrongCAS),"40001")
 // All receipt rows and the pointer are one transaction, invisible until
 // commit and absent on rollback. Independent reader keeps old effective.
 pending,err:=actDB.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer pending.Rollback()
 var gen int64
 if err:=pending.QueryRowContext(ctx,"SELECT adtech_config.activate_runtime($1,2,'activate-two',1,$2,$3,$4)",tenant,s.Version(),next.Version(),pq.Array([]string{"worker-a"})).Scan(&gen);err!=nil||gen!=2{t.Fatalf("tentative effective %d %v",gen,err)}
 effective(rr,1,first.Version(),[]string{"worker-a","worker-b"})
 if err:=pending.Rollback();err!=nil{t.Fatal(err)}
 effective(rr,1,first.Version(),[]string{"worker-a","worker-b"})
 // Observe actual concurrent publish/activation fence overlap; when the
 // hypothetical successor rolls back, the current activation may commit.
 actDB.SetMaxOpenConns(1)
 var actPID,pubPID int
 if err:=actDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&actPID);err!=nil{t.Fatal(err)}
 pub,err:=publisherDB.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer pub.Rollback()
 if err:=pub.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&pubPID);err!=nil{t.Fatal(err)}
 if err:=pub.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,'tentative-three',2,$2)",tenant,s.Version()).Scan(&gen);err!=nil||gen!=3{t.Fatalf("tentative publish %d %v",gen,err)}
 result:=make(chan error,1);go func(){result<-activator.Activate(ctx,tenant,two)}()
 blocked:=false
 for deadline:=time.Now().Add(5*time.Second);time.Now().Before(deadline);{
  if err:=admin.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",pubPID,actPID).Scan(&blocked);err!=nil{t.Fatal(err)}
  if blocked{break}
  select{case err:=<-result:t.Fatalf("activation bypassed publication lock: %v",err);default:}
  time.Sleep(20*time.Millisecond)
 }
 if !blocked{t.Fatal("publication/activation lock overlap unobserved")}
 if err:=pub.Rollback();err!=nil{t.Fatal(err)}
 select{case err:=<-result:if err!=nil{t.Fatal(err)};case <-ctx.Done():t.Fatal(ctx.Err())}
 fresh,_:=configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"));effective(fresh,2,next.Version(),[]string{"worker-a"})
 // Rollback uses a fresh monotonic desired generation and new ACK for
 // the exact historical bytes, never rewinds the effective head.
 request("publish-three-rollback",2)
 effective(fresh,2,next.Version(),[]string{"worker-a"})
 p3:=prepare(3,first)
 three:=req(3,2,"activate-three",first,"worker-a")
 code(activator.Activate(ctx,tenant,three),"23514")
 ack(p3,"worker-a")
 reused:=req(3,2,"activate-one",first,"worker-a")
 code(activator.Activate(ctx,tenant,reused),"23505")
 if err:=activator.Activate(ctx,tenant,three);err!=nil{t.Fatal(err)}
 effective(fresh,3,first.Version(),[]string{"worker-a"})
 code(activator.Activate(ctx,tenant,two),"40001")
 // A committed successor must reject a waiting exact activation, even
 // when both generations reference identical runtime bytes. Effective
 // evidence remains the old selection until a fresh generation is ACKed.
 held,err:=publisherDB.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer held.Rollback()
 if err:=held.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&pubPID);err!=nil{t.Fatal(err)}
 if err:=actDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&actPID);err!=nil{t.Fatal(err)}
 if err:=held.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,'publish-four-same-digest',3,$2)",tenant,s.Version()).Scan(&gen);err!=nil||gen!=4{t.Fatalf("held same-digest publication %d %v",gen,err)}
 late:=make(chan error,1);go func(){late<-activator.Activate(ctx,tenant,three)}()
 blocked=false
 for deadline:=time.Now().Add(5*time.Second);time.Now().Before(deadline);{
  if err:=admin.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",pubPID,actPID).Scan(&blocked);err!=nil{t.Fatal(err)}
  if blocked{break}
  select{case err:=<-late:t.Fatalf("no observed committed successor overlap: %v",err);default:}
  time.Sleep(20*time.Millisecond)
 }
 if !blocked{t.Fatal("committing successor did not block activation")}
 effective(fresh,3,first.Version(),[]string{"worker-a"})
 if err:=held.Commit();err!=nil{t.Fatal(err)}
 select{case err:=<-late:code(err,"40001");case <-ctx.Done():t.Fatal(ctx.Err())}
 effective(fresh,3,first.Version(),[]string{"worker-a"})
 p4:=prepare(4,first)
 four:=req(4,3,"activate-four-same-digest",first,"worker-a")
 code(activator.Activate(ctx,tenant,four),"23514")
 ack(p4,"worker-a")
 if err:=activator.Activate(ctx,tenant,four);err!=nil{t.Fatal(err)}
 effective(fresh,4,first.Version(),[]string{"worker-a"})
 code(activator.Activate(ctx,tenant,three),"40001")

 closedDB:=open("ADTECH_RUNTIME_READER_DSN")
 closedReader,err:=configsnapshot.NewRuntimeRegistryReader(closedDB);if err!=nil{t.Fatal(err)}
 closedActivator,err:=configsnapshot.NewRuntimeActivator(actDB,closedReader);if err!=nil{t.Fatal(err)}
 if err:=closedDB.Close();err!=nil{t.Fatal(err)}
 if a,m,sp,found,err:=closedReader.EffectiveRuntime(ctx,tenant);err==nil||found||m!=nil||sp!=nil||a.Generation!=0{t.Fatalf("closed reader yielded effective %+v %v %v",a,found,err)}
 if err:=closedActivator.Activate(ctx,tenant,four);err==nil{t.Fatal("activation ignored unavailable canonical authority")}
 effective(fresh,4,first.Version(),[]string{"worker-a"})
 _,err=actDB.ExecContext(ctx,"SELECT adtech_config.record_runtime_preparation_ack($1,4,'forged',$2,$3)",tenant,s.Version(),first.Version());code(err,"42501")
 if _,m,sp,found,err:=fresh.EffectiveRuntime(ctx,"other-effective-tenant");err!=nil||found||m!=nil||sp!=nil{t.Fatalf("cross-tenant effective %v %v",found,err)}
 for _,db:=range []*sql.DB{writerDB,readerDB,publisherDB,controllerDB,rwDB,rrDB,ackDB}{code(record(db,three),"42501")}
 _,err=actDB.ExecContext(ctx,"UPDATE adtech_config.effective_runtime_head SET generation=1 WHERE tenant_id=$1",tenant);code(err,"42501")
 _,err=actDB.ExecContext(ctx,"SELECT * FROM adtech_config.read_effective_runtime($1)",tenant);code(err,"42501")
 _,err=rrDB.ExecContext(ctx,"SELECT * FROM adtech_config.runtime_activation");code(err,"42501")
 _,err=admin.ExecContext(ctx,"DELETE FROM adtech_config.runtime_activation_worker WHERE tenant_id=$1",tenant);code(err,"23514")
 var count,workers,drift int
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_activation WHERE tenant_id=$1",tenant).Scan(&count);err!=nil||count!=4{t.Fatalf("activation receipt count %d %v",count,err)}
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_activation_worker WHERE tenant_id=$1",tenant).Scan(&workers);err!=nil||workers!=5{t.Fatalf("worker evidence count %d %v",workers,err)}
 if err:=source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",tenant).Scan(&drift);err!=nil||drift!=0{t.Fatalf("unexpected money mutation %d %v",drift,err)}
 if err:=source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 // The SQL capabilities are trusted assertion seams. A structurally
 // correlated but noncanonical manifest must not pass the typed activator
 // or become a usable effective runtime, even if SQL receipts exist.
 const badTenant="effective-activation-noncanonical"
 badS,badD:=policyManifestFixture(t,badTenant,"http://127.0.0.1:8080/bid")
 badM,err:=configsnapshot.CompileRuntime(badS,badD);if err!=nil{t.Fatal(err)}
 if err:=writer.Put(ctx,badS);err!=nil{t.Fatal(err)}
 raw:=append([]byte(" "),badM.Canonical()...)
 badVersion:=fmt.Sprintf("runtime-sha256:%x",sha256.Sum256(raw))
 if _,err:=rwDB.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",badTenant,badVersion,badS.Version(),raw);err!=nil{t.Fatal(err)}
 if g,err:=publisher.Request(ctx,"bad-publish",0,badS);err!=nil||g!=1{t.Fatalf("bad fixture publication %d %v",g,err)}
 for _,sqlText:=range []string{
  "SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",
  "SELECT adtech_config.confirm_projection($1,1,$2,$3,1)",
 }{if _,err:=controllerDB.ExecContext(ctx,sqlText,badTenant,badS.Version(),badVersion);err!=nil{t.Fatal(err)}}
 if err:=acker.Record(ctx,badTenant,1,"worker-bad",badS.Version(),badVersion);err!=nil{t.Fatal(err)}
 badReq:=configsnapshot.RuntimeActivation{Generation:1,OperationID:"bad-activate",SnapshotVersion:badS.Version(),RuntimeVersion:badVersion,WorkerIDs:[]string{"worker-bad"}}
 if err:=activator.Activate(ctx,badTenant,badReq);err==nil{t.Fatal("typed activation accepted noncanonical manifest")}
 if a,m,sp,found,err:=fresh.EffectiveRuntime(ctx,badTenant);err!=nil||found||m!=nil||sp!=nil||a.Generation!=0{t.Fatalf("typed rejection changed effective pointer: %+v %v %v",a,found,err)}
 if _,err:=actDB.ExecContext(ctx,"SELECT adtech_config.activate_runtime($1,1,'bad-activate',0,$2,$3,$4)",badTenant,badS.Version(),badVersion,pq.Array([]string{"worker-bad"}));err!=nil{t.Fatal(err)}
 if a,m,sp,found,err:=fresh.EffectiveRuntime(ctx,badTenant);err==nil||found||m!=nil||sp!=nil||a.Generation!=0{t.Fatalf("noncanonical effective receipt usable: %+v %v %v",a,found,err)}
 // A failed read of another tenant must not substitute the good effective head.
 effective(fresh,4,first.Version(),[]string{"worker-a"})
 t.Log("PASS: exact worker ACK set, activation CAS/idempotency, old effective retained, atomic receipt and pointer, observed publication rollback and commit, same-digest re-ACK, unavailable reader rejection, monotonic historical rollback, role isolation, canonical effective readback and zero financial drift")
}
