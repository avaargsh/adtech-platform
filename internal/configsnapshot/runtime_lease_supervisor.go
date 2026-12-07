package configsnapshot

import (
 "context"
 "errors"
 "sync"
 "time"
)

// WorkerLeaseRenewer is a trusted controller capability, never a worker login.
type WorkerLeaseRenewer interface {
 Renew(context.Context, WorkerLeaseKey, int64, time.Duration) (int64,error)
}

// WorkerLeaseSupervisor renews an already-issued lease in a single-use
// lifecycle. Ready is a conservative local observation, never a substitute
// for independent database readback or a source-side transaction fence.
type WorkerLeaseSupervisor struct {
 key WorkerLeaseKey
 renewer WorkerLeaseRenewer
 initialRevision int64
 ttl, interval, timeout time.Duration
 mu sync.Mutex
 started, stopped bool
 ctx context.Context
 validUntil time.Time
}

func NewWorkerLeaseSupervisor(key WorkerLeaseKey,renewer WorkerLeaseRenewer,revision int64,ttl,interval,timeout time.Duration)(*WorkerLeaseSupervisor,error){
 if !key.valid()||renewer==nil||revision<=0||revision==1<<63-1{return nil,errors.New("invalid lease supervisor identity")}
 if _,err:=leaseTTL(ttl);err!=nil{return nil,err}
 if interval<=0||interval>ttl/3||timeout<=0||timeout>interval{return nil,errors.New("invalid lease renewal cadence")}
 return &WorkerLeaseSupervisor{key:key,renewer:renewer,initialRevision:revision,ttl:ttl,interval:interval,timeout:timeout},nil
}

func(s *WorkerLeaseSupervisor) Ready(key WorkerLeaseKey)bool{
 if s==nil||key!=s.key{return false}
 s.mu.Lock();defer s.mu.Unlock()
 return s.started&&!s.stopped&&s.ctx.Err()==nil&&time.Now().Before(s.validUntil)
}

// Run immediately confirms a renewal, then renews serially. The caller owns
// the process lifecycle and context. A failed/uncertain renewal, missed local
// deadline or cancellation is terminal; no issue, revoke or retry is implicit.
func(s *WorkerLeaseSupervisor) Run(ctx context.Context)error{
 if s==nil{return errors.New("missing lease supervisor")}
 s.mu.Lock()
 if s.started||s.renewer==nil{s.mu.Unlock();return errors.New("lease supervisor already used or invalid")}
 s.started=true;s.ctx=ctx;s.mu.Unlock()
 defer func(){s.mu.Lock();s.stopped=true;s.validUntil=time.Time{};s.mu.Unlock()}()
 revision:=s.initialRevision
 var previous time.Time
 for {
  if err:=ctx.Err();err!=nil{return err}
  start:=time.Now()
  if !previous.IsZero()&&!start.Before(previous){return errors.New("local lease deadline elapsed")}
  if revision==1<<63-1{return errors.New("lease revision exhausted")}
  bounded,cancel:=context.WithTimeout(ctx,s.timeout)
  next,err:=s.renewer.Renew(bounded,s.key,revision,s.ttl)
  late:=bounded.Err();cancel()
  if err!=nil{return err}
  if late!=nil{return late}
  if err:=ctx.Err();err!=nil{return err}
  now:=time.Now();until:=start.Add(s.ttl)
  if next!=revision+1||!now.Before(until)||(!previous.IsZero()&&!now.Before(previous)){return errors.New("invalid or late lease renewal")}
  s.mu.Lock();s.validUntil=until;s.mu.Unlock()
  revision=next;previous=until
  timer:=time.NewTimer(s.interval)
  select{case <-ctx.Done():timer.Stop();return ctx.Err();case <-timer.C:}
 }
}
