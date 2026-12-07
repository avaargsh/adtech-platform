package demo

import (
 "context"
 "database/sql"
 "net/http"
 "net/http/httptest"
 "testing"
 "time"
)

func TestPolicyDemoConfig(t *testing.T){
 c:=PolicyConfig{Endpoint:"http://127.0.0.1:8081/bid",Tenant:"tenant",Campaign:"campaign",Contract:"v1",Version:"cfg",Currency:"USD",Creative:"creative",KeyID:"producer",Secret:[]byte("0123456789abcdef0123456789abcdef"),Admission:8,Fanout:4,DemandTimeout:time.Second,DBTimeout:time.Second}
 if err:=c.validate();err!=nil{t.Fatal(err)}
 for _,endpoint:=range []string{"http://example.com/bid","http://localhost:8081/bid","http://127.0.0.1:8081/bid?x=1","http://user@127.0.0.1:8081/bid"}{
  x:=c;x.Endpoint=endpoint;if x.validate()==nil{t.Fatalf("accepted endpoint %s",endpoint)}
 }
 x:=c;x.Secret=nil;if x.validate()==nil{t.Fatal("accepted missing secret")}
 x=c;x.DBTimeout=5*time.Second;if x.validate()==nil{t.Fatal("accepted excessive total deadline")}
 if _,err:=PolicyTrading(context.Background(),c,nil,nil,nil);err==nil{t.Fatal("accepted nil pools")}
 db:=&sql.DB{}
 if _,err:=PolicyTrading(context.Background(),c,db,db,db);err==nil{t.Fatal("accepted shared pools")}
}

func TestPolicyDemoDispatch(t *testing.T){
 hits:=0
 auction:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){hits++;w.WriteHeader(201)})
 billing:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){hits++;w.WriteHeader(202)})
 h:=policyMux(auction,billing)
 for _,tc:=range []struct{path string;status int}{
  {"/healthz",200},{"/v1/auction",201},{"/v1/impressions",202},{"/other",404},
 }{
  w:=httptest.NewRecorder();h.ServeHTTP(w,httptest.NewRequest("GET",tc.path,nil));if w.Code!=tc.status{t.Fatalf("%s: %d",tc.path,w.Code)}
 }
 if hits!=2{t.Fatalf("unexpected dispatch %d",hits)}
}
