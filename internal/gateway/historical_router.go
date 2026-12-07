package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"

	"github.com/avaargsh/adtech-platform/internal/demand"
)

// HistoricalSelector returns a request-bound replay handler or a clean
// observed absence. Any lookup, conflict or restoration error is not absence.
type HistoricalSelector func(context.Context,demand.Request)(http.Handler,bool,error)

// FirstAuctionSelector is a separately trusted selection authority. The
// router does not derive serving permission from desired state or ACKs.
type FirstAuctionSelector func(context.Context,demand.Request)(http.Handler,error)

// FirstAttemptClaim returns true only for an acknowledged new durable claim.
// A false or uncertain result is not first-auction permission.
type FirstAttemptClaim func(context.Context,demand.Request)(bool,error)

type routerKey struct{ auction, impression string }

// HistoricalFirst is a private, single-tenant synthetic auction dispatcher.
// Bounded admission covers parsing, key waiting, selection and execution.
// The exact-key lock is process-local to this instance, not a distributed
// first-decision lease, source fence, or active-generation authority.
type HistoricalFirst struct {
	historical HistoricalSelector
	first FirstAuctionSelector
	claim FirstAttemptClaim
	slots chan struct{}
	mu sync.Mutex
	active map[routerKey]chan struct{}
}

func NewHistoricalFirst(limit int,historical HistoricalSelector,first FirstAuctionSelector)(*HistoricalFirst,error){
	if limit<1||limit>MaxInFlight||historical==nil||first==nil{return nil,errors.New("invalid historical router configuration")}
	return &HistoricalFirst{historical:historical,first:first,slots:make(chan struct{},limit),active:make(map[routerKey]chan struct{})},nil
}

// NewHistoricalFirstFenced requires a separately trusted one-shot claim
// authority. All participating first-auction callers must use the same
// canonical source authority. History always wins, including after claim.
func NewHistoricalFirstFenced(limit int,historical HistoricalSelector,claim FirstAttemptClaim,first FirstAuctionSelector)(*HistoricalFirst,error){
	if claim==nil{return nil,errors.New("durable first attempt claim required")}
	h,err:=NewHistoricalFirst(limit,historical,first)
	if err!=nil{return nil,err}
	h.claim=claim
	return h,nil
}

// Serialize by immutable decision key, NOT currency/floor (a conflicting
// request must wait and be checked against the first committed decision).
// Active entries are bounded by admission, removed even on handler failure,
// and waiters re-check cancellation and the key after every wakeup.
func(h *HistoricalFirst) acquire(ctx context.Context,req demand.Request)(func(),error){
	key:=routerKey{req.AuctionID,req.ImpressionID}
	for {
		if err:=ctx.Err();err!=nil{return nil,err}
		h.mu.Lock()
		existing:=h.active[key]
		if existing==nil{
			done:=make(chan struct{})
			h.active[key]=done
			h.mu.Unlock()
			return func(){
				h.mu.Lock()
				delete(h.active,key)
				close(done)
				h.mu.Unlock()
			},nil
		}
		h.mu.Unlock()
		select{case <-ctx.Done():return nil,ctx.Err();case <-existing:}
	}
}

func(h *HistoricalFirst) ServeHTTP(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","no-store")
	if r.URL.Path!="/v1/auction"{http.NotFound(w,r);return}
	if r.Method!=http.MethodPost{w.Header().Set("Allow","POST");http.Error(w,"method not allowed",405);return}
	media,_,err:=mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err!=nil||media!="application/json"{http.Error(w,"unsupported media type",415);return}
	if r.ContentLength>MaxRequestBytes{http.Error(w,"request too large",413);return}
	select{
	case h.slots<-struct{}{}:defer func(){<-h.slots}()
	default:http.Error(w,"gateway overloaded",503);return
	}
	if r.Body==nil{http.Error(w,"invalid auction request",400);return}
	body:=http.MaxBytesReader(w,r.Body,MaxRequestBytes)
	defer body.Close()
	raw,err:=io.ReadAll(body)
	if err!=nil{
		var tooLarge *http.MaxBytesError
		if errors.As(err,&tooLarge){http.Error(w,"request too large",413);return}
		http.Error(w,"invalid auction request",400);return
	}
	// Reuse exactly the existing strict gateway decoder; pass the same
	// bounded raw bytes to the selected handler, never synthesize a new key.
	req,err:=decodeRequest(bytes.NewReader(raw))
	if err!=nil{http.Error(w,"invalid auction request",400);return}
	ctx:=r.Context()
	release,err:=h.acquire(ctx,req)
	if err!=nil{http.Error(w,"request canceled or expired",408);return}
	defer release()
	if ctx.Err()!=nil{http.Error(w,"request canceled or expired",408);return}

	handler,found,err:=h.historical(ctx,req)
	if ctx.Err()!=nil{http.Error(w,"request canceled or expired",408);return}
	if err!=nil||found!=(handler!=nil){http.Error(w,"historical auction unavailable",503);return}
	if !found&&h.claim!=nil{
		acquired,claimErr:=h.claim(ctx,req)
		if ctx.Err()!=nil{http.Error(w,"request canceled or expired",408);return}
		if claimErr!=nil{http.Error(w,"first attempt unavailable",503);return}
		// A competing caller may have committed since the first lookup.
		// Re-read even after a successful claim; never dispatch stale absence.
		handler,found,err=h.historical(ctx,req)
		if ctx.Err()!=nil{http.Error(w,"request canceled or expired",408);return}
		if err!=nil||found!=(handler!=nil){http.Error(w,"historical auction unavailable",503);return}
		if !found&&!acquired{http.Error(w,"first attempt already claimed",503);return}
	}
	if !found{
		handler,err=h.first(ctx,req)
		if ctx.Err()!=nil{http.Error(w,"request canceled or expired",408);return}
		if err!=nil||handler==nil{http.Error(w,"first auction unavailable",503);return}
	}
	forward:=r.Clone(ctx)
	forward.Body=io.NopCloser(bytes.NewReader(raw))
	forward.ContentLength=int64(len(raw))
	forward.GetBody=nil
	defer forward.Body.Close()
	handler.ServeHTTP(w,forward)
}
