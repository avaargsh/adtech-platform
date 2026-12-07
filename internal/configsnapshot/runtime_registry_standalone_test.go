package configsnapshot

import (
 "bytes"
 "context"
 "database/sql"
 "errors"
 "os"
 "strings"
 "sync"
 "testing"
 "time"

 "github.com/lib/pq"
)

// Registry-only acceptance adapted from the independent 0004 candidate:
// no source DB is provisioned or used by this test.
func TestPostgresRuntimeRegistry(t *testing.T){
 if os.Getenv("ADTECH_RUNTIME_REGISTRY_TEST")!="1"{t.Skip("disposable control registry required")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 open:=func(key string)*sql.DB{t.Helper();dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)};db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)};return db}
 wd,rd,ad:=open("ADTECH_RUNTIME_WRITER_DSN"),open("ADTECH_RUNTIME_READER_DSN"),open("ADTECH_CONFIG_ADMIN_DSN")
 pd,pr:=open("ADTECH_CONFIG_WRITER_DSN"),open("ADTECH_CONFIG_READER_DSN")
 w,err:=NewRuntimeRegistryWriter(wd);if err!=nil{t.Fatal(err)}
 r,err:=NewRuntimeRegistryReader(rd);if err!=nil{t.Fatal(err)}
 partial,err:=NewRegistryWriter(pd);if err!=nil{t.Fatal(err)}
 state:=func(err error,want string){t.Helper();var e *pq.Error;if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}}
 seed,d:=runtimeFixture(t)
 tenant:="runtime-registry-standalone"
 s,err:=Compile(Draft{TenantID:tenant,Routes:seed.Routes()});if err!=nil{t.Fatal(err)}
 m,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 if got,p,found,err:=r.Get(ctx,tenant,m.Version());err!=nil||found||got!=nil||p!=nil{t.Fatalf("absence %v %v",found,err)}
 state(w.Put(ctx,m,s),"23503")
 if err:=partial.Put(ctx,s);err!=nil{t.Fatal(err)}
 if err:=w.Put(ctx,&RuntimeManifest{},s);err==nil{t.Fatal("zero manifest accepted")}
 var wg sync.WaitGroup
 results:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();results<-w.Put(ctx,m,s)}()}
 wg.Wait();close(results);for err:=range results{if err!=nil{t.Fatal(err)}}
 d.CredentialRevision="rev2"
 next,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 if err:=w.Put(ctx,next,s);err!=nil{t.Fatal(err)}
 readAgain,err:=NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"));if err!=nil{t.Fatal(err)}
 for _,want:=range []*RuntimeManifest{m,next}{
  got,p,found,err:=readAgain.Get(ctx,tenant,want.Version())
  if err!=nil||!found||got==nil||p==nil||!bytes.Equal(got.Canonical(),want.Canonical())||!bytes.Equal(p.Canonical(),s.Canonical()){t.Fatalf("exact historical restore %v %v",found,err)}
 }
 if got,p,found,err:=r.Get(ctx,"other-tenant",m.Version());err!=nil||found||got!=nil||p!=nil{t.Fatalf("wrong tenant lookup %v %v",found,err)}
 // Actual restricted logins: runtime and partial capabilities remain distinct.
 for _,probe:=range []struct{db *sql.DB;q string;args []any}{
  {rd,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",[]any{tenant,m.Version(),s.Version(),m.Canonical()}},
  {wd,"SELECT * FROM adtech_config.read_runtime_manifest($1,$2)",[]any{tenant,m.Version()}},
  {wd,"UPDATE adtech_config.runtime_manifest SET canonical_bytes=canonical_bytes",nil},
  {rd,"SELECT * FROM adtech_config.runtime_manifest",nil},
  {rd,"SELECT adtech_config.read_snapshot($1,$2)",[]any{tenant,s.Version()}},
  {pd,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",[]any{tenant,m.Version(),s.Version(),m.Canonical()}},
  {pr,"SELECT * FROM adtech_config.read_runtime_manifest($1,$2)",[]any{tenant,m.Version()}},
  {wd,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",[]any{tenant,s.Version(),m.Version()}},
 }{_,err:=probe.db.ExecContext(ctx,probe.q,probe.args...);state(err,"42501")}
 // Even the disposable database owner cannot mutate existing history
 // without bypassing the trigger; owner is not a production trust boundary.
 _,err=ad.ExecContext(ctx,"DELETE FROM adtech_config.runtime_manifest WHERE tenant_id=$1",tenant);state(err,"23514")
 _,err=ad.ExecContext(ctx,"UPDATE adtech_config.runtime_manifest SET canonical_bytes=canonical_bytes WHERE tenant_id=$1",tenant);state(err,"23514")
 // Distinguish digest mismatch, structural mismatch and canonical mismatch.
 _,err=wd.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,m.Version(),s.Version(),next.Canonical());state(err,"23514")
 valid:=string(m.Canonical())
 invalids:=[]string{
  strings.Replace(valid,"adtech.synthetic-runtime/v1","adtech.synthetic-runtime/wrong",1),
  strings.Replace(valid,`"tenant_id":"`+tenant+`"`,`"tenant_id":"other-tenant"`,1),
  strings.Replace(valid,s.Version(),contentVersion([]byte("wrong projection")),1),
  strings.Replace(valid,`"tenant_id":"`+tenant+`"`,`"tenant_id":123`,1),
  "{}",
 }
 for _,raw:=range invalids{
  if raw==valid{t.Fatal("structural probe unchanged")}
  v:="runtime-"+contentVersion([]byte(raw))
  _,err:=wd.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,v,s.Version(),[]byte(raw));state(err,"23514")
 }
 var n int
 if err:=ad.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_manifest WHERE tenant_id=$1",tenant).Scan(&n);err!=nil||n!=2{t.Fatalf("before noncanonical probe: %d %v",n,err)}
 raw:=append([]byte(" "),m.Canonical()...)
 bad:="runtime-"+contentVersion(raw)
 if _,err:=wd.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",tenant,bad,s.Version(),raw);err!=nil{t.Fatal(err)}
 if got,p,found,err:=r.Get(ctx,tenant,bad);err==nil||found||got!=nil||p!=nil{t.Fatal("noncanonical manifest became usable")}
 if err:=ad.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_manifest WHERE tenant_id=$1",tenant).Scan(&n);err!=nil||n!=3{t.Fatalf("immutable history count %d %v",n,err)}
 t.Log("PASS: standalone runtime registry, eight concurrent exact writes, historical restore, structural SQL rejection, canonical Go rejection, trigger and capability isolation")
}
