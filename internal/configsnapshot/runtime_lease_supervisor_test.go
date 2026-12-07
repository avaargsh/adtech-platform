package configsnapshot

import (
 "context"
 "errors"
 "testing"
 "time"
)

type leaseRenewFunc func(context.Context,WorkerLeaseKey,int64,time.Duration)(int64,error)
func(f leaseRenewFunc) Renew(ctx context.Context,k WorkerLeaseKey,r int64,ttl time.Duration)(int64,error){return f(ctx,k,r,ttl)}

func TestWorkerLeaseSupervisorFailStop(t *testing.T){
 key:=WorkerLeaseKey{TenantID:"tenant",Generation:1,WorkerID:"worker.boot-1",LeaseID:"lease-one"}
 second:=make(chan struct{})
 release:=make(chan struct{})
 calls:=0
 renewer:=leaseRenewFunc(func(ctx context.Context,k WorkerLeaseKey,r int64,ttl time.Duration)(int64,error){
  if k!=key||ttl!=time.Second{return 0,errors.New("wrong identity")}
  calls++
  if calls==1&&r==1{return 2,nil}
  if calls!=2||r!=2{return 0,errors.New("wrong revision")}
  close(second)
  select{case <-release:return 0,errors.New("uncertain commit");case <-ctx.Done():return 0,ctx.Err()}
 })
 s,err:=NewWorkerLeaseSupervisor(key,renewer,1,time.Second,150*time.Millisecond,100*time.Millisecond)
 if err!=nil{t.Fatal(err)}
 if s.Ready(key){t.Fatal("ready before renewal")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Second);defer cancel()
 done:=make(chan error,1);go func(){done<-s.Run(ctx)}()
 select{case <-second:case <-ctx.Done():t.Fatal("no renewal")}
 if !s.Ready(key){t.Fatal("confirmed lease not ready")}
 wrong:=key;wrong.Generation++
 if s.Ready(wrong){t.Fatal("other generation ready")}
 close(release)
 select{case err:=<-done:if err==nil{t.Fatal("uncertain renewal succeeded")};case <-ctx.Done():t.Fatal("supervisor did not stop")}
 if s.Ready(key)||calls!=2{t.Fatal("failed supervisor retained readiness or retried")}
 if err:=s.Run(ctx);err==nil{t.Fatal("terminal supervisor restarted")}
}

func TestWorkerLeaseSupervisorRejectsLateAndCanceled(t *testing.T){
 key:=WorkerLeaseKey{TenantID:"tenant",Generation:1,WorkerID:"worker",LeaseID:"lease"}
 for _,mode:=range []string{"late","wrong-revision","canceled"}{
  t.Run(mode,func(t *testing.T){
   calls:=0
   renewer:=leaseRenewFunc(func(ctx context.Context,_ WorkerLeaseKey,r int64,_ time.Duration)(int64,error){
    calls++
    if mode=="late"{<-ctx.Done()}
    if mode=="wrong-revision"{return r+2,nil}
    return r+1,nil
   })
   s,err:=NewWorkerLeaseSupervisor(key,renewer,1,time.Second,20*time.Millisecond,10*time.Millisecond);if err!=nil{t.Fatal(err)}
   ctx,cancel:=context.WithTimeout(context.Background(),time.Second);defer cancel()
   if mode=="canceled"{cancel()}
   if err:=s.Run(ctx);err==nil||s.Ready(key){t.Fatal("invalid authority became ready")}
   want:=1;if mode=="canceled"{want=0}
   if calls!=want{t.Fatalf("calls %d want %d",calls,want)}
  })
 }
 if _,err:=NewWorkerLeaseSupervisor(key,nil,1,time.Second,20*time.Millisecond,10*time.Millisecond);err==nil{t.Fatal("nil renewal authority accepted")}
 if _,err:=NewWorkerLeaseSupervisor(key,leaseRenewFunc(nil),1,time.Second,time.Second,10*time.Millisecond);err==nil{t.Fatal("unsafe cadence accepted")}
}
