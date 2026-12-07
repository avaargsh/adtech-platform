package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "sync"
 "testing"
 "time"

 "github.com/lib/pq"
)

func TestPostgresProjectionReconciliation(t *testing.T) {
 keys:=[]string{"ADTECH_PROJECTION_WRITER_DSN","ADTECH_PROJECTION_READER_DSN","ADTECH_PROJECTION_PUBLISHER_DSN","ADTECH_PROJECTION_CONTROLLER_DSN","ADTECH_PROJECTION_CONFIG_ADMIN_DSN","ADTECH_POLICY_INSTALLER_DSN","ADTECH_POLICY_VERIFIER_DSN","ADTECH_POLICY_INSTALL_ADMIN_DSN"}
 // Separate sentinel: source-only integration must not trigger this test.
 if os.Getenv(keys[0])=="" && os.Getenv(keys[3])=="" {t.Skip("disposable control and source databases required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 dbs:=make([]*sql.DB,len(keys))
 for i,key:=range keys {
  dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  dbs[i]=db
 }
 var controlDB,sourceDB string
 if err:=dbs[4].QueryRowContext(ctx,"SELECT current_database()").Scan(&controlDB);err!=nil{t.Fatal(err)}
 if err:=dbs[7].QueryRowContext(ctx,"SELECT current_database()").Scan(&sourceDB);err!=nil{t.Fatal(err)}
 if controlDB==sourceDB{t.Fatal("control and source must be distinct databases")}
 writer,_:=NewRegistryWriter(dbs[0]);reader,_:=NewRegistryReader(dbs[1]);publisher,_:=NewPublisher(dbs[2])
 installer,_:=NewPolicyInstaller(dbs[5]);verifier,_:=NewPolicyVerifier(dbs[6])
 controller,err:=NewProjectionReconciler(dbs[3],reader,installer,verifier);if err!=nil{t.Fatal(err)}
 dbs[2].SetMaxOpenConns(1)
 dbs[3].SetMaxOpenConns(1)
 tenant:="projection-reconcile-go"
 d:=fixture();d.TenantID=tenant;d.Routes[1].CampaignID="c2"
 a,err:=Compile(d);if err!=nil{t.Fatal(err)}
 d.Routes[0].FeeBPS++
 b,err:=Compile(d);if err!=nil{t.Fatal(err)}
 runtimeA,runtimeB:=fmt.Sprintf("runtime-sha256:%064x",101),fmt.Sprintf("runtime-sha256:%064x",102)
 exec:=func(db *sql.DB,q string,args ...any){t.Helper();if _,err:=db.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 count:=func(db *sql.DB,q string,want int){t.Helper();var n int;if err:=db.QueryRowContext(ctx,q,tenant).Scan(&n);err!=nil||n!=want{t.Fatalf("count %d want %d: %v (%s)",n,want,err,q)}}
 code:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 absent:=func(){t.Helper();if got,found,err:=reader.CurrentProjectionConfirmation(ctx,tenant);err!=nil||found||got!=(ProjectionConfirmation{}){t.Fatalf("unexpected current confirmation %+v %v %v",got,found,err)}}
 confirmed:=func(g int64,s *Snapshot,runtime string){t.Helper();got,found,err:=reader.CurrentProjectionConfirmation(ctx,tenant);if err!=nil||!found||got!=(ProjectionConfirmation{Generation:g,SnapshotVersion:s.Version(),RuntimeVersion:runtime,RouteCount:2}){t.Fatalf("confirmation %+v found=%v err=%v",got,found,err)}}
 request:=func(op string,expected int64,s *Snapshot){t.Helper();if g,err:=publisher.Request(ctx,op,expected,s);err!=nil||g!=expected+1{t.Fatalf("request %d %v",g,err)}}
 for _,s:=range []*Snapshot{a,b}{if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}}
 absent()
 request("first",0,a)
 exec(dbs[7],"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',1000)",tenant)
 if err:=controller.Reconcile(ctx,tenant,1,a.Version(),runtimeA);err==nil{t.Fatal("missing account confirmed")}
 absent()
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",1)
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",0)
 count(dbs[7],"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",0)
 // Binding survives a failed source transaction and precludes changing the
 // target on retry, even before any source rows have been installed.
 code(controller.Reconcile(ctx,tenant,1,a.Version(),runtimeB),"23505")
 exec(dbs[7],"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c2','USD',1000)",tenant)
 // Simulate an unavailable verifier after the source install commits. The
 // binding remains recoverable, but no control confirmation may be recorded.
 closed,err:=sql.Open("postgres",os.Getenv(keys[6]));if err!=nil{t.Fatal(err)}
 if err:=closed.Close();err!=nil{t.Fatal(err)}
 unavailable,_:=NewPolicyVerifier(closed)
 incomplete,err:=NewProjectionReconciler(dbs[3],reader,installer,unavailable);if err!=nil{t.Fatal(err)}
 if err:=incomplete.Reconcile(ctx,tenant,1,a.Version(),runtimeA);err==nil{t.Fatal("unavailable readback confirmed")}
 absent()
 count(dbs[7],"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",1)
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",0)
 // A bounded but incorrect count must fail even at the trusted SQL seam.
 _,err=dbs[3].ExecContext(ctx,"SELECT adtech_config.confirm_projection($1,1,$2,$3,1)",tenant,a.Version(),runtimeA)
 code(err,"23514")
 absent()
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",0)
 // Independent attempts converge on one binding, source projection and receipt.
 var wg sync.WaitGroup
 results:=make(chan error,4)
 for i:=0;i<4;i++{wg.Add(1);go func(){defer wg.Done();results<-controller.Reconcile(ctx,tenant,1,a.Version(),runtimeA)}()}
 wg.Wait();close(results)
 for err:=range results{if err!=nil{t.Fatal(err)}}
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",1)
 count(dbs[7],"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",1)
 confirmed(1,a,runtimeA)
 request("second",1,b)
 absent()
 // Explicit interleaving across two databases: source installation and
 // readback complete, then a newer publication commits before confirmation.
 if err:=controller.confirm(ctx,2,b,runtimeB,2);err==nil{t.Fatal("confirmation without binding accepted")}
 if err:=controller.bind(ctx,2,b,runtimeB);err!=nil{t.Fatal(err)}
 if _,err:=installer.Install(ctx,runtimeB,b);err!=nil{t.Fatal(err)}
 if _,err:=verifier.Verify(ctx,runtimeB,b);err!=nil{t.Fatal(err)}
 // Hold the publisher's exact head-row lock. Prove the real confirmer
 // backend is blocked by that publisher, not merely scheduled later.
 var publisherPID,controllerPID int
 if err:=dbs[2].QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&publisherPID);err!=nil{t.Fatal(err)}
 if err:=dbs[3].QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&controllerPID);err!=nil{t.Fatal(err)}
 held,err:=dbs[2].BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer held.Rollback()
 var generation int64
 if err:=held.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,'rollback',2,$2)",tenant,a.Version()).Scan(&generation);err!=nil||generation!=3{t.Fatalf("held publication %d %v",generation,err)}
 result:=make(chan error,1)
 go func(){result<-controller.confirm(ctx,2,b,runtimeB,2)}()
 deadline:=time.Now().Add(5*time.Second)
 for {
  var blocked bool
  if err:=dbs[4].QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",publisherPID,controllerPID).Scan(&blocked);err!=nil{t.Fatal(err)}
  if blocked{break}
  select{case err:=<-result:t.Fatalf("confirmation finished without observed overlap: %v",err);default:}
  if time.Now().After(deadline){t.Fatal("confirmation never blocked on publisher")}
  time.Sleep(20*time.Millisecond)
 }
 absent()
 if err:=held.Commit();err!=nil{t.Fatal(err)}
 code(<-result,"40001")
 absent()
 if err:=controller.Reconcile(ctx,tenant,1,a.Version(),runtimeA);err==nil{t.Fatal("superseded reconcile succeeded")}
 // Rollback is a new generation, even when the old immutable source target
 // is reused. No source deletion or financial mutation is needed.
 if err:=controller.Reconcile(ctx,tenant,3,a.Version(),runtimeA);err!=nil{t.Fatal(err)}
 confirmed(3,a,runtimeA)
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",3)
 count(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",2)
 count(dbs[7],"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",2)
 count(dbs[7],"SELECT count(*) FROM adtech_budget.delivery_policy WHERE tenant_id=$1",4)
 count(dbs[7],"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",0)
 var drift int
 if err:=dbs[7].QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 // Actual restricted logins: writer, reader and publisher cannot forge
 // confirmation; controller cannot modify tables or publish new generations.
 for _,db:=range dbs[:3]{
  _,err:=db.ExecContext(ctx,"SELECT adtech_config.confirm_projection($1,3,$2,$3,2)",tenant,a.Version(),runtimeA);code(err,"42501")
  _,err=db.ExecContext(ctx,"SELECT adtech_config.bind_projection($1,3,$2,$3)",tenant,a.Version(),runtimeA);code(err,"42501")
 }
 for _,q:=range []string{"SELECT * FROM adtech_config.projection_binding","DELETE FROM adtech_config.projection_confirmation","SELECT adtech_config.request_publication($1,'forged',3,$2)"}{
  var err error
  if q=="SELECT adtech_config.request_publication($1,'forged',3,$2)"{_,err=dbs[3].ExecContext(ctx,q,tenant,a.Version())}else{_,err=dbs[3].ExecContext(ctx,q)}
  code(err,"42501")
 }
 // Trusted SQL can store digest-consistent, semantically invalid bytes.
 // Even an exact-count assertion may not become a usable Go observation.
 malformedTenant:="projection-malformed-go"
 raw:=[]byte(`{"routes":[{}]}`)
 version:=contentVersion(raw)
 exec(dbs[0],"SELECT adtech_config.put_snapshot($1,$2,$3)",malformedTenant,version,raw)
 exec(dbs[2],"SELECT adtech_config.request_publication($1,'bad',0,$2)",malformedTenant,version)
 exec(dbs[3],"SELECT adtech_config.bind_projection($1,1,$2,$3)",malformedTenant,version,runtimeA)
 exec(dbs[3],"SELECT adtech_config.confirm_projection($1,1,$2,$3,1)",malformedTenant,version,runtimeA)
 if got,found,err:=reader.CurrentProjectionConfirmation(ctx,malformedTenant);err==nil||found||got!=(ProjectionConfirmation{}){t.Fatalf("malformed confirmation became usable: %+v %v %v",got,found,err)}
 t.Log("PASS: durable binding, source failure/retry, concurrent convergence, wrong count rejection, observed stale confirmation lock, malformed snapshot rejection, rollback generation, restricted capabilities and financial invariants")
 t.Run("verified-runtime-reconciliation",func(t *testing.T){
  _,runtimeDraft:=runtimeFixture(t)
  tenant:="verified-reconcile-go"
  s,err:=Compile(Draft{TenantID:tenant,Routes:[]Route{{BidderID:"mock",CampaignID:"c",ContractVersion:"v1",Currency:"USD",PublisherID:"pub",CreativeID:"creative",FeeBPS:1500,TTLSeconds:300}}})
  if err!=nil{t.Fatal(err)}
  m,err:=CompileRuntime(s,runtimeDraft);if err!=nil{t.Fatal(err)}
  if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
  if g,err:=publisher.Request(ctx,"first",0,s);err!=nil||g!=1{t.Fatalf("request %d %v",g,err)}
  exec(dbs[7],"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',1000)",tenant)
  assertCount:=func(db *sql.DB,q string,want int){t.Helper();var n int;if err:=db.QueryRowContext(ctx,q,tenant).Scan(&n);err!=nil||n!=want{t.Fatalf("count %d want %d: %v",n,want,err)}}
  check:=func(bindings,confirmations,installations int){
   t.Helper()
   assertCount(dbs[4],"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",bindings)
   assertCount(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",confirmations)
   assertCount(dbs[7],"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",installations)
  }
  routes:=s.Routes();routes[0].FeeBPS++
  wrong,err:=Compile(Draft{TenantID:tenant,Routes:routes});if err!=nil{t.Fatal(err)}
  wrongManifest,err:=CompileRuntime(wrong,runtimeDraft);if err!=nil{t.Fatal(err)}
  if err:=controller.ReconcileVerified(ctx,tenant,1,&RuntimeManifest{});err==nil{t.Fatal("empty manifest accepted")}
  if err:=controller.ReconcileVerified(ctx,tenant,1,wrongManifest);err==nil{t.Fatal("wrong projection accepted")}
  check(0,0,0)
  if err:=incomplete.ReconcileVerified(ctx,tenant,1,m);err==nil{t.Fatal("unavailable verifier confirmed")}
  check(1,0,1)
  for i:=0;i<2;i++{if err:=controller.ReconcileVerified(ctx,tenant,1,m);err!=nil{t.Fatal(err)}}
  check(1,1,1)
  got,found,err:=reader.CurrentProjectionConfirmation(ctx,tenant)
  if err!=nil||!found||got!=(ProjectionConfirmation{Generation:1,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),RouteCount:1}){t.Fatalf("confirmation %+v %v %v",got,found,err)}
  runtimeDraft.CredentialRevision="rev2"
  next,err:=CompileRuntime(s,runtimeDraft);if err!=nil{t.Fatal(err)}
  code(controller.ReconcileVerified(ctx,tenant,1,next),"23505")
  check(1,1,1)
  if g,err:=publisher.Request(ctx,"second",1,s);err!=nil||g!=2{t.Fatalf("second %d %v",g,err)}
  if err:=controller.ReconcileVerified(ctx,tenant,1,m);err==nil{t.Fatal("superseded generation accepted")}
  if err:=controller.ReconcileVerified(ctx,tenant,2,next);err!=nil{t.Fatal(err)}
  check(2,2,2)
  assertCount(dbs[7],"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",0)
  var drift int
  if err:=dbs[7].QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
  t.Log("PASS: verified manifest before binding, durable partial progress, exact retry and generation conflict")
 })
}
