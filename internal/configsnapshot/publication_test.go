package configsnapshot

import (
 "context"
 "database/sql"
 "os"
 "testing"
 "time"
)

func TestPostgresPublication(t *testing.T){
 wd,rd,pd:=os.Getenv("ADTECH_CONFIG_WRITER_DSN"),os.Getenv("ADTECH_CONFIG_READER_DSN"),os.Getenv("ADTECH_CONFIG_PUBLISHER_DSN")
 if wd==""&&rd==""&&pd==""{t.Skip("disposable configuration database required")}
 if wd==""||rd==""||pd==""{t.Fatal("all DSNs required")}
 ctx,cancel:=context.WithTimeout(context.Background(),15*time.Second);defer cancel()
 open:=func(dsn string)*sql.DB{t.Helper();db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)};t.Cleanup(func(){db.Close()});return db}
 w,err:=NewRegistryWriter(open(wd));if err!=nil{t.Fatal(err)}
 r,err:=NewRegistryReader(open(rd));if err!=nil{t.Fatal(err)}
 p,err:=NewPublisher(open(pd));if err!=nil{t.Fatal(err)}
 d:=fixture();d.TenantID="publish-go"
 a,err:=Compile(d);if err!=nil{t.Fatal(err)}
 d.Routes[0].FeeBPS++
 b,err:=Compile(d);if err!=nil{t.Fatal(err)}
 if g,s,found,err:=r.Desired(ctx,d.TenantID);err!=nil||g!=0||s!=nil||found{t.Fatalf("unexpected initial state %d %v %v",g,found,err)}
 if _,err:=p.Request(ctx,"a",0,a);err==nil{t.Fatal("unregistered snapshot accepted")}
 for _,s:=range []*Snapshot{a,b}{if err:=w.Put(ctx,s);err!=nil{t.Fatal(err)}}
 for _,step:=range []struct{op string;expected int64;s *Snapshot;want int64}{{"a",0,a,1},{"b",1,b,2},{"a",0,a,1},{"rollback",2,a,3}}{
  g,err:=p.Request(ctx,step.op,step.expected,step.s);if err!=nil||g!=step.want{t.Fatalf("request %s: %d %v",step.op,g,err)}
 }
 r2,err:=NewRegistryReader(open(rd));if err!=nil{t.Fatal(err)}
 g,s,found,err:=r2.Desired(ctx,d.TenantID)
 if err!=nil||!found||g!=3||s==nil||s.Version()!=a.Version(){t.Fatalf("desired restore mismatch: %d %v %v",g,found,err)}
 // The SQL fixture deliberately uses raw digest-valid noncanonical bytes.
 if g,s,found,err:=r2.Desired(ctx,"pub-test");err==nil||g!=0||s!=nil||found{t.Fatal("malformed desired content became usable")}
 t.Log("PASS: desired generation CAS, historical replay, verified restoration and invalid desired rejection")
}
