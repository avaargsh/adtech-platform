package configsnapshot

import (
 "bytes"
 "context"
 "database/sql"
 "errors"
 "os"
 "testing"
 "time"

 "github.com/lib/pq"
)

func TestPostgresStoredRuntimeManifest(t *testing.T){
 if os.Getenv("ADTECH_RUNTIME_WRITER_DSN")==""&&os.Getenv("ADTECH_RUNTIME_READER_DSN")==""{t.Skip("disposable control and source databases required")}
 ctx,cancel:=context.WithTimeout(context.Background(),25*time.Second);defer cancel()
 open:=func(key string)*sql.DB{
  t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  return db
 }
 writerDB,readerDB,publisherDB,controllerDB,admin:=open("ADTECH_PROJECTION_WRITER_DSN"),open("ADTECH_PROJECTION_READER_DSN"),open("ADTECH_PROJECTION_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONTROLLER_DSN"),open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
 installerDB,verifierDB,sourceAdmin:=open("ADTECH_POLICY_INSTALLER_DSN"),open("ADTECH_POLICY_VERIFIER_DSN"),open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
 runtimeWriterDB,runtimeReaderDB:=open("ADTECH_RUNTIME_WRITER_DSN"),open("ADTECH_RUNTIME_READER_DSN")
 writer,_:=NewRegistryWriter(writerDB);reader,_:=NewRegistryReader(readerDB);publisher,_:=NewPublisher(publisherDB)
 installer,_:=NewPolicyInstaller(installerDB);verifier,_:=NewPolicyVerifier(verifierDB)
 controller,err:=NewProjectionReconciler(controllerDB,reader,installer,verifier);if err!=nil{t.Fatal(err)}
 rw,_:=NewRuntimeRegistryWriter(runtimeWriterDB);rr,_:=NewRuntimeRegistryReader(runtimeReaderDB)
 original,d:=runtimeFixture(t)
 makeSnapshot:=func(tenant string)*Snapshot{t.Helper();s,err:=Compile(Draft{TenantID:tenant,Routes:original.Routes()});if err!=nil{t.Fatal(err)};return s}
 compile:=func(s *Snapshot,d RuntimeDraft)*RuntimeManifest{t.Helper();m,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)};return m}
 tenant:="stored-runtime-go"
 s:=makeSnapshot(tenant);m:=compile(s,d)
 request:=func(op string,expected int64,s *Snapshot){t.Helper();if g,err:=publisher.Request(ctx,op,expected,s);err!=nil||g!=expected+1{t.Fatalf("request %d %v",g,err)}}
 exec:=func(db *sql.DB,q string,args ...any){t.Helper();if _,err:=db.ExecContext(ctx,q,args...);err!=nil{t.Fatal(err)}}
 count:=func(db *sql.DB,q string,want int,tenant string){t.Helper();var n int;if err:=db.QueryRowContext(ctx,q,tenant).Scan(&n);err!=nil||n!=want{t.Fatalf("count %d want %d: %v (%s)",n,want,err,q)}}
 code:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
 if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}
 request("one",0,s)
 absent:=func(r *RuntimeRegistryReader,tenant string,g int64){t.Helper();m,p,found,err:=r.BoundRuntime(ctx,tenant,g);if err!=nil||found||p!=nil||m!=nil{t.Fatalf("unexpected bound runtime %v %v",found,err)}}
 check:=func(r *RuntimeRegistryReader,g int64,want *RuntimeManifest){
  t.Helper();got,p,found,err:=r.BoundRuntime(ctx,tenant,g)
  if err!=nil||!found||p==nil||got==nil||p.Version()!=s.Version()||got.Version()!=want.Version()||!bytes.Equal(got.Canonical(),want.Canonical()){t.Fatalf("bound runtime mismatch %v %v",found,err)}
 }
 absent(rr,tenant,1)
 // Explicitly abort the control transaction after both binding and link are
 // inserted. Neither row may escape the publication transaction.
 tx,err:=controllerDB.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
 if err!=nil{t.Fatal(err)}
 defer tx.Rollback()
 var bound int64
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",tenant,s.Version(),m.Version()).Scan(&bound);err!=nil||bound!=1{t.Fatalf("tentative binding %d %v",bound,err)}
 if err:=tx.Rollback();err!=nil{t.Fatal(err)}
 count(admin,"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",0,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.registered_projection_binding WHERE tenant_id=$1",0,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.runtime_manifest WHERE tenant_id=$1",1,tenant)
 absent(rr,tenant,1)
 if err:=controller.ReconcileBound(ctx,tenant,1,rr);err==nil{t.Fatal("missing registered binding reconciled")}
 // Atomic registered target+link survives a failed source transaction.
 if err:=controller.ReconcileRegistered(ctx,tenant,1,s.Version(),m.Version(),rr);err==nil{t.Fatal("missing account reconciled")}
 check(rr,1,m)
 absent(rr,"different-stored-runtime-tenant",1)
 count(admin,"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",1,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.registered_projection_binding WHERE tenant_id=$1",1,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",0,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",0,tenant)
 exec(sourceAdmin,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',1000)",tenant)
 // Actual fresh restricted connections, no caller-held manifest/target supplied.
 recoveredRegistry,_:=NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
 recoveredReader,_:=NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"))
 recovered,err:=NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"),recoveredReader,installer,verifier);if err!=nil{t.Fatal(err)}
 for i:=0;i<2;i++{if err:=recovered.ReconcileBound(ctx,tenant,1,recoveredRegistry);err!=nil{t.Fatal(err)}}
 count(admin,"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",1,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",1,tenant)
 d.CredentialRevision="rev2";next:=compile(s,d)
 if err:=rw.Put(ctx,next,s);err!=nil{t.Fatal(err)}
 code(recovered.ReconcileRegistered(ctx,tenant,1,s.Version(),next.Version(),recoveredRegistry),"23505")
 check(recoveredRegistry,1,m)
 request("two",1,s)
 absent(recoveredRegistry,tenant,2);check(recoveredRegistry,1,m)
 if err:=recovered.ReconcileBound(ctx,tenant,1,recoveredRegistry);err==nil{t.Fatal("historical manifest recovered stale attempt")}
 // Missing registered target cannot leave an orphan binding or marker.
 _,err=controllerDB.ExecContext(ctx,"SELECT adtech_config.bind_registered_projection($1,2,$2,$3)",tenant,s.Version(),"runtime-"+contentVersion([]byte("absent")));code(err,"23514")
 count(admin,"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",1,tenant)
 absent(recoveredRegistry,tenant,2)
 if err:=recovered.ReconcileRegistered(ctx,tenant,2,s.Version(),next.Version(),recoveredRegistry);err!=nil{t.Fatal(err)}
 check(recoveredRegistry,2,next);check(recoveredRegistry,1,m)
 // Old raw binding does not manufacture registered provenance, even when
 // the same version is registered and used by another generation.
 request("three",2,s)
 exec(controllerDB,"SELECT adtech_config.bind_projection($1,3,$2,$3)",tenant,s.Version(),m.Version())
 absent(recoveredRegistry,tenant,3)
 if err:=recovered.ReconcileBound(ctx,tenant,3,recoveredRegistry);err==nil{t.Fatal("raw legacy binding treated as registered")}
 // A trusted explicit registered reconciliation can attach the matching
 // immutable registered identity, but may not change the existing target.
 code(recovered.ReconcileRegistered(ctx,tenant,3,s.Version(),next.Version(),recoveredRegistry),"23505")
 absent(recoveredRegistry,tenant,3)
 if err:=recovered.ReconcileRegistered(ctx,tenant,3,s.Version(),m.Version(),recoveredRegistry);err!=nil{t.Fatal(err)}
 check(recoveredRegistry,3,m)
 // A trusted SQL writer/reconciler can assert malformed bytes and binding.
 // Historical restore must still reject rather than normalize.
 badTenant:="stored-runtime-bad"
 badSnapshot:=makeSnapshot(badTenant);badManifest:=compile(badSnapshot,d)
 if err:=writer.Put(ctx,badSnapshot);err!=nil{t.Fatal(err)}
 request("bad",0,badSnapshot)
 raw:=append([]byte(" "),badManifest.Canonical()...)
 badVersion:="runtime-"+contentVersion(raw)
 exec(runtimeWriterDB,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",badTenant,badVersion,badSnapshot.Version(),raw)
 exec(controllerDB,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",badTenant,badSnapshot.Version(),badVersion)
 if m,p,found,err:=recoveredRegistry.BoundRuntime(ctx,badTenant,1);err==nil||found||p!=nil||m!=nil{t.Fatal("noncanonical bound manifest became usable")}
 if err:=recovered.ReconcileBound(ctx,badTenant,1,recoveredRegistry);err==nil{t.Fatal("noncanonical manifest reconciled")}
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",0,badTenant)
 for _,db:=range []*sql.DB{writerDB,readerDB,publisherDB,runtimeWriterDB,runtimeReaderDB}{
  _,err:=db.ExecContext(ctx,"SELECT adtech_config.bind_registered_projection($1,3,$2,$3)",tenant,s.Version(),m.Version());code(err,"42501")
 }
 for _,db:=range []*sql.DB{writerDB,readerDB,publisherDB,controllerDB,runtimeWriterDB}{
  _,err:=db.ExecContext(ctx,"SELECT * FROM adtech_config.read_bound_runtime_manifest($1,1)",tenant);code(err,"42501")
 }
 _,err=controllerDB.ExecContext(ctx,"UPDATE adtech_config.registered_projection_binding SET generation=generation");code(err,"42501")
 _,err=runtimeReaderDB.ExecContext(ctx,"SELECT * FROM adtech_config.registered_projection_binding");code(err,"42501")
 _,err=admin.ExecContext(ctx,"DELETE FROM adtech_config.registered_projection_binding WHERE tenant_id=$1",tenant);code(err,"23514")
 count(admin,"SELECT count(*) FROM adtech_config.registered_projection_binding WHERE tenant_id=$1",3,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.runtime_manifest WHERE tenant_id=$1",2,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",2,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",0,tenant)
 var drift int
 if err:=sourceAdmin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 t.Log("PASS: registered generation link, source rollback, reconnect recovery by generation, exact historical bytes, legacy distinction, malformed manifest rejection, restricted roles and zero financial drift")
}
