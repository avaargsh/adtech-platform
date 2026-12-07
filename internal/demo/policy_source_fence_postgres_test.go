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

func TestPostgresSourceDecisionFence(t *testing.T) {
	if os.Getenv("ADTECH_SOURCE_FENCE_TEST") != "1" { t.Skip("explicit disposable two-database fence integration required") }
	ctx,cancel := context.WithTimeout(context.Background(),45*time.Second)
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
	source,cutoverDB,trader := open("ADTECH_POLICY_INSTALL_ADMIN_DSN"),open("ADTECH_SOURCE_CUTOVER_DSN"),open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	delivery := open("ADTECH_POLICY_DELIVERY_DSN")
	legacy := open("ADTECH_POLICY_GATEWAY_TRADER_DSN")
	history,err:=decision.NewHistoricalReader(open("ADTECH_HISTORICAL_READER_DSN"))
	if err!=nil{t.Fatal(err)}
	installerDB,verifierDB := open("ADTECH_POLICY_INSTALLER_DSN"),open("ADTECH_POLICY_VERIFIER_DSN")
	code := func(err error,want string) {
		t.Helper()
		var e *pq.Error
		if !errors.As(err,&e) || string(e.Code)!=want { t.Fatalf("SQLSTATE want %s: %v",want,err) }
	}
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
	cutover,err := configsnapshot.NewSourceDecisionFence(cutoverDB,rr)
	if err != nil { t.Fatal(err) }
	const tenant = "source-decision-fence-go"
	const worker = "worker-fence-1"
	if _,err := source.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)",tenant); err != nil { t.Fatal(err) }

	mock,err := MockDSP("USD","0.000101")
	if err != nil { t.Fatal(err) }
	var calls atomic.Int32
	var blocked atomic.Bool
	started := make(chan struct{},1)
	release := make(chan struct{})
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request) {
		calls.Add(1)
		if blocked.Load() {
			started <- struct{}{}
			select { case <-release: case <-r.Context().Done(): return }
		}
		mock.ServeHTTP(w,r)
	}))
	defer dsp.Close()
	s,draft := policyManifestFixture(t,tenant,dsp.URL+"/bid")
	draft.DemandTimeout = time.Second
	m,err := configsnapshot.CompileRuntime(s,draft)
	if err != nil { t.Fatal(err) }
	if err := writer.Put(ctx,s); err != nil { t.Fatal(err) }
	if err := rw.Put(ctx,m,s); err != nil { t.Fatal(err) }
	stage := func(gen int64,publishOp string) *StagedWorkerRuntime {
		t.Helper()
		if got,err := publisher.Request(ctx,publishOp,gen-1,s); err != nil || got != gen { t.Fatalf("publication %d %v",got,err) }
		if err := controller.ReconcileRegistered(ctx,tenant,gen,s.Version(),m.Version(),rr); err != nil { t.Fatal(err) }
		p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,gen,rr,reader,verifier,func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){
			return CredentialMaterial{Reference:ref,Secret:[]byte(strings.Repeat("x",32))},nil
		})
		if err!=nil{t.Fatal(err)}
		if gen==1 {
			if wrong,err:=p.BuildAndStageFencedWorkerRuntime(ctx,"wrong-role-worker",acker,legacy,delivery);err==nil||wrong!=nil{t.Fatal("legacy trader staged as fenced")}
			if _,found,err:=rr.CurrentPreparationACK(ctx,tenant,"wrong-role-worker");err!=nil||found{t.Fatalf("wrong role ACK %v %v",found,err)}
		}
		staged,err:=p.BuildAndStageFencedWorkerRuntime(ctx,worker,acker,trader,delivery)
		if err!=nil||staged==nil{t.Fatalf("build and ACK fenced worker: %v",err)}
		return staged
	}
	activate := func(gen int64,op string) error {
		a:=configsnapshot.RuntimeActivation{Generation:gen,ExpectedEffectiveGeneration:gen-1,OperationID:op,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),WorkerIDs:[]string{worker}}
		return activator.Activate(ctx,tenant,a)
	}
	gate,err:=NewFencedEffectiveAuctionGate(tenant,worker,rr,2*time.Second)
	if err!=nil{t.Fatal(err)}
	router,err:=NewFencedEffectivePolicyAuctionRouter(8,history,rr,trader,delivery,gate)
	if err!=nil{t.Fatal(err)}
	legacyGate,err:=NewEffectiveAuctionGate(tenant,worker,rr,time.Second)
	if err!=nil{t.Fatal(err)}
	if h,err:=NewFencedEffectivePolicyAuctionRouter(8,history,rr,trader,delivery,legacyGate);err==nil||h!=nil{t.Fatal("legacy gate accepted by fenced router")}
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
	one:=stage(1,"desired-one")
	if err:=activate(1,"effective-one");err!=nil{t.Fatal(err)}
	legacyToken:=*one;legacyToken.sourceFenced=false
	if err:=gate.Adopt(ctx,&legacyToken);err==nil{t.Fatal("legacy token adopted by fenced gate")}
	if err:=gate.Adopt(ctx,one);err!=nil{t.Fatal(err)}
	deny(send(router,"before-source-fence"))
	if calls.Load()!=0 { t.Fatal("missing source fence reached demand") }
	for i:=0;i<2;i++ { if err := cutover.Advance(ctx,tenant,1,0); err != nil { t.Fatal(err) } }
	first:=grant(send(router,"first"))
	if calls.Load()!=1 { t.Fatal("first request did not query demand exactly once") }
	two:=stage(2,"desired-two") // desired 2, effective 1
	// Admission pins generation one while a real DSP call is in flight.
	blocked.Store(true)
	late:=make(chan *httptest.ResponseRecorder,1)
	go func(){ late<-send(router,"late") }()
	select { case <-started: case <-ctx.Done(): t.Fatal(ctx.Err()) }
	blocked.Store(false)
	if err:=activate(2,"effective-two");err!=nil{close(release);t.Fatal(err)}
	deny(send(router,"local-stale"))
	if err:=gate.Adopt(ctx,two);err!=nil{close(release);t.Fatal(err)}
	// Control effective 2 is not yet the source cutover.
	deny(send(router,"ahead-of-source"))
	advanceErr:=cutover.Advance(ctx,tenant,2,1)
	close(release)
	if advanceErr!=nil{t.Fatal(advanceErr)}
	select { case w:=<-late: deny(w); case <-ctx.Done():t.Fatal(ctx.Err()) }
	if calls.Load()!=2{t.Fatalf("unexpected in-flight calls %d",calls.Load())}
	deny(send(one.handler,"old-pinned-after-cutover"))
	// Recover the original exact committed grant with new restricted
	// credentials and no demand engine or decision writer.
	request:=decision.HistoricalRequest{TenantID:tenant,AuctionID:"first",ImpressionID:"i",Auction:auction.Request{Currency:"USD",Floor:1}}
	replay,found,err:=PrepareFencedHistoricalReplayHandler(ctx,request,history,rr,trader,delivery)
	if err!=nil||!found||replay==nil{t.Fatalf("fenced historical preparation %v %v",found,err)}
	if got:=grant(send(replay,"first"));got!=first{t.Fatal("historical grant changed")}
	if got:=grant(send(router,"first"));got!=first{t.Fatal("history-first router grant changed")}
	deny(send(replay,"new-replay-key"))
	second:=grant(send(router,"second"))
	if second.Authorization==first.Authorization||calls.Load()!=3{t.Fatal("new generation failed distinct fresh auction")}
	// The old request has the identical runtime digest, not just a version
	// mismatch. The source fence still rejects even explicit SQL retries.
	d1,err:=decision.NewFenced(trader,tenant,1,m.Version())
	if err!=nil { t.Fatal(err) }
	d2,err:=decision.NewFenced(trader,tenant,2,m.Version())
	if err!=nil { t.Fatal(err) }
	r:=decision.Request{TenantID:tenant,AuctionID:"direct-stale",ImpressionID:"i",ConfigVersion:m.Version(),Auction:auction.Request{Currency:"USD",Floor:1}}
	_,err=d1.Record(ctx,r,nil);code(err,"40001")
	_,err=trader.ExecContext(ctx,"SELECT adtech_budget.reserve_canonical_candidate($1,'campaign','missing','i','USD',101,'contract-v2','mock','bid')",tenant);code(err,"23514")
	if err:=cutover.Advance(ctx,tenant,1,0);err==nil { t.Fatal("superseded effective observation advanced source") }

	// A tentative source cutover locks out concurrent first-decision
	// commit; rollback lets the exact prior generation proceed.
	stage(3,"desired-three")
	if err:=activate(3,"effective-three");err!=nil{t.Fatal(err)}
	trader.SetMaxOpenConns(1)
	var traderPID,cutoverPID int
	if err:=trader.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&traderPID);err!=nil { t.Fatal(err) }
	pending,err:=cutoverDB.BeginTx(ctx,nil)
	if err!=nil { t.Fatal(err) }
	defer pending.Rollback()
	if err:=pending.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&cutoverPID);err!=nil { t.Fatal(err) }
	const advance="SELECT adtech_budget.advance_decision_fence($1,$2,$3,$4,$5,$6,$7)"
	var gen int64
	if err:=pending.QueryRowContext(ctx,advance,tenant,3,2,"effective-three",s.Version(),m.Version(),s.Canonical()).Scan(&gen);err!=nil||gen!=3 { t.Fatalf("tentative fence %d %v",gen,err) }
	r.AuctionID="rollback-nofill"
	done:=make(chan error,1)
	go func(){ _,err:=d2.Record(ctx,r,nil);done<-err }()
	deadline:=time.Now().Add(5*time.Second)
	for {
		var waits bool
		if err:=source.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",cutoverPID,traderPID).Scan(&waits);err!=nil { t.Fatal(err) }
		if waits { break }
		select {case err:=<-done:t.Fatalf("no observed fence overlap %v",err);default:}
		if time.Now().After(deadline){t.Fatal("first decision did not wait for source cutover")}
		time.Sleep(20*time.Millisecond)
	}
	if err:=pending.Rollback();err!=nil { t.Fatal(err) }
	select {case err:=<-done:if err!=nil{t.Fatal(err)};case <-ctx.Done():t.Fatal(ctx.Err())}
	// Repeat the interleaving, this time committing the cutover. The
	// stale writer must observe 40001, not record even a no-fill.
	committed,err:=cutoverDB.BeginTx(ctx,nil)
	if err!=nil { t.Fatal(err) }
	defer committed.Rollback()
	if err:=committed.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&cutoverPID);err!=nil { t.Fatal(err) }
	if err:=trader.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&traderPID);err!=nil { t.Fatal(err) }
	if err:=committed.QueryRowContext(ctx,advance,tenant,3,2,"effective-three",s.Version(),m.Version(),s.Canonical()).Scan(&gen);err!=nil||gen!=3 { t.Fatalf("commit fence %d %v",gen,err) }
	stale:=r;stale.AuctionID="committed-fence-nofill"
	lateRecord:=make(chan error,1)
	go func(){ _,err:=d2.Record(ctx,stale,nil);lateRecord<-err }()
	deadline=time.Now().Add(5*time.Second)
	for {
		var waits bool
		if err:=source.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",cutoverPID,traderPID).Scan(&waits);err!=nil { t.Fatal(err) }
		if waits { break }
		select {case err:=<-lateRecord:t.Fatalf("no observed commit overlap %v",err);default:}
		if time.Now().After(deadline){t.Fatal("late decision did not wait for committing source cutover")}
		time.Sleep(20*time.Millisecond)
	}
	if err:=committed.Commit();err!=nil { t.Fatal(err) }
	select {case err:=<-lateRecord:code(err,"40001");case <-ctx.Done():t.Fatal(ctx.Err())}
	if err:=cutover.Advance(ctx,tenant,3,2);err!=nil { t.Fatal(err) }
	if got,found,err:=d2.Read(ctx,r);err!=nil||!found||got.Winner!=nil { t.Fatalf("historical no-fill %+v %v %v",got,found,err) }
	_,err=d2.Record(ctx,r,nil);code(err,"40001")
	// Actual new logins do not inherit the legacy trader or cutover role.
	_,err=trader.ExecContext(ctx,"SELECT * FROM adtech_budget.record_auction_decision($1,'bypass','i','USD',1,$2,NULL,NULL,NULL,NULL,NULL)",tenant,m.Version());code(err,"42501")
	_,err=trader.ExecContext(ctx,"SELECT adtech_budget.reserve_candidate($1,'campaign','bypass','i','USD',101,'contract-v2','mock','bid')",tenant);code(err,"42501")
	_,err=trader.ExecContext(ctx,advance,tenant,4,3,"forged",s.Version(),m.Version(),s.Canonical());code(err,"42501")
	_,err=cutoverDB.ExecContext(ctx,"SELECT * FROM adtech_budget.record_fenced_auction_decision(3,$1,'bypass','i','USD',1,$2,NULL,NULL,NULL,NULL,NULL)",tenant,m.Version());code(err,"42501")
	_,err=cutoverDB.ExecContext(ctx,"UPDATE adtech_budget.decision_fence_head SET generation=1 WHERE tenant_id=$1",tenant);code(err,"42501")
	_,err=source.ExecContext(ctx,"DELETE FROM adtech_budget.decision_fence_receipt WHERE tenant_id=$1",tenant);code(err,"23514")

	var reserved,consumed,decisions,grants,journal,drift int
	if err:=source.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
	 (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1)
	 FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&reserved,&consumed,&decisions,&grants,&journal);err!=nil||reserved!=202||consumed!=0||decisions!=3||grants!=2||journal!=0 { t.Fatalf("financial state %d %d %d %d %d: %v",reserved,consumed,decisions,grants,journal,err) }
	if err:=source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0 { t.Fatalf("financial drift %d %v",drift,err) }
	t.Log("PASS: separate source fence, real in-flight stale DSP rejection, same-digest generation, historical winner and no-fill, observed commit and rollback locks, exact roles, two synthetic grants and zero drift")
}
