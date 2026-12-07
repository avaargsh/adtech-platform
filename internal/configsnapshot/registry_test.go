package configsnapshot

import (
 "context"
 "database/sql"
 "os"
 "sync"
 "testing"
 "time"

 _ "github.com/lib/pq"
)

func TestPostgresRegistry(t *testing.T){
 wd,rd,ad:=os.Getenv("ADTECH_CONFIG_WRITER_DSN"),os.Getenv("ADTECH_CONFIG_READER_DSN"),os.Getenv("ADTECH_CONFIG_ADMIN_DSN")
 if wd==""&&rd==""&&ad==""{t.Skip("disposable config database required")}
 if wd==""||rd==""||ad==""{t.Fatal("all config database DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{
  t.Helper()
  db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
  t.Cleanup(func(){db.Close()})
  if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
  return db
 }
 w,r,a:=open(wd),open(rd),open(ad)
 writer,err:=NewRegistryWriter(w);if err!=nil{t.Fatal(err)}
 reader,err:=NewRegistryReader(r);if err!=nil{t.Fatal(err)}
 s,err:=Compile(fixture());if err!=nil{t.Fatal(err)}
 if got,found,err:=reader.Get(ctx,s.TenantID(),s.Version());err!=nil||found||got!=nil{t.Fatalf("expected absence: %v %v",found,err)}
 var wg sync.WaitGroup
 errs:=make(chan error,8)
 for i:=0;i<8;i++{wg.Add(1);go func(){defer wg.Done();errs<-writer.Put(ctx,s)}()}
 wg.Wait();close(errs);for err:=range errs{if err!=nil{t.Fatal(err)}}
 if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
 // Reconnect and read exact persisted bytes via a restricted reader.
 r2:=open(rd);reader,err=NewRegistryReader(r2);if err!=nil{t.Fatal(err)}
 got,found,err:=reader.Get(ctx,s.TenantID(),s.Version())
 if err!=nil||!found||got==nil||string(got.Canonical())!=string(s.Canonical()){t.Fatalf("restore failed: %v %v",found,err)}
 if got,found,err:=reader.Get(ctx,"other",s.Version());err!=nil||found||got!=nil{t.Fatalf("wrong tenant lookup: %v %v",found,err)}
 if err:=writer.Put(ctx,&Snapshot{});err==nil{t.Fatal("zero snapshot accepted")}
 for _,probe:=range []struct{db *sql.DB;query string;args []any}{
  {r,"SELECT adtech_config.put_snapshot($1,$2,$3)",[]any{s.TenantID(),s.Version(),s.Canonical()}},
  {w,"SELECT adtech_config.read_snapshot($1,$2)",[]any{s.TenantID(),s.Version()}},
  {w,"UPDATE adtech_config.snapshot SET canonical_bytes=canonical_bytes",nil},
  {r,"SELECT canonical_bytes FROM adtech_config.snapshot",nil},
  {w,"DELETE FROM adtech_config.snapshot",nil},
 }{
  if _,err:=probe.db.ExecContext(ctx,probe.query,probe.args...);err==nil{t.Fatalf("unexpected capability: %s",probe.query)}
 }
 if _,err:=w.ExecContext(ctx,"SELECT adtech_config.put_snapshot($1,$2,$3)",s.TenantID(),s.Version(),[]byte("tampered"));err==nil{t.Fatal("digest mismatch accepted")}
 // A trusted SQL writer can store digest-consistent but invalid v1 bytes.
 // Reader must still reject; hash validity is not semantic validation.
 malformed:=[]byte("{}")
 version:=contentVersion(malformed)
 if _,err:=w.ExecContext(ctx,"SELECT adtech_config.put_snapshot($1,$2,$3)",s.TenantID(),version,malformed);err!=nil{t.Fatal(err)}
 if got,found,err:=reader.Get(ctx,s.TenantID(),version);err==nil||found||got!=nil{t.Fatal("invalid persisted document returned as usable")}
 var count int
 if err:=a.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.snapshot").Scan(&count);err!=nil||count!=2{t.Fatalf("registry count %d %v",count,err)}
 t.Log("PASS: concurrent exact writes, reconnect restore, restricted roles, corrupt-document rejection")
}

func TestRegistryConstructorAndInputBounds(t *testing.T){
 if _,err:=NewRegistryWriter(nil);err==nil{t.Fatal("nil writer DB accepted")}
 if _,err:=NewRegistryReader(nil);err==nil{t.Fatal("nil reader DB accepted")}
}
