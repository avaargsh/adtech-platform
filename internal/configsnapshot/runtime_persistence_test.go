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
 if os.Getenv("ADTECH_PROJECTION_WRITER_DSN")==""{t.Skip("disposable control and source databases required")}
 ctx,cancel:=context.WithTimeout(context.Background(),25*time.Second);defer cancel()
 open:=func(key string)*sql.DB {
  t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  return db
 }
 writerDB,readerDB,publisherDB,controllerDB,admin:=open("ADTECH_PROJECTION_WRITER_DSN"),open("ADTECH_PROJECTION_READER_DSN"),open("ADTECH_PROJECTION_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONTROLLER_DSN"),open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
 installerDB,verifierDB,sourceAdmin:=open("ADTECH_POLICY_INSTALLER_DSN"),open("ADTECH_POLICY_VERIFIER_DSN"),open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
 writer,_:=NewRegistryWriter(writerDB);reader,_:=NewRegistryReader(readerDB);publisher,_:=NewPublisher(publisherDB)
 installer,_:=NewPolicyInstaller(installerDB);verifier,_:=NewPolicyVerifier(verifierDB)
 controller,err:=NewProjectionReconciler(controllerDB,reader,installer,verifier);if err!=nil{t.Fatal(err)}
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
 request("one",0,s)
 absent:=func(r *RegistryReader,tenant string,g int64){t.Helper();p,m,found,err:=r.BoundRuntime(ctx,tenant,g);if err!=nil||found||p!=nil||m!=nil{t.Fatalf("unexpected bound runtime %v %v",found,err)}}
 check:=func(r *RegistryReader,g int64,want *RuntimeManifest){
  t.Helper();p,got,found,err:=r.BoundRuntime(ctx,tenant,g)
  if err!=nil||!found||p==nil||got==nil||p.Version()!=s.Version()||got.Version()!=want.Version()||!bytes.Equal(got.Canonical(),want.Canonical()){t.Fatalf("bound runtime mismatch %v %v",found,err)}
 }
 absent(reader,tenant,1)
 if err:=controller.ReconcileStored(ctx,tenant,1);err==nil{t.Fatal("missing manifest reconciled")}
 // An atomic target+manifest binding must survive a source rollback.
 if err:=controller.ReconcileVerified(ctx,tenant,1,m);err==nil{t.Fatal("missing account reconciled")}
 check(reader,1,m)
 count(admin,"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",1,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.projection_runtime_manifest WHERE tenant_id=$1",1,tenant)
 count(admin,"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",0,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",0,tenant)
 exec(sourceAdmin,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',1000)",tenant)
 // New actual restricted connections, no caller-retained manifest supplied.
 recoveredReader,_:=NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"))
 recovered,err:=NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"),recoveredReader,installer,verifier);if err!=nil{t.Fatal(err)}
 for i:=0;i<2;i++{if err:=recovered.ReconcileStored(ctx,tenant,1);err!=nil{t.Fatal(err)}}
 count(admin,"SELECT count(*) FROM adtech_config.projection_confirmation WHERE tenant_id=$1",1,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",1,tenant)
 d.CredentialRevision="rev2";next:=compile(s,d)
 code(recovered.ReconcileVerified(ctx,tenant,1,next),"23505")
 check(recoveredReader,1,m)
 request("two",1,s)
 absent(recoveredReader,tenant,2);check(recoveredReader,1,m)
 if err:=recovered.ReconcileStored(ctx,tenant,1);err==nil{t.Fatal("historical manifest activated stale attempt")}
 // Malformed hash cannot leave an orphan target binding.
 _,err=controllerDB.ExecContext(ctx,"SELECT adtech_config.bind_verified_projection($1,2,$2,$3,$4)",tenant,s.Version(),next.Version(),m.Canonical());code(err,"23514")
 count(admin,"SELECT count(*) FROM adtech_config.projection_binding WHERE tenant_id=$1",1,tenant)
 absent(recoveredReader,tenant,2)
 if err:=recovered.ReconcileVerified(ctx,tenant,2,next);err!=nil{t.Fatal(err)}
 check(recoveredReader,2,next);check(recoveredReader,1,m)
 // Historical identity is readable but not authority; a legacy raw bind
 // deliberately lacks full canonical manifest bytes.
 request("three",2,s)
 exec(controllerDB,"SELECT adtech_config.bind_projection($1,3,$2,$3)",tenant,s.Version(),m.Version())
 absent(recoveredReader,tenant,3)
 if err:=recovered.ReconcileStored(ctx,tenant,3);err==nil{t.Fatal("raw legacy binding treated as stored manifest")}
 // Privileged SQL callers can supply syntactically valid noncanonical bytes.
 // Never normalize them into a usable Go config, even with a matching digest.
 badTenant:="stored-runtime-bad"
 badSnapshot:=makeSnapshot(badTenant);badManifest:=compile(badSnapshot,d)
 if err:=writer.Put(ctx,badSnapshot);err!=nil{t.Fatal(err)}
 request("bad",0,badSnapshot)
 raw:=append([]byte(" "),badManifest.Canonical()...)
 badVersion:="runtime-"+contentVersion(raw)
 exec(controllerDB,"SELECT adtech_config.bind_verified_projection($1,1,$2,$3,$4)",badTenant,badSnapshot.Version(),badVersion,raw)
 if p,m,found,err:=recoveredReader.BoundRuntime(ctx,badTenant,1);err==nil||found||p!=nil||m!=nil{t.Fatal("noncanonical persisted manifest became usable")}
 if err:=recovered.ReconcileStored(ctx,badTenant,1);err==nil{t.Fatal("noncanonical manifest reconciled")}
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",0,badTenant)
 for _,db:=range []*sql.DB{writerDB,readerDB,publisherDB}{
  _,err:=db.ExecContext(ctx,"SELECT adtech_config.bind_verified_projection($1,3,$2,$3,$4)",tenant,s.Version(),m.Version(),m.Canonical());code(err,"42501")
 }
 for _,db:=range []*sql.DB{writerDB,publisherDB,controllerDB}{
  _,err:=db.ExecContext(ctx,"SELECT * FROM adtech_config.read_bound_runtime_manifest($1,1)",tenant);code(err,"42501")
 }
 _,err=controllerDB.ExecContext(ctx,"UPDATE adtech_config.projection_runtime_manifest SET canonical_bytes=canonical_bytes");code(err,"42501")
 _,err=readerDB.ExecContext(ctx,"SELECT * FROM adtech_config.projection_runtime_manifest");code(err,"42501")
 _,err=admin.ExecContext(ctx,"DELETE FROM adtech_config.projection_runtime_manifest WHERE tenant_id=$1",tenant);code(err,"23514")
 count(admin,"SELECT count(*) FROM adtech_config.projection_runtime_manifest WHERE tenant_id=$1",2,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1",2,tenant)
 count(sourceAdmin,"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",0,tenant)
 var drift int
 if err:=sourceAdmin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 t.Log("PASS: atomic immutable runtime binding, source rollback, reconnect recovery by generation, exact historical bytes, malformed manifest rejection, restricted roles and zero financial drift")
}
