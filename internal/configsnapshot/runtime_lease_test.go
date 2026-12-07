package configsnapshot

import (
 "context"
 "testing"
 "time"
)

func TestWorkerLeaseInputValidation(t *testing.T){
 key:=WorkerLeaseKey{TenantID:"tenant",Generation:1,WorkerID:"worker.boot-1",LeaseID:"lease-1"}
 if !key.valid(){t.Fatal("valid identity rejected")}
 for _,bad:=range []WorkerLeaseKey{{},{TenantID:"tenant",Generation:0,WorkerID:"w",LeaseID:"l"},{TenantID:"tenant",Generation:1,WorkerID:"w /",LeaseID:"l"},{TenantID:"tenant",Generation:1,WorkerID:"w",LeaseID:""}}{
  if bad.valid(){t.Fatalf("invalid lease key accepted: %+v",bad)}
 }
 for _,ttl:=range []time.Duration{0,-time.Second,time.Millisecond,1500*time.Millisecond,61*time.Second}{
  if _,err:=leaseTTL(ttl);err==nil{t.Fatalf("bad TTL accepted: %v",ttl)}
 }
 for _,ttl:=range []time.Duration{time.Second,60*time.Second}{
  if n,err:=leaseTTL(ttl);err!=nil||n!=int(ttl/time.Second){t.Fatalf("valid TTL rejected: %d %v",n,err)}
 }
 if _,err:=NewWorkerLeaseController(nil);err==nil{t.Fatal("nil controller pool")}
 if _,err:=NewWorkerLeaseReader(nil);err==nil{t.Fatal("nil reader pool")}
 var controller *WorkerLeaseController
 if rev,err:=controller.Issue(context.Background(),key,time.Second);err==nil||rev!=0{t.Fatal("nil controller issued")}
 var reader *WorkerLeaseReader
 if live,err:=reader.Live(context.Background(),key);err==nil||live{t.Fatal("nil reader granted")}
}
