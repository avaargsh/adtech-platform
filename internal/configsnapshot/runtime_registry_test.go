package configsnapshot

import (
 "bytes"
 "context"
 "database/sql"
 "os"
 "sync"
 "testing"
 "time"
)

func TestPostgresRuntimeRegistry(t *testing.T){
 wd,rd,ad:=os.Getenv("ADTECH_CONFIG_WRITER_DSN"),os.Getenv("ADTECH_CONFIG_READER_DSN"),os.Getenv("ADTECH_CONFIG_ADMIN_DSN")
 if os.Getenv("ADTECH_RUNTIME_REGISTRY_TEST")!="1"{t.Skip("disposable runtime registry required")}
 if wd==""||rd==""||ad==""{t.Fatal("all three DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db}
 wdb,rdb,admin:=open(wd),open(rd),open(ad)
 w,_:=NewRegistryWriter(wdb);r,_:=NewRegistryReader(rdb)
 seed,d:=runtimeFixture(t)
 s,err:=Compile(Draft{TenantID:"runtime-registry-go",Routes:seed.Routes()});if err!=nil{t.Fatal(err)}
 m,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 if _,_,found,err:=r.GetRuntime(ctx,s.TenantID(),m.Version());err!=nil||found{t.Fatalf("absence %v %v",found,err)}
 if err:=w.PutRuntime(ctx,s,m);err==nil{t.Fatal("missing projection accepted")}
 if err:=w.Put(ctx,s);err!=nil{t.Fatal(err)}
 if err:=w.PutRuntime(ctx,s,&RuntimeManifest{});err==nil{t.Fatal("empty manifest accepted")}
 var wg sync.WaitGroup
 results:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();results<-w.PutRuntime(ctx,s,m)}()}
 wg.Wait();close(results);for err:=range results{if err!=nil{t.Fatal(err)}}
 d.CredentialRevision="rev2"
 next,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 if err:=w.PutRuntime(ctx,s,next);err!=nil{t.Fatal(err)}
 // Restore exact historical bytes on independently opened reader connections.
 other,_:=NewRegistryReader(open(rd))
 for _,want:=range []*RuntimeManifest{m,next}{
  got,projection,found,err:=other.GetRuntime(ctx,s.TenantID(),want.Version())
  if err!=nil||!found||got==nil||projection==nil||!bytes.Equal(got.Canonical(),want.Canonical())||projection.Version()!=s.Version(){t.Fatalf("historical restore: %v %v",found,err)}
 }
 if _,_,found,err:=r.GetRuntime(ctx,"different-tenant",m.Version());err!=nil||found{t.Fatalf("wrong tenant lookup %v %v",found,err)}
 var n int
 if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_manifest WHERE tenant_id=$1",s.TenantID()).Scan(&n);err!=nil||n!=2{t.Fatalf("manifest count %d %v",n,err)}
 for _,probe:=range []struct{db *sql.DB;q string;args []any}{
  {rdb,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",[]any{s.TenantID(),m.Version(),s.Version(),m.Canonical()}},
  {wdb,"SELECT adtech_config.read_runtime_manifest($1,$2)",[]any{s.TenantID(),m.Version()}},
  {wdb,"UPDATE adtech_config.runtime_manifest SET canonical_bytes=canonical_bytes",nil},
  {rdb,"SELECT * FROM adtech_config.runtime_manifest",nil},
  {admin,"DELETE FROM adtech_config.runtime_manifest WHERE tenant_id=$1",[]any{s.TenantID()}},
  {wdb,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",[]any{s.TenantID(),m.Version(),s.Version(),next.Canonical()}},
 }{if _,err:=probe.db.ExecContext(ctx,probe.q,probe.args...);err==nil{t.Fatal("forbidden operation accepted")}}
 // Trusted SQL can store digest-consistent but noncanonical bytes; Go must fail closed.
 raw:=append([]byte(" "),m.Canonical()...)
 bad:="runtime-"+contentVersion(raw)
 if _,err:=wdb.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",s.TenantID(),bad,s.Version(),raw);err!=nil{t.Fatal(err)}
 got,projection,found,err:=r.GetRuntime(ctx,s.TenantID(),bad)
 if err==nil||found||got!=nil||projection!=nil{t.Fatal("noncanonical manifest became usable")}
 t.Log("PASS: immutable runtime manifest, concurrent exact writes, independent historical restore, capability separation and malformed rejection")
}
