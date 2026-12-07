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

func TestPostgresRegisteredRuntimeReconciliation(t *testing.T) {
 keys:=[]string{"ADTECH_PROJECTION_WRITER_DSN","ADTECH_PROJECTION_READER_DSN","ADTECH_PROJECTION_PUBLISHER_DSN","ADTECH_PROJECTION_CONTROLLER_DSN","ADTECH_PROJECTION_CONFIG_ADMIN_DSN","ADTECH_POLICY_INSTALLER_DSN","ADTECH_POLICY_VERIFIER_DSN","ADTECH_POLICY_INSTALL_ADMIN_DSN","ADTECH_RUNTIME_WRITER_DSN","ADTECH_RUNTIME_READER_DSN"}
 if os.Getenv(keys[8])==""&&os.Getenv(keys[9])==""{t.Skip("disposable runtime registry and source databases required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 dbs:=make([]*sql.DB,len(keys))
 open:=func(key string)*sql.DB{t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)};db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db}
 for i,key:=range keys{dbs[i]=open(key)}
 writer,_:=NewRegistryWriter(dbs[0]);reader,_:=NewRegistryReader(dbs[1]);publisher,_:=NewPublisher(dbs[2])
 installer,_:=NewPolicyInstaller(dbs[5]);verifier,_:=NewPolicyVerifier(dbs[6])
 controller,err:=NewProjectionReconciler(dbs[3],reader,installer,verifier);if err!=nil{t.Fatal(err)}
 rw,err:=NewRuntimeRegistryWriter(dbs[8]);if err!=nil{t.Fatal(err)}
 rr,err:=NewRuntimeRegistryReader(dbs[9]);if err!=nil{t.Fatal(err)}
 s,d:=runtimeFixture(t)
 tenant:="registered-runtime-go"
 a,err:=Compile(Draft{TenantID:tenant,Routes:s.Routes()});if err!=nil{t.Fatal(err)}
 routes:=a.Routes();routes[0].FeeBPS++
 b,err:=Compile(Draft{TenantID:tenant,Routes:routes});if err!=nil{t.Fatal(err)}
 m1,err:=CompileRuntime(a,d);if err!=nil{t.Fatal(err)}
 d.CredentialRevision="rev2"
 m2,err:=CompileRuntime(a,d);if err!=nil{t.Fatal(err)}
 mb,err:=CompileRuntime(b,d);if err!=nil{t.Fatal(err)}
 state:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 count:=func(db *sql.DB,q string,want int){t.Helper();var n int;if err:=db.QueryRowContext(ctx,q,tenant).Scan(&n);err!=nil||n!=want{t.Fatalf("count %d want %d: %v (%s)",n,want,err,q)}}
 control:=func(bindings,confirmations int){t.Helper();count(dbs[4],"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",bindings);count(dbs[4],"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",confirmations)}
 source:=func(n int){t.Helper();count(dbs[7],"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",n);count(dbs[7],"SELECT count(*) FROM adtech_budget.delivery_policy WHERE tenant_id=$1",n)}
 request:=func(op string,g int64,s *Snapshot){t.Helper();if got,err:=publisher.Request(ctx,op,g,s);err!=nil||got!=g+1{t.Fatalf("publication %d %v",got,err)}}
 reconcile:=func(g int64,s *Snapshot,v string)error{return controller.ReconcileRegistered(ctx,tenant,g,s.Version(),v,rr)}
 confirmed:=func(g int64,m *RuntimeManifest){t.Helper();got,found,err:=reader.CurrentProjectionConfirmation(ctx,tenant);if err!=nil||!found||got!=(ProjectionConfirmation{Generation:g,SnapshotVersion:a.Version(),RuntimeVersion:m.Version(),RouteCount:1}){t.Fatalf("confirmation %+v %v %v",got,found,err)}}
 if m,p,found,err:=rr.Get(ctx,tenant,m1.Version());err!=nil||found||m!=nil||p!=nil{t.Fatal("expected absence",err)}
 state(rw.Put(ctx,m1,a),"23503")
 for _,s:=range []*Snapshot{a,b}{if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}}
 if err:=rw.Put(ctx,m1,b);err==nil{t.Fatal("mismatched projection stored")}
 request("one",0,a)
 if err:=reconcile(1,a,m1.Version());err==nil{t.Fatal("unregistered manifest installed")}
 control(0,0);source(0)
 var wg sync.WaitGroup
 writes:=make(chan error,4)
 for i:=0;i<4;i++{wg.Add(1);go func(){defer wg.Done();writes<-rw.Put(ctx,m1,a)}()}
 wg.Wait();close(writes)
 for err:=range writes{if err!=nil{t.Fatal(err)}}
 for _,pair:=range []struct{m *RuntimeManifest;s *Snapshot}{{m2,a},{mb,b}}{if err:=rw.Put(ctx,pair.m,pair.s);err!=nil{t.Fatal(err)}}
 _,err=dbs[8].ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,m1.Version(),b.Version(),m1.Canonical())
 state(err,"23514")
 _,err=dbs[8].ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,m1.Version(),a.Version(),[]byte("wrong"))
 state(err,"23514")
 // Reject structurally invalid digest-consistent input at the SQL seam.
 invalid:=[]byte("{\"format\":\"unsupported\"}")
 _,err=dbs[8].ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,"runtime-"+contentVersion(invalid),a.Version(),invalid)
 state(err,"23514")
 // A structurally correlated but noncanonical document can still reach SQL.
 malformed:=append([]byte(" "),m1.Canonical()...)
 badVersion:="runtime-"+contentVersion(malformed)
 if _,err:=dbs[8].ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,badVersion,a.Version(),malformed);err!=nil{t.Fatal(err)}
 if m,p,found,err:=rr.Get(ctx,tenant,badVersion);err==nil||found||m!=nil||p!=nil{t.Fatal("malformed runtime was usable")}
 if err:=reconcile(1,a,badVersion);err==nil{t.Fatal("malformed runtime installed")}
 if err:=reconcile(1,a,mb.Version());err==nil{t.Fatal("wrong projection installed")}
 if m,p,found,err:=rr.Get(ctx,"different-tenant",m1.Version());err!=nil||found||m!=nil||p!=nil{t.Fatal("cross-tenant target returned",err)}
 control(0,0);source(0)
 // Database-side registered binding also refuses missing target.
 _,err=dbs[3].ExecContext(ctx,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",tenant,a.Version(),"runtime-"+contentVersion([]byte("absent")))
 state(err,"23514");control(0,0)
 if err:=reconcile(1,a,m1.Version());err==nil{t.Fatal("missing source account accepted")}
 control(1,0);source(0)
 state(reconcile(1,a,m2.Version()),"23505")
 if _,err:=dbs[7].ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'c','USD',1000)",tenant);err!=nil{t.Fatal(err)}
 // Recover the already bound target after source failure using fresh actual
 // control and registry connections, without a caller-supplied digest.
 recovered,err:=NewProjectionReconciler(open(keys[3]),reader,installer,verifier);if err!=nil{t.Fatal(err)}
 recoveryReader,err:=NewRuntimeRegistryReader(open(keys[9]));if err!=nil{t.Fatal(err)}
 for i:=0;i<2;i++{if err:=recovered.ReconcileBound(ctx,tenant,1,recoveryReader);err!=nil{t.Fatal(err)}}
 confirmed(1,m1);control(1,1);source(1)
 request("two",1,a)
 if err:=reconcile(1,a,m1.Version());err==nil{t.Fatal("stale generation installed")}
 if err:=recovered.ReconcileBound(ctx,tenant,1,recoveryReader);err==nil{t.Fatal("stale bound generation recovered")}
 if err:=recovered.ReconcileBound(ctx,tenant,2,recoveryReader);err==nil{t.Fatal("unbound generation recovered")}
 control(1,1);source(1)
 if err:=reconcile(2,a,m2.Version());err!=nil{t.Fatal(err)}
 confirmed(2,m2);control(2,2);source(2)
 // Read historical exact manifest on a fresh restricted connection,
 // even though current desired/confirmed generation is now different.
 other,err:=NewRuntimeRegistryReader(open(keys[9]));if err!=nil{t.Fatal(err)}
 got,projection,found,err:=other.Get(ctx,tenant,m1.Version())
 if err!=nil||!found||got==nil||projection==nil||string(got.Canonical())!=string(m1.Canonical())||projection.Version()!=a.Version(){t.Fatal("historical restore failed",err)}
 request("rollback",2,a)
 if err:=controller.ReconcileRegistered(ctx,tenant,3,a.Version(),got.Version(),other);err!=nil{t.Fatal(err)}
 confirmed(3,m1);control(3,3);source(2)
 count(dbs[4],"SELECT count(*) FROM adtech_config.runtime_manifest WHERE tenant_id=$1",4)
 count(dbs[7],"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",0)
 var drift int
 if err:=dbs[7].QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 for _,probe:=range []struct{db *sql.DB;q string;args []any}{
  {dbs[9],"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",[]any{tenant,m1.Version(),a.Version(),m1.Canonical()}},
  {dbs[8],"SELECT * FROM adtech_config.read_runtime_manifest($1,$2)",[]any{tenant,m1.Version()}},
  {dbs[8],"DELETE FROM adtech_config.runtime_manifest",nil},
  {dbs[9],"SELECT * FROM adtech_config.runtime_manifest",nil},
  {dbs[0],"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",[]any{tenant,m1.Version(),a.Version(),m1.Canonical()}},
  {dbs[8],"SELECT adtech_config.bind_registered_projection($1,3,$2,$3)",[]any{tenant,a.Version(),m1.Version()}},
 }{_,err:=probe.db.ExecContext(ctx,probe.q,probe.args...);state(err,"42501")}

 // A hash-only legacy binding with no exact registered manifest cannot
 // recover, even when it is the current generation.
 request("legacy",3,a)
 missing:="runtime-"+contentVersion([]byte("unregistered legacy target"))
 if err:=controller.bind(ctx,4,a,missing);err!=nil{t.Fatal(err)}
 if err:=recovered.ReconcileBound(ctx,tenant,4,recoveryReader);err==nil{t.Fatal("unregistered legacy target recovered")}
 control(4,3);source(2)
 for _,db:=range []*sql.DB{dbs[0],dbs[2],dbs[3],dbs[8]}{
  _,err:=db.ExecContext(ctx,"SELECT * FROM adtech_config.read_registered_binding($1,1)",tenant);state(err,"42501")
 }
 t.Log("PASS: recovery by bound generation after source failure, independent connections, stale and unbound rejection, missing legacy manifest and restricted lookup")
 t.Log("PASS: immutable full manifest retention, fail-closed registered binding, credential revision, exact replay and historical restore, stale generation, distinct roles and zero financial drift")
}
