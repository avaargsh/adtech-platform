package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
		"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/lib/pq"
)

func TestPostgresStaleClaimResolution(t *testing.T) {
	if os.Getenv("ADTECH_CLAIM_RESOLUTION_TEST") != "1" { t.Skip("explicit disposable claim resolution integration required") }
	ctx,cancel := context.WithTimeout(context.Background(),60*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" { t.Fatalf("missing %s",key) }
		db,err := sql.Open("postgres",dsn)
		if err != nil { t.Fatal(err) }
		t.Cleanup(func(){ db.Close() })
		if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
		return db
	}
	writerDB,readerDB,publisherDB,controllerDB := open("ADTECH_PROJECTION_WRITER_DSN"),open("ADTECH_PROJECTION_READER_DSN"),open("ADTECH_PROJECTION_PUBLISHER_DSN"),open("ADTECH_PROJECTION_CONTROLLER_DSN")
	rwDB,rrDB,ackDB,actDB := open("ADTECH_RUNTIME_WRITER_DSN"),open("ADTECH_RUNTIME_READER_DSN"),open("ADTECH_RUNTIME_ACK_DSN"),open("ADTECH_RUNTIME_ACTIVATOR_DSN")
	source,cutoverDB,trader := open("ADTECH_POLICY_INSTALL_ADMIN_DSN"),open("ADTECH_ADMISSION_PROJECTOR_DSN"),open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	delivery := open("ADTECH_POLICY_DELIVERY_DSN")
	legacy := open("ADTECH_POLICY_GATEWAY_TRADER_DSN")
	history,err:=decision.NewHistoricalReader(open("ADTECH_HISTORICAL_READER_DSN"))
	if err!=nil{t.Fatal(err)}
	installerDB,verifierDB := open("ADTECH_POLICY_INSTALLER_DSN"),open("ADTECH_POLICY_VERIFIER_DSN")
	writer,_ := configsnapshot.NewRegistryWriter(writerDB)
	reader,_ := configsnapshot.NewRegistryReader(readerDB)
	publisher,_ := configsnapshot.NewPublisher(publisherDB)
	rw,_ := configsnapshot.NewRuntimeRegistryWriter(rwDB)
	rr,_ := configsnapshot.NewRuntimeRegistryReader(rrDB)
	installer,_ := configsnapshot.NewPolicyInstaller(installerDB)
	verifier,_ := configsnapshot.NewPolicyVerifier(verifierDB)
	controller,err := configsnapshot.NewProjectionReconciler(controllerDB,reader,installer,verifier)
	if err != nil { t.Fatal(err) }
	acker,_ := configsnapshot.NewRuntimePreparationAcker(ackDB)
	activator,err := configsnapshot.NewRuntimeActivator(actDB,rr)
	if err != nil { t.Fatal(err) }
	cutover,err := decision.NewEpochProjector(cutoverDB)
	if err != nil { t.Fatal(err) }
	advance:=func(tenant string,generation,expected int64)error{return ProjectEffectiveSourceEpoch(ctx,tenant,generation,expected,rr,cutover)}
	const tenant = "stale-claim-resolution-go"
	const worker = "worker-fence-1"
	const peer = "worker-fence-2"
	peerTrader:=open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	var sourceName,controlName string
	if err:=source.QueryRowContext(ctx,"SELECT current_database()").Scan(&sourceName);err!=nil{t.Fatal(err)}
	if err:=rrDB.QueryRowContext(ctx,"SELECT current_database()").Scan(&controlName);err!=nil{t.Fatal(err)}
	if sourceName==controlName{t.Fatal("expected independent source and control databases")}
	if _,err := source.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)",tenant); err != nil { t.Fatal(err) }

	mock,err := MockDSP("USD","0.000101")
	if err != nil { t.Fatal(err) }
	var calls atomic.Int32
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request) {
		calls.Add(1)
		mock.ServeHTTP(w,r)
	}))
	defer dsp.Close()
	s,draft := policyManifestFixture(t,tenant,dsp.URL+"/bid")
	draft.DemandTimeout = time.Second
	m,err := configsnapshot.CompileRuntime(s,draft)
	if err != nil { t.Fatal(err) }
	if err := writer.Put(ctx,s); err != nil { t.Fatal(err) }
	if err := rw.Put(ctx,m,s); err != nil { t.Fatal(err) }
	stage := func(gen int64,publishOp string) (*StagedWorkerRuntime,*StagedWorkerRuntime) {
		t.Helper()
		if got,err := publisher.Request(ctx,publishOp,gen-1,s); err != nil || got != gen { t.Fatalf("publication %d %v",got,err) }
		if err := controller.ReconcileRegistered(ctx,tenant,gen,s.Version(),m.Version(),rr); err != nil { t.Fatal(err) }
		p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,gen,rr,reader,verifier,func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){
			return CredentialMaterial{Reference:ref,Secret:[]byte(strings.Repeat("x",32))},nil
		})
		if err!=nil{t.Fatal(err)}
		if gen==1 {
			if wrong,err:=p.BuildAndStageClaimedWorkerRuntime(ctx,"wrong-role-worker",acker,legacy,delivery);err==nil||wrong!=nil{t.Fatal("legacy trader staged as fenced")}
			if _,found,err:=rr.CurrentPreparationACK(ctx,tenant,"wrong-role-worker");err!=nil||found{t.Fatalf("wrong role ACK %v %v",found,err)}
		}
		staged,err:=p.BuildAndStageClaimedWorkerRuntime(ctx,worker,acker,trader,delivery)
		if err!=nil||staged==nil{t.Fatalf("build and ACK fenced worker: %v",err)}
		stagedPeer,err:=p.BuildAndStageClaimedWorkerRuntime(ctx,peer,acker,peerTrader,delivery)
		if err!=nil||stagedPeer==nil{t.Fatalf("build peer: %v",err)}
		return staged,stagedPeer
	}
	activate := func(gen int64,op string) error {
		a:=configsnapshot.RuntimeActivation{Generation:gen,ExpectedEffectiveGeneration:gen-1,OperationID:op,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),WorkerIDs:[]string{peer,worker}}
		return activator.Activate(ctx,tenant,a)
	}
	gate,err:=NewSourceFencedEffectiveAuctionGate(tenant,worker,rr,2*time.Second)
	if err!=nil{t.Fatal(err)}
	router,err:=NewSourceFencedEffectivePolicyAuctionRouter(8,history,rr,trader,delivery,gate)
	if err!=nil{t.Fatal(err)}
	peerGate,err:=NewSourceFencedEffectiveAuctionGate(tenant,peer,rr,2*time.Second)
	if err!=nil{t.Fatal(err)}
	peerRouter,err:=NewSourceFencedEffectivePolicyAuctionRouter(8,history,rr,peerTrader,delivery,peerGate)
	if err!=nil{t.Fatal(err)}
	legacyGate,err:=NewEffectiveAuctionGate(tenant,worker,rr,time.Second)
	if err!=nil{t.Fatal(err)}
	if h,err:=NewSourceFencedEffectivePolicyAuctionRouter(8,history,rr,trader,delivery,legacyGate);err==nil||h!=nil{t.Fatal("legacy gate accepted by fenced router")}
	type response struct {
		Status string `json:"status"`
		Authorization string `json:"authorization_id"`
		Authorized bool `json:"delivery_authorized"`
		Price int64 `json:"price_micro_cpm"`
	}
	send := func(h http.Handler,id string) *httptest.ResponseRecorder {
		req:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		req.Header.Set("Content-Type","application/json")
		w:=httptest.NewRecorder()
		h.ServeHTTP(w,req)
		return w
	}
	grant := func(w *httptest.ResponseRecorder) response {
		t.Helper()
		var r response
		if w.Code!=http.StatusOK || json.Unmarshal(w.Body.Bytes(),&r)!=nil || r.Status!="DELIVERY_AUTHORIZED" || !r.Authorized || r.Authorization=="" || r.Price!=101 { t.Fatalf("no grant: %d %s",w.Code,w.Body.String()) }
		return r
	}
	deny := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code!=http.StatusServiceUnavailable { t.Fatalf("unexpected stale response %d %s",w.Code,w.Body.String()) }
	}

	resolverDB,peerResolverDB:=open("ADTECH_CLAIM_RESOLVER_DSN"),open("ADTECH_CLAIM_RESOLVER_DSN")
	peerResolverDB.SetMaxOpenConns(1)
	auditor,err:=decision.NewFirstAttemptAuditReader(open("ADTECH_FIRST_ATTEMPT_AUDIT_DSN"));if err!=nil{t.Fatal(err)}
	observerDB:=open("ADTECH_ADMISSION_OBSERVER_DSN")
	observer,err:=decision.NewAdmissionObserver(ctx,observerDB,tenant);if err!=nil{t.Fatal(err)}
	if _,err:=decision.NewAdmissionObserver(ctx,resolverDB,tenant);err==nil{t.Fatal("resolution writer accepted as observer")}
	observe:=func(id string,want decision.AdmissionState,head,claim,closed int64) decision.AdmissionObservation{
		t.Helper()
		o,err:=observer.Lookup(ctx,id,"i",auction.Request{Currency:"USD",Floor:1})
		if err!=nil||o.State!=want||o.SourceGeneration!=head||o.ClaimGeneration!=claim||o.ClosedGeneration!=closed||o.ClaimedAt.IsZero()||o.ClaimRuntime!=m.Version(){
			t.Fatalf("observation %s %+v %v",id,o,err)
		}
		if (want==decision.AdmissionCommittedNoFill||want==decision.AdmissionCommittedWinner||want==decision.AdmissionSealedNoDelivery)&&o.DecisionRuntime!=m.Version(){t.Fatal("decision runtime mismatch")}
		return o
	}
	backlog:=func(want ...string){
		t.Helper()
		var cutoff time.Time
		if err:=source.QueryRowContext(ctx,"SELECT clock_timestamp()").Scan(&cutoff);err!=nil{t.Fatal(err)}
		rows,err:=observer.OldestUnresolved(ctx,cutoff,100)
		if err!=nil||len(rows)!=len(want){t.Fatalf("backlog %+v %v want %v",rows,err,want)}
		for _,id:=range want {
			found:=false
			for _,row:=range rows{if row.AuctionID==id&&row.Observation.ClosedGeneration==0{found=true}}
			if !found{t.Fatalf("missing unresolved %s",id)}
		}
	}
	auditState:=func(id string,want decision.FirstAttemptAuditState){
		t.Helper()
		page,err:=auditor.List(ctx,decision.FirstAttemptAuditQuery{TenantID:tenant,Limit:10,State:want})
		if err!=nil{t.Fatal(err)}
		for _,entry:=range page.Entries{if entry.Key.AuctionID==id&&entry.State==want{return}}
		t.Fatalf("missing audit state %s for %s",want,id)
	}
	resolver,err:=decision.NewClaimResolver(resolverDB);if err!=nil{t.Fatal(err)}
	peerResolver,err:=decision.NewClaimResolver(peerResolverDB);if err!=nil{t.Fatal(err)}
	sqlState:=func(err error,want string){
		t.Helper()
		var e *pq.Error
		if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("want SQLSTATE %s got %v",want,err)}
	}
	// All source operations use precisely the original request and runtime.
	request:=func(id string)decision.Request{return decision.Request{TenantID:tenant,AuctionID:id,ImpressionID:"i",ConfigVersion:m.Version(),Auction:auction.Request{Currency:"USD",Floor:1}}}
	intent:=func(id,op string)decision.StaleClaimResolution{
		return decision.StaleClaimResolution{Request:request(id),ClaimGeneration:1,ExpectedSourceGeneration:2,OperationID:op}
	}
	expect:=func(s *decision.ClaimResolver,in decision.StaleClaimResolution,want decision.Resolution){
		t.Helper()
		got,err:=s.Resolve(ctx,in)
		if err!=nil||got!=want{t.Fatalf("resolution %q %v want %q",got,err,want)}
	}
	noFill:=func(w *httptest.ResponseRecorder){
		t.Helper()
		var r response
		if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&r)!=nil||r.Status!="NO_FILL"||r.Authorized||r.Authorization!=""{t.Fatalf("not terminal no delivery %d %s",w.Code,w.Body.String())}
	}
	one,onePeer:=stage(1,"desired-one")
	if err:=activate(1,"effective-one");err!=nil{t.Fatal(err)}
	if err:=advance(tenant,1,0);err!=nil{t.Fatal(err)}
	if err:=gate.Adopt(ctx,one);err!=nil{t.Fatal(err)}
	if err:=peerGate.Adopt(ctx,onePeer);err!=nil{t.Fatal(err)}
	first:=grant(send(router,"first"))
	old,err:=decision.NewFencedStore(trader,tenant,1,m.Version(),worker);if err!=nil{t.Fatal(err)}
	claim,err:=old.Claim(ctx,request("stranded"));if err!=nil||claim==nil{t.Fatalf("stranded claim %v",err)}
	natural,err:=old.Claim(ctx,request("natural-no-fill"));if err!=nil||natural==nil{t.Fatalf("natural claim %v",err)}
	if result,err:=old.Commit(ctx,natural,nil);err!=nil||result.Winner!=nil{t.Fatalf("natural no-fill %v",err)}
	deny(send(peerRouter,"stranded"))
	auditState("stranded",decision.FirstAttemptUnresolved)
	auditState("natural-no-fill",decision.FirstAttemptCommittedNoFill)
	observe("first",decision.AdmissionCommittedWinner,1,1,0)
	observe("natural-no-fill",decision.AdmissionCommittedNoFill,1,1,0)
	original:=observe("stranded",decision.AdmissionUnresolvedCurrent,1,1,0)
	backlog("stranded")
	if calls.Load()!=1{t.Fatal("unresolved retry reached demand")}
	in:=intent("stranded","seal-stranded")
	if got,err:=resolver.Resolve(ctx,in);err==nil||got!=""{t.Fatal("current claim resolved before source cutover")}
	// The control plane alone is insufficient even at identical runtime digest.
	two,twoPeer:=stage(2,"desired-two")
	if err:=activate(2,"effective-two");err!=nil{t.Fatal(err)}
	if err:=gate.Adopt(ctx,two);err!=nil{t.Fatal(err)}
	if err:=peerGate.Adopt(ctx,twoPeer);err!=nil{t.Fatal(err)}
	if _,err:=resolver.Resolve(ctx,in);err==nil{t.Fatal("control-only change resolved source claim")}
	if err:=advance(tenant,2,1);err!=nil{t.Fatal(err)}
	if got:=observe("stranded",decision.AdmissionUnresolvedStale,2,1,0);!got.ClaimedAt.Equal(original.ClaimedAt){t.Fatal("claim insertion time changed")}
	// A previous positive claim can never commit after independent source cutover.
	_,err=old.Commit(ctx,claim,nil);sqlState(err,"40001")

	// Existing canonical outcomes are preserved; no resolution receipt created.
	expect(resolver,intent("first","inspect-first"),decision.AlreadyCommitted)
	expect(resolver,intent("natural-no-fill","inspect-natural"),decision.AlreadyCommitted)
	if got:=grant(send(peerRouter,"first"));got!=first{t.Fatal("existing winner changed")}
	noFill(send(peerRouter,"natural-no-fill"))
	bad:=in;bad.Request.Auction.Floor=2
	_,err=resolver.Resolve(ctx,bad);sqlState(err,"23505")
	bad=in;bad.Request.ConfigVersion="runtime-sha256:"+strings.Repeat("0",64)
	_,err=resolver.Resolve(ctx,bad);sqlState(err,"23505")
	bad=in;bad.ExpectedSourceGeneration=3
	_,err=resolver.Resolve(ctx,bad);sqlState(err,"40001")
	_,err=resolver.Resolve(ctx,intent("missing","missing-claim"));sqlState(err,"23514")
	for _,pool:=range []*sql.DB{source,trader,cutoverDB,legacy,observerDB}{
		wrong,err:=decision.NewClaimResolver(pool);if err!=nil{t.Fatal(err)}
		if got,err:=wrong.Resolve(ctx,in);err==nil||got!=""{t.Fatal("unsafe resolution pool accepted")}
	}
	// Grant drift on the disposable resolver login must fail the same-session
	// capability check before any terminal decision can be inserted.
	if _,err:=source.ExecContext(ctx,"GRANT SELECT(token_digest) ON adtech_budget.auction_admission_claim TO adtech_admission_resolver_test");err!=nil{t.Fatal(err)}
	got,driftErr:=resolver.Resolve(ctx,in)
	if _,err:=source.ExecContext(ctx,"REVOKE SELECT(token_digest) ON adtech_budget.auction_admission_claim FROM adtech_admission_resolver_test");err!=nil{t.Fatal(err)}
	if driftErr==nil||got!=""{t.Fatal("resolver with direct column privilege accepted")}
	if _,err:=source.ExecContext(ctx,"GRANT adtech_budget_admission_projector TO adtech_admission_resolver_test");err!=nil{t.Fatal(err)}
	got,driftErr=resolver.Resolve(ctx,in)
	if _,err:=source.ExecContext(ctx,"REVOKE adtech_budget_admission_projector FROM adtech_admission_resolver_test");err!=nil{t.Fatal(err)}
	if driftErr==nil||got!=""{t.Fatal("mixed resolver accepted")}
	if _,err:=source.ExecContext(ctx,"GRANT EXECUTE ON FUNCTION adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text) TO adtech_admission_resolver_test WITH GRANT OPTION");err!=nil{t.Fatal(err)}
	got,driftErr=resolver.Resolve(ctx,in)
	if _,err:=source.ExecContext(ctx,"REVOKE EXECUTE ON FUNCTION adtech_budget.resolve_stale_auction_claim(text,text,text,text,bigint,text,bigint,bigint,text) FROM adtech_admission_resolver_test");err!=nil{t.Fatal(err)}
	if driftErr==nil||got!=""{t.Fatal("resolver with grant option accepted")}
	const callSQL="SELECT adtech_budget.resolve_stale_auction_claim($1,$2,$3,$4,$5,$6,$7,$8,$9)"
	a:=[]any{tenant,"stranded","i","USD",int64(1),m.Version(),int64(1),int64(2),"tentative-seal"}
	// Existing observer must fail closed on privilege drift in its actual
	// checked-out session, not merely the session used for construction.
	for _, drift := range []struct{ grant, restore string }{
		{"GRANT SELECT(token_digest) ON adtech_budget.auction_admission_claim TO adtech_admission_observer_test",
		 "REVOKE SELECT(token_digest) ON adtech_budget.auction_admission_claim FROM adtech_admission_observer_test"},
		{"GRANT EXECUTE ON FUNCTION adtech_budget.observe_auction_admission(text,text,text,text,bigint) TO adtech_admission_observer_test WITH GRANT OPTION",
		 "REVOKE EXECUTE ON FUNCTION adtech_budget.observe_auction_admission(text,text,text,text,bigint) FROM adtech_admission_observer_test"},
		{"REVOKE EXECUTE ON FUNCTION adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer) FROM adtech_budget_admission_observer",
		 "GRANT EXECUTE ON FUNCTION adtech_budget.list_unresolved_auction_admissions(text,timestamptz,integer) TO adtech_budget_admission_observer"},
	}{
		if _,err:=source.ExecContext(ctx,drift.grant);err!=nil{t.Fatal(err)}
		badObservation,observerErr:=observer.Lookup(ctx,"stranded","i",auction.Request{Currency:"USD",Floor:1})
		badSample,sampleErr:=observer.OldestUnresolved(ctx,time.Now(),100)
		if _,err:=source.ExecContext(ctx,drift.restore);err!=nil{t.Fatal(err)}
		if observerErr==nil||badObservation.State!=""||sampleErr==nil||badSample!=nil{t.Fatal("observer accepted post-construction privilege drift")}
		observe("stranded",decision.AdmissionUnresolvedStale,2,1,0)
	}
	var prohibited string
	err=resolverDB.QueryRowContext(ctx,"SELECT state FROM adtech_budget.observe_auction_admission($1,$2,$3,$4,$5)",tenant,"stranded","i","USD",int64(1)).Scan(&prohibited);sqlState(err,"42501")
	// An aborted transaction must not leave a decision OR a receipt.
	tx,err:=resolverDB.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead});if err!=nil{t.Fatal(err)}
	var outcome string
	err=tx.QueryRowContext(ctx,callSQL,a...).Scan(&outcome)
	tx.Rollback();sqlState(err,"25001")
	tx,err=resolverDB.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{t.Fatal(err)}
	defer tx.Rollback()
	if err:=tx.QueryRowContext(ctx,callSQL,a...).Scan(&outcome);err!=nil||outcome!=string(decision.SealedNoDelivery){t.Fatalf("tentative seal %q %v",outcome,err)}
	var pid,holder int
	if err:=tx.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&holder);err!=nil{t.Fatal(err)}
	if err:=peerResolverDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&pid);err!=nil{t.Fatal(err)}
	var count int
	if err:=source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.auction_admission_resolution WHERE tenant_id=$1",tenant).Scan(&count);err!=nil||count!=0{t.Fatalf("uncommitted receipt visible %d %v",count,err)}
	// History must not see tentative terminal resolution.
	hreq:=decision.HistoricalRequest{TenantID:tenant,AuctionID:"stranded",ImpressionID:"i",Auction:auction.Request{Currency:"USD",Floor:1}}
	if _,found,err:=history.Lookup(ctx,hreq);err!=nil||found{t.Fatalf("tentative decision visible %v %v",found,err)}
	auditState("stranded",decision.FirstAttemptUnresolved)
	if got:=observe("stranded",decision.AdmissionUnresolvedStale,2,1,0);!got.ClaimedAt.Equal(original.ClaimedAt){t.Fatal("claim insertion time changed")}
	backlog("stranded")
	type result struct{out decision.Resolution;err error}
	waiter:=make(chan result,1)
	go func(){out,err:=peerResolver.Resolve(ctx,in);waiter<-result{out,err}}()
	// Observe the actual backend waiting on the tentative source lock.
	deadline:=time.Now().Add(5*time.Second)
	for {
		var blocked bool
		if err:=source.QueryRowContext(ctx,"SELECT $1=ANY(pg_blocking_pids($2))",holder,pid).Scan(&blocked);err!=nil{t.Fatal(err)}
		if blocked{break}
		select{case r:=<-waiter:t.Fatalf("resolution did not wait for source lock %v %v",r.out,r.err);default:}
		if time.Now().After(deadline){t.Fatal("resolver never blocked on source transaction")}
		time.Sleep(10*time.Millisecond)
	}
	if err:=tx.Rollback();err!=nil{t.Fatal(err)}
	select{
	case r:=<-waiter:
		if r.err!=nil||r.out!=decision.SealedNoDelivery{t.Fatalf("resolution after rollback %v %v",r.out,r.err)}
	case <-ctx.Done():t.Fatal(ctx.Err())
	}
	// Treat the result as an uncertain/lost ACK, then query using a fresh
	// session and EXACT operation identity, never re-acquire or run demand.
	expect(resolver,in,decision.SealedNoDelivery)
	auditState("stranded",decision.FirstAttemptSealedNoDelivery)
	auditState("natural-no-fill",decision.FirstAttemptCommittedNoFill)
	auditState("first",decision.FirstAttemptCommittedWinner)
	if got:=observe("stranded",decision.AdmissionSealedNoDelivery,2,1,2);!got.ClaimedAt.Equal(original.ClaimedAt){t.Fatal("sealed claim identity changed")}
	observe("natural-no-fill",decision.AdmissionCommittedNoFill,2,1,0)
	observe("first",decision.AdmissionCommittedWinner,2,1,0)
	backlog()
	bad=in;bad.OperationID="changed-operation"
	_,err=resolver.Resolve(ctx,bad);sqlState(err,"23505")
	bad=in;bad.ExpectedSourceGeneration=3
	_,err=resolver.Resolve(ctx,bad);sqlState(err,"23505")
	_,err=resolver.Resolve(ctx,intent("first","seal-stranded"));sqlState(err,"23505")
	if _,err:=old.Commit(ctx,claim,nil);err==nil{t.Fatal("stale owner committed after seal")}
	noFill(send(router,"stranded"))
	noFill(send(peerRouter,"stranded"))
	if calls.Load()!=1{t.Fatal("terminal recovery invoked demand")}
	next,err:=decision.NewFencedStore(peerTrader,tenant,2,m.Version(),peer);if err!=nil{t.Fatal(err)}
	if c,err:=next.Claim(ctx,request("stranded"));err!=nil||c!=nil{t.Fatalf("sealed request claimed again %v",err)}
	fresh,err:=next.Claim(ctx,request("fresh-unresolved"));if err!=nil||fresh==nil{t.Fatalf("new claim %v",err)}
	pending:=decision.StaleClaimResolution{Request:request("fresh-unresolved"),ClaimGeneration:2,ExpectedSourceGeneration:3,OperationID:"unadvanced"}
	_,err=resolver.Resolve(ctx,pending);sqlState(err,"40001")
	// Exact replay stays valid even after a later same-digest source epoch;
	// a different operation or new expected generation cannot replace it.
	three,threePeer:=stage(3,"desired-three")
	if err:=activate(3,"effective-three");err!=nil{t.Fatal(err)}
	if err:=advance(tenant,3,2);err!=nil{t.Fatal(err)}
	if err:=gate.Adopt(ctx,three);err!=nil{t.Fatal(err)}
	if err:=peerGate.Adopt(ctx,threePeer);err!=nil{t.Fatal(err)}
	expect(peerResolver,in,decision.SealedNoDelivery)
	if got:=observe("stranded",decision.AdmissionSealedNoDelivery,3,1,2);!got.ClaimedAt.Equal(original.ClaimedAt){t.Fatal("sealed claim changed after cutover")}
	observe("fresh-unresolved",decision.AdmissionUnresolvedStale,3,2,0)
	backlog("fresh-unresolved")
	noFill(send(peerRouter,"stranded"))
	if got:=grant(send(router,"first"));got!=first{t.Fatal("original grant changed")}
	// Same trusted request key, changed request parameters fail closed.
	conflict:=hreq;conflict.Auction.Floor=2
	if _,_,err:=history.Lookup(ctx,conflict);err==nil{t.Fatal("sealed request identity conflict hidden")}
	// A privileged, disposable negative fixture attempts to attach a seal to
	// an existing winner. SQL must reject the inconsistent receipt rather
	// than expose sealed non-delivery. Roll back the entire fixture.
	badReceipt,err:=source.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{t.Fatal(err)}
	defer badReceipt.Rollback()
	if _,err:=badReceipt.ExecContext(ctx,"INSERT INTO adtech_budget.auction_admission_resolution(tenant_id,auction_id,impression_id,claim_generation,closed_generation,operation_id,reason) VALUES($1,'first','i',1,2,'invalid-seal-fixture','STALE_UNRESOLVED')",tenant);err!=nil{t.Fatal(err)}
	_,err=badReceipt.ExecContext(ctx,"SELECT * FROM adtech_budget.observe_auction_admission($1,'first','i','USD',1)",tenant)
	sqlState(err,"23514")
	if err:=badReceipt.Rollback();err!=nil{t.Fatal(err)}
	observe("first",decision.AdmissionCommittedWinner,3,1,0)
	var epochs,claims,decisions,grants,reservations,reserved,consumed,journal,drift,receipts int64
	err=source.QueryRowContext(ctx,`SELECT
	  (SELECT count(*) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1),
	  reserved_nano,consumed_nano,
	  (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.reconciliation_violations),
	  (SELECT count(*) FROM adtech_budget.auction_admission_resolution WHERE tenant_id=$1 AND auction_id='stranded' AND operation_id='seal-stranded' AND claim_generation=1 AND closed_generation=2 AND reason='STALE_UNRESOLVED')
	  FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&epochs,&claims,&decisions,&grants,&reservations,&reserved,&consumed,&journal,&drift,&receipts)
	if err!=nil||epochs!=3||claims!=4||decisions!=3||grants!=1||reservations!=1||reserved!=101||consumed!=0||journal!=0||drift!=0||receipts!=1||calls.Load()!=1{t.Fatalf("epochs=%d claims=%d decisions=%d grants=%d reservations=%d reserved=%d consumed=%d journal=%d drift=%d receipts=%d calls=%d %v",epochs,claims,decisions,grants,reservations,reserved,consumed,journal,drift,receipts,calls.Load(),err)}
	if err:=source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.auction_admission_resolution WHERE tenant_id=$1",tenant).Scan(&count);err!=nil||count!=1{t.Fatalf("unexpected resolution count %d %v",count,err)}
	_,err=source.ExecContext(ctx,"UPDATE adtech_budget.auction_admission_resolution SET operation_id='changed' WHERE tenant_id=$1",tenant);sqlState(err,"23514")
	_,err=observerDB.ExecContext(ctx,"SELECT * FROM adtech_budget.auction_admission_resolution");sqlState(err,"42501")
	_,err=observerDB.ExecContext(ctx,callSQL,a...);sqlState(err,"42501")
	_,err=resolverDB.ExecContext(ctx,"SELECT * FROM adtech_budget.observe_auction_admission($1,'stranded','i','USD',1)",tenant);sqlState(err,"42501")
	t.Log("PASS: explicit stale claim seal, real blocked resolver/rollback, exact lost-ACK replay, narrow/broad audit agreement, post-construction observer ACL drift, pinned closure generation, old worker rejection, canonical history and no new financial effects")
}
