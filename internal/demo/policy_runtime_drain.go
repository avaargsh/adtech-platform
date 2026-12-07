package demo

import (
 "context"
 "errors"
 "sync"
)

// runtimeDrain is zero-value ready and terminal once draining begins.
// Entry, final dispatch and drain start serialize on the same mutex.
// Count includes in-flight authority reads and staged handler adoption.
type runtimeDrain struct {
 mu sync.Mutex
 draining bool
 inFlight int
 done chan struct{}
}

func(d *runtimeDrain) enter()bool{
 d.mu.Lock();defer d.mu.Unlock()
 if d.draining{return false}
 d.inFlight++
 return true
}

func(d *runtimeDrain) leave(){
 d.mu.Lock();defer d.mu.Unlock()
 d.inFlight--
 if d.draining&&d.inFlight==0{close(d.done)}
}

func(d *runtimeDrain) status()(bool,int){
 d.mu.Lock();defer d.mu.Unlock()
 return d.draining,d.inFlight
}

func(d *runtimeDrain) begin()<-chan struct{}{
 d.mu.Lock();defer d.mu.Unlock()
 if !d.draining{
  d.draining=true;d.done=make(chan struct{})
  if d.inFlight==0{close(d.done)}
 }
 return d.done
}

// Drain permanently stops admission to this gate and waits for all entered
// operations to leave. Cancellation only bounds waiting, never reopens the
// gate or cancels an already dispatched handler. History-first replay is
// outside this gate; listener shutdown and source revocation are separate.
func(g *EffectiveAuctionGate) Drain(ctx context.Context)error{
 if g==nil{return errors.New("missing effective auction gate")}
 done:=g.drain.begin()
 select{case <-done:return nil;default:}
 select{case <-done:return nil;case <-ctx.Done():return ctx.Err()}
}

// DrainStatus reports whether admission is closed and the number of active
// gate operations (including preflight and adoption). It is observational.
func(g *EffectiveAuctionGate) DrainStatus()(bool,int){
 if g==nil{return true,0}
 return g.drain.status()
}
