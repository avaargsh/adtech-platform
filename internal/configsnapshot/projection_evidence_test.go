package configsnapshot

import (
 "context"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "testing"
 "time"

 "github.com/lib/pq"
)

func TestPostgresVerifiedProjectionEvidence(t *testing.T) {
 if os.Getenv("ADTECH_PROJECTION_CONFIG_WRITER_DSN")=="" {
  t.Skip("disposable source and configuration databases required")
 }
 ctx,cancel:=context.WithTimeout(context.Background(),25*time.Second); defer cancel()
 open:=func(name string)*sql.DB {
  t.Helper()
  dsn:=os.Getenv(name); if dsn==""{t.Fatalf("missing %s",name)}
  db,err:=sql.Open("postgres",dsn); if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()}); if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  return db
 }
 wd,rd,pd,ed,cd:=open("ADTECH_PROJECTION_CONFIG_WRITER_DSN"),open("ADTECH_PROJECTION_CONFIG_READER_DSN"),open("ADTECH_PROJECTION_CONFIG_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONFIG_RECORDER_DSN"),open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
 id,vd,sd:=open("ADTECH_POLICY_INSTALLER_DSN"),open("ADTECH_POLICY_VERIFIER_DSN"),open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
 pd.SetMaxOpenConns(1); ed.SetMaxOpenConns(1)
 writer,err:=NewRegistryWriter(wd);if err!=nil{t.Fatal(err)}
 reader,err:=NewRegistryReader(rd);if err!=nil{t.Fatal(err)}
 publisher,err:=NewPublisher(pd);if err!=nil{t.Fatal(err)}
 installer,err:=NewPolicyInstaller(id);if err!=nil{t.Fatal(err)}
 verifier,err:=NewPolicyVerifier(vd);if err!=nil{t.Fatal(err)}
 recorder,err:=NewProjectionEvidenceRecorder(ed,verifier);if err!=nil{t.Fatal(err)}
 d:=fixture();d.TenantID="projection-evidence-go"
 a,err:=Compile(d);if err!=nil{t.Fatal(err)}
 d.Routes[0].FeeBPS++
 b,err:=Compile(d);if err!=nil{t.Fatal(err)}
 target:=fmt.Sprintf("runtime-sha256:%064x",101)
 alternate:=fmt.Sprintf("runtime-sha256:%064x",102)
 for _,s:=range []*Snapshot{a,b}{if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}}
 if _,err:=sd.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'c','USD',1000)",a.TenantID());err!=nil{t.Fatal(err)}
 request:=func(op string,expected int64,s *Snapshot){
  t.Helper(); g,err:=publisher.Request(ctx,op,expected,s)
  if err!=nil||g!=expected+1{t.Fatalf("request %s: %d %v",op,g,err)}
 }
 count:=func(want int){
  t.Helper();var n int
  if err:=cd.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.publication_projection_evidence WHERE tenant_id=$1",a.TenantID()).Scan(&n);err!=nil||n!=want{t.Fatalf("evidence count %d want %d: %v",n,want,err)}
 }
 current:=func(want int64){
  t.Helper()
  got,found,err:=reader.CurrentVerifiedProjection(ctx,a.TenantID())
  if err!=nil{t.Fatal(err)}
  if want==0{if found||got!=(ProjectionEvidence{}){t.Fatalf("unexpected current evidence %+v",got)};return}
  if !found||got.Generation!=want||got.SnapshotVersion!=a.Version()||got.RuntimeVersion!=target||got.RouteCount!=2{t.Fatalf("current evidence %+v",got)}
 }
 state:=func(err error,want string){
  t.Helper();var pqerr *pq.Error
  if !errors.As(err,&pqerr)||string(pqerr.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}
 }
 request("one",0,a)
 current(0)
 // No installed projection must mean no control evidence.
 if err:=recorder.VerifyAndRecord(ctx,1,target,a);err==nil{t.Fatal("uninstalled projection accepted")}
 count(0)
 for _,v:=range []string{target,alternate}{if n,err:=installer.Install(ctx,v,a);err!=nil||n!=2{t.Fatalf("install %d %v",n,err)}}
 if err:=recorder.VerifyAndRecord(ctx,1,target,b);err==nil{t.Fatal("wrong snapshot accepted")}
 count(0)
 // Exact verified retries converge, but a second installed runtime identity
 // cannot replace evidence for the same publication generation.
 for i:=0;i<2;i++{if err:=recorder.VerifyAndRecord(ctx,1,target,a);err!=nil{t.Fatal(err)}}
 state(recorder.VerifyAndRecord(ctx,1,alternate,a),"23505")
 count(1);current(1)
 // A new intent with identical snapshot bytes is still a new generation.
 request("two",1,a)
 current(0)
 state(recorder.VerifyAndRecord(ctx,1,target,a),"40001")
 count(1)
 // Hold a third publication uncommitted. Observe the actual recorder
 // backend blocked on the publisher's control-row lock, then commit.
 var publisherPID,recorderPID int
 if err:=pd.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&publisherPID);err!=nil{t.Fatal(err)}
 if err:=ed.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&recorderPID);err!=nil{t.Fatal(err)}
 tx,err:=pd.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer tx.Rollback()
 var gen int64
 if err:=tx.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,'three',2,$2)",a.TenantID(),a.Version()).Scan(&gen);err!=nil||gen!=3{t.Fatalf("held publication %d %v",gen,err)}
 result:=make(chan error,1)
 go func(){result<-recorder.VerifyAndRecord(ctx,2,target,a)}()
 deadline:=time.Now().Add(5*time.Second)
 for {
  var blocked bool
  if err:=cd.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",publisherPID,recorderPID).Scan(&blocked);err!=nil{t.Fatal(err)}
  if blocked{break}
  select {case err:=<-result:t.Fatalf("record completed without fence overlap: %v",err);default:}
  if time.Now().After(deadline){t.Fatal("recorder did not block on publication fence")}
  time.Sleep(20*time.Millisecond)
 }
 current(0)
 if err:=tx.Commit();err!=nil{t.Fatal(err)}
 state(<-result,"40001")
 count(1);current(0)
 if err:=recorder.VerifyAndRecord(ctx,3,target,a);err!=nil{t.Fatal(err)}
 count(2);current(3)
 // Direct SQL recorder still must correlate the current intent's digest.
 state(func()error{_,err:=ed.ExecContext(ctx,"SELECT adtech_config.record_verified_projection($1,3,$2,$3,2)",a.TenantID(),b.Version(),target);return err}(),"23514")
 for _,probe:=range []struct{db *sql.DB;q string;args []any}{
  {wd,"SELECT adtech_config.record_verified_projection($1,3,$2,$3,2)",[]any{a.TenantID(),a.Version(),target}},
  {rd,"SELECT adtech_config.record_verified_projection($1,3,$2,$3,2)",[]any{a.TenantID(),a.Version(),target}},
  {pd,"SELECT adtech_config.record_verified_projection($1,3,$2,$3,2)",[]any{a.TenantID(),a.Version(),target}},
  {ed,"UPDATE adtech_config.publication_projection_evidence SET route_count=1",nil},
  {ed,"SELECT * FROM adtech_config.publication_projection_evidence",nil},
  {ed,"SELECT adtech_config.request_publication($1,'forbidden',3,$2)",[]any{a.TenantID(),a.Version()}},
 }{_,err:=probe.db.ExecContext(ctx,probe.q,probe.args...);state(err,"42501")}
 var drift int
 if err:=sd.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
 t.Log("PASS: source verified evidence, exact replay, immutable generation binding, observed stale recorder lock, restricted roles and zero financial drift")
}
