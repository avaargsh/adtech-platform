package configsnapshot

import (
 "bytes"
 "context"
 "strings"
 "testing"
 "time"
)

func runtimeFixture(t *testing.T)(*Snapshot,RuntimeDraft){
 t.Helper()
 s,err:=Compile(Draft{TenantID:"tenant",Routes:[]Route{{BidderID:"mock",CampaignID:"c",ContractVersion:"v1",Currency:"USD",PublisherID:"pub",CreativeID:"creative",FeeBPS:1500,TTLSeconds:300}}})
 if err!=nil{t.Fatal(err)}
 return s,RuntimeDraft{Endpoint:"http://127.0.0.1:8080/bid",KeyID:"key",CredentialRevision:"rev1",Admission:8,Fanout:2,DemandTimeout:100*time.Millisecond,DBTimeout:time.Second}
}

func TestRuntimeManifestIdentity(t *testing.T){
 s,d:=runtimeFixture(t)
 m,err:=CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
 golden:=`{"format":"adtech.synthetic-runtime/v1","tenant_id":"tenant","snapshot_version":"`+s.Version()+`","auction_behavior":"first-price-v1","adapter_behavior":"private-http-dsp-v1","bidder_id":"mock","endpoint":"http://127.0.0.1:8080/bid","key_id":"key","credential_revision":"rev1","admission":8,"fanout":2,"demand_timeout_ns":100000000,"db_timeout_ns":1000000000}`
 if string(m.Canonical())!=golden||m.Version()!="runtime-"+contentVersion([]byte(golden)){t.Fatal("runtime encoding changed")}
 for name,change:=range map[string]func(*RuntimeDraft){
  "endpoint":func(d *RuntimeDraft){d.Endpoint="http://127.0.0.1:8081/bid"},
  "key":func(d *RuntimeDraft){d.KeyID="other"},
  "revision":func(d *RuntimeDraft){d.CredentialRevision="rev2"},
  "admission":func(d *RuntimeDraft){d.Admission++},
  "fanout":func(d *RuntimeDraft){d.Fanout++},
  "demand timeout":func(d *RuntimeDraft){d.DemandTimeout++},
  "db timeout":func(d *RuntimeDraft){d.DBTimeout++},
 }{t.Run(name,func(t *testing.T){x:=d;change(&x);got,err:=CompileRuntime(s,x);if err!=nil||got.Version()==m.Version(){t.Fatalf("mutation failed: %v",err)}})}
 routes:=s.Routes();routes[0].FeeBPS++
 other,err:=Compile(Draft{TenantID:s.TenantID(),Routes:routes});if err!=nil{t.Fatal(err)}
 changed,err:=CompileRuntime(other,d);if err!=nil||changed.Version()==m.Version(){t.Fatal("projection not bound")}
 raw:=m.Canonical();raw[0]='x'
 if string(m.Canonical())!=golden{t.Fatal("manifest aliases output")}
 restored,err:=RestoreRuntime(s,"tenant",m.Version(),m.Canonical());if err!=nil||!bytes.Equal(restored.Canonical(),m.Canonical()){t.Fatalf("restore: %v",err)}
 if _,err:=RestoreRuntime(other,"tenant",m.Version(),m.Canonical());err==nil{t.Fatal("wrong projection accepted")}
 if _,err:=RestoreRuntime(s,"other",m.Version(),m.Canonical());err==nil{t.Fatal("wrong tenant accepted")}
 if _,err:=RestoreRuntime(s,"tenant","runtime-"+contentVersion([]byte("wrong")),m.Canonical());err==nil{t.Fatal("wrong digest accepted")}
 for _,raw:=range [][]byte{append([]byte(" "),m.Canonical()...),[]byte(strings.Replace(golden,`"key_id":`,`"unknown":1,"key_id":`,1)),[]byte(strings.Replace(golden,`"key_id":"key"`,`"key_id":"other","key_id":"key"`,1)),[]byte(strings.Repeat(" ",MaxRuntimeBytes+1))}{
  if _,err:=RestoreRuntime(s,"tenant","runtime-"+contentVersion(raw),raw);err==nil{t.Fatal("noncanonical input accepted")}
 }
}

func TestRuntimeManifestRejectsUnsupportedInput(t *testing.T){
 s,d:=runtimeFixture(t)
 for _,change:=range []func(*RuntimeDraft){
  func(d *RuntimeDraft){d.CredentialRevision=""},
  func(d *RuntimeDraft){d.Endpoint="http://example.com:8080/bid"},
  func(d *RuntimeDraft){d.Endpoint="http://127.0.0.1:8080/bid?secret=value"},
  func(d *RuntimeDraft){d.Endpoint="http://127.0.0.1:8080/bid?"},
  func(d *RuntimeDraft){d.Admission=0},
  func(d *RuntimeDraft){d.Fanout=65},
  func(d *RuntimeDraft){d.DemandTimeout=2*time.Second},
  func(d *RuntimeDraft){d.DBTimeout=0},
 }{x:=d;change(&x);if _,err:=CompileRuntime(s,x);err==nil{t.Fatal("unsupported runtime input accepted")}}
 multi,err:=Compile(fixture());if err!=nil{t.Fatal(err)}
 if _,err:=CompileRuntime(multi,d);err==nil{t.Fatal("unsupported multi-adapter config accepted")}
 var installer PolicyInstaller
 if _,err:=installer.InstallVerified(context.Background(),&RuntimeManifest{},s);err==nil{t.Fatal("unverified manifest accepted")}
}

func TestRuntimeManifestProducerKeyContract(t *testing.T){
 s,d:=runtimeFixture(t)
 for _,key:=range []string{"producer.v1","producer:v1","bad key","é",strings.Repeat("a",65),""}{
  x:=d;x.KeyID=key
  if _,err:=CompileRuntime(s,x);err==nil{t.Fatal("unloadable producer key accepted")}
 }
 for _,key:=range []string{"producer-1_A",strings.Repeat("a",64)}{
  x:=d;x.KeyID=key
  m,err:=CompileRuntime(s,x);if err!=nil{t.Fatal(err)}
  got,err:=m.Draft(s,s.TenantID(),m.Version())
  if err!=nil||got!=x{t.Fatalf("draft restoration mismatch: %v",err)}
  if _,err:=m.Draft(s,s.TenantID(),"runtime-"+contentVersion([]byte("wrong")));err==nil{t.Fatal("wrong expected runtime identity accepted")}
 }
}
