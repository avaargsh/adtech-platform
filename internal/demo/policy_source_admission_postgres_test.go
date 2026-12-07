package demo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
	"github.com/lib/pq"
)

type admissionBidder func(context.Context, demand.Request)(demand.Quote,bool,error)
func (f admissionBidder) Bid(ctx context.Context,r demand.Request)(demand.Quote,bool,error){return f(ctx,r)}

func TestPostgresSourceAuctionAdmission(t *testing.T) {
	if os.Getenv("ADTECH_SOURCE_ADMISSION_TEST")!="1" { t.Skip("explicit disposable schema18 admission/observer integration required") }
	ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second)
	defer cancel()
	open:=func(key string)*sql.DB{
		t.Helper()
		dsn:=os.Getenv(key)
		if dsn==""{t.Fatalf("missing %s",key)}
		db,err:=sql.Open("postgres",dsn)
		if err!=nil{t.Fatal(err)}
		t.Cleanup(func(){db.Close()})
		if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
		return db
	}
	code:=func(err error,want string){
		t.Helper()
		var e *pq.Error
		if !errors.As(err,&e)||string(e.Code)!=want{t.Fatalf("SQLSTATE want %s: %v",want,err)}
	}
	admin:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	installer:=open("ADTECH_POLICY_INSTALLER_DSN")
	projectDB:=open("ADTECH_ADMISSION_PROJECTOR_DSN")
	legacyDB:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN")
	aDB,bDB:=open("ADTECH_SOURCE_FENCED_TRADER_DSN"),open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	delivery:=open("ADTECH_POLICY_DELIVERY_DSN")
	projector,err:=decision.NewEpochProjector(projectDB)
	if err!=nil{t.Fatal(err)}
	const tenant="source-auction-admission-go"
	observerDB:=open("ADTECH_ADMISSION_OBSERVER_DSN")
	observer,err:=decision.NewAdmissionObserver(ctx,observerDB,tenant)
	if err!=nil{t.Fatal(err)}
	for _,db:=range []*sql.DB{admin,legacyDB,aDB,projectDB}{
		if _,err:=decision.NewAdmissionObserver(ctx,db,tenant);err==nil{t.Fatal("non-observer pool accepted")}
	}
	// A login with the correct role but additional authority is not a reader.
	for _,change:=range [][2]string{
		{"GRANT EXECUTE ON FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) TO adtech_admission_observer_test","REVOKE EXECUTE ON FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) FROM adtech_admission_observer_test"},
		{"GRANT SELECT(token_digest) ON adtech_budget.auction_admission_claim TO adtech_admission_observer_test","REVOKE SELECT(token_digest) ON adtech_budget.auction_admission_claim FROM adtech_admission_observer_test"},
		{"GRANT adtech_budget_delivery TO adtech_admission_observer_test","REVOKE adtech_budget_delivery FROM adtech_admission_observer_test"},
	}{
		if _,err:=admin.ExecContext(ctx,change[0]);err!=nil{t.Fatal(err)}
		_,badErr:=decision.NewAdmissionObserver(ctx,observerDB,tenant)
		unsafeLookup,lookupErr:=observer.Lookup(ctx,"absent","i",auction.Request{Currency:"USD",Floor:1})
		unsafeList,listErr:=observer.OldestUnresolved(ctx,time.Now(),1)
		if _,err:=admin.ExecContext(ctx,change[1]);err!=nil{t.Fatal(err)}
		if badErr==nil||lookupErr==nil||unsafeLookup.State!=""||listErr==nil||unsafeList!=nil{t.Fatal("observer privilege drift accepted")}
	}
	if _,err:=decision.NewAdmissionObserver(ctx,observerDB,tenant);err!=nil{t.Fatal(err)}
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
	s,d:=policyManifestFixture(t,tenant,"http://127.0.0.1:8080/bid")
	m,err:=configsnapshot.CompileRuntime(s,d)
	if err!=nil{t.Fatal(err)}
	var installed int
	if err:=installer.QueryRowContext(ctx,"SELECT adtech_budget.install_policy_projection($1,$2,$3,$4)",tenant,m.Version(),s.Version(),s.Canonical()).Scan(&installed);err!=nil||installed!=1{t.Fatalf("install %d %v",installed,err)}
	sourceEpoch:=func(g,previous int64,workers ...string)decision.SourceEpoch{
		return decision.SourceEpoch{Tenant:tenant,Runtime:m.Version(),Snapshot:s.Version(),OperationID:fmt.Sprintf("source-%d",g),Canonical:s.Canonical(),Generation:g,Expected:previous,Workers:workers}
	}
	request:=func(id string)decision.Request{
		return decision.Request{TenantID:tenant,AuctionID:id,ImpressionID:"i",ConfigVersion:m.Version(),Auction:auction.Request{Currency:"USD",Floor:1}}
	}
	observe:=func(id string,state decision.AdmissionState,current,claimed int64)decision.AdmissionObservation{
		t.Helper()
		r:=request(id)
		got,err:=observer.Lookup(ctx,r.AuctionID,r.ImpressionID,r.Auction)
		if err!=nil||got.State!=state||got.SourceGeneration!=current||got.ClaimGeneration!=claimed||got.ClosedGeneration!=0{
			t.Fatalf("admission observation %s: %+v %v, want %s %d %d",id,got,err,state,current,claimed)
		}
		if (claimed>0)!=(!got.ClaimedAt.IsZero())||(claimed>0&&got.ClaimRuntime!=m.Version()){
			t.Fatalf("claim evidence mismatch: %+v",got)
		}
		return got
	}
	observe("absent",decision.AdmissionAbsent,0,0)
	legacy,err:=decision.New(legacyDB)
	if err!=nil{t.Fatal(err)}
	// A preexisting legacy committed no-fill survives the first source epoch;
	// a different unfenced tenant retains the legacy capability.
	legacyReq:=request("preexisting")
	if _,err:=legacy.Record(ctx,legacyReq,nil);err!=nil{t.Fatal(err)}
	other:=request("legacy");other.TenantID="source-unfenced-go"
	if _,err:=legacy.Record(ctx,other,nil);err!=nil{t.Fatal(err)}
	if got:=observe("preexisting",decision.AdmissionCommittedNoFill,0,0);got.DecisionRuntime!=m.Version(){t.Fatal("legacy decision runtime lost")}
	observe("legacy",decision.AdmissionAbsent,0,0) // same key only exists in another tenant
	fenced:=func(db *sql.DB,g int64,worker string)*decision.FencedStore{
		t.Helper()
		f,err:=decision.NewFencedStore(db,tenant,g,m.Version(),worker)
		if err!=nil{t.Fatal(err)}
		return f
	}
	a,b:=fenced(aDB,1,"worker-a"),fenced(bDB,1,"worker-b")
	next:=fenced(bDB,2,"worker-b")
	excluded:=fenced(bDB,1,"outsider")
	if c,err:=a.Claim(ctx,request("absent"));err==nil||c!=nil{t.Fatal("no epoch granted admission")}
	one:=sourceEpoch(1,0,"worker-b","worker-a")
	if err:=projector.Project(ctx,one);err!=nil{t.Fatal(err)}
	observe("absent",decision.AdmissionAbsent,1,0)
	for _,query:=range []string{
		"SELECT * FROM adtech_budget.auction_admission_claim",
		"SELECT * FROM adtech_budget.auction_decision",
		"SELECT adtech_budget.claim_first_auction('t','a','i','USD',1,'r',1,'w','token')",
		"SELECT adtech_budget.reserve_candidate('t','c','a','i','USD',1,'v','b','bid')",
		"SELECT adtech_budget.project_auction_admission_epoch('t',1,0,'o','r','s',NULL,NULL)",
	}{
		_,err:=observerDB.ExecContext(ctx,query);code(err,"42501")
	}
	for _,db:=range []*sql.DB{aDB,projectDB,legacyDB}{
		_,err:=db.ExecContext(ctx,"SELECT * FROM adtech_budget.observe_auction_admission($1,'absent','i','USD',1)",tenant);code(err,"42501")
	}
	if err:=projector.Project(ctx,sourceEpoch(1,0,"worker-a","worker-b"));err!=nil{t.Fatal(err)}
	code(projector.Project(ctx,sourceEpoch(1,0,"worker-a")),"23505")
	badBytes:=one;badBytes.Canonical=append([]byte(nil),one.Canonical...);badBytes.Canonical[0]^=1
	code(projector.Project(ctx,badBytes),"23514")
	badOp:=one;badOp.OperationID="different-operation"
	code(projector.Project(ctx,badOp),"23505")
	code(projector.Project(ctx,sourceEpoch(3,0,"worker-b")),"40001")
	if c,err:=excluded.Claim(ctx,request("excluded"));err==nil||c!=nil{t.Fatal("unselected worker claimed")}
	if c,err:=next.Claim(ctx,request("future"));err==nil||c!=nil{t.Fatal("future worker claimed")}
	if c,err:=a.Claim(ctx,legacyReq);err!=nil||c!=nil{t.Fatalf("preexisting decision admitted again: %v",err)}
	if _,err:=legacy.Record(ctx,request("bypass"),nil);err==nil{t.Fatal("legacy write bypassed source epoch")}else{code(err,"40001")}
	badProjector,err:=decision.NewEpochProjector(aDB)
	if err!=nil{t.Fatal(err)}
	code(badProjector.Project(ctx,sourceEpoch(2,1,"worker-b")),"42501")
	if err:=decision.RequireFencedTrader(ctx,aDB);err!=nil{t.Fatal(err)}
	if err:=decision.RequireFencedTrader(ctx,legacyDB);err==nil{t.Fatal("legacy role accepted")}
	_,err=aDB.ExecContext(ctx,"SELECT * FROM adtech_budget.record_auction_decision($1,'bypass','i','USD',1,$2,NULL,NULL,NULL,NULL,NULL)",tenant,m.Version());code(err,"42501")
	_,err=aDB.ExecContext(ctx,"SELECT adtech_budget.reserve_candidate($1,'campaign','missing','i','USD',101,'contract-v2','mock','bid')",tenant);code(err,"42501")
	_,err=aDB.ExecContext(ctx,"SELECT adtech_budget.reserve_canonical_candidate($1,'campaign','missing','i','USD',101,'contract-v2','mock','bid')",tenant);code(err,"23514")
	if c,err:=fenced(legacyDB,1,"worker-a").Claim(ctx,request("legacy-claim"));err==nil||c!=nil{t.Fatal("legacy role claimed")}else{code(err,"42501")}
	for _,db:=range []*sql.DB{aDB,projectDB}{
		_,err:=db.ExecContext(ctx,"SELECT * FROM adtech_budget.auction_admission_claim")
		code(err,"42501")
	}
	unauthorized:=fenced(projectDB,1,"worker-a")
	if c,err:=unauthorized.Claim(ctx,request("wrong-role"));err==nil||c!=nil{t.Fatal("projector could claim")}else{code(err,"42501")}
	// Repeatable-read snapshots must never bypass a subsequently advanced head.
	rr,err:=aDB.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead})
	if err!=nil{t.Fatal(err)}
	_,err=rr.ExecContext(ctx,"SELECT adtech_budget.claim_first_auction($1,'rr','i','USD',1,$2,1,'worker-a',$3)",tenant,m.Version(),strings.Repeat("1",64))
	code(err,"25001")
	if err:=rr.Rollback();err!=nil{t.Fatal(err)}

	// Two independent sessions enter Claim together; exactly one opaque
	// capability is returned. Commit a canonical no-fill without demand.
	type claimResult struct { store *decision.FencedStore; claim *decision.FirstClaim; err error }
	raceStart:=make(chan struct{})
	raceResult:=make(chan claimResult,2)
	for _,store:=range []*decision.FencedStore{a,b}{
		go func(store *decision.FencedStore){<-raceStart;c,err:=store.Claim(ctx,request("claim-race"));raceResult<-claimResult{store,c,err}}(store)
	}
	close(raceStart)
	var winner claimResult
	count:=0
	for i:=0;i<2;i++{
		select{
		case r:=<-raceResult:
			if r.err!=nil{t.Fatal(r.err)}
			if r.claim!=nil{winner=r;count++}
		case <-ctx.Done():t.Fatal(ctx.Err())
		}
	}
	if count!=1{t.Fatalf("concurrent first claims=%d",count)}
	observe("claim-race",decision.AdmissionUnresolvedCurrent,1,1)
	conflict:=auction.Request{Currency:"USD",Floor:2}
	if got,err:=observer.Lookup(ctx,"claim-race","i",conflict);err==nil||got.State!=""{t.Fatal("claim request conflict accepted")}else{code(err,"23505")}
	otherStore:=a
	if winner.store==a{otherStore=b}
	if _,err:=otherStore.Commit(ctx,winner.claim,nil);err==nil{t.Fatal("opaque claim transferred to another store")}
	badWinner:=&decision.Winner{CampaignID:"campaign",ContractVersion:"unknown-contract",Bid:auction.Bid{BidderID:"mock",BidID:"wrong-route",Currency:"USD",Price:101}}
	_,err=winner.store.Commit(ctx,winner.claim,badWinner);code(err,"23514")
	var auditDigest,auditWorker string
	if err:=admin.QueryRowContext(ctx,"SELECT encode(token_digest,'hex'),worker_id FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1 AND auction_id='claim-race'",tenant).Scan(&auditDigest,&auditWorker);err!=nil{t.Fatal(err)}
	_,err=aDB.ExecContext(ctx,"SELECT * FROM adtech_budget.record_claimed_auction($1,'claim-race','i','USD',1,$2,1,$3,$4,NULL,NULL,NULL,NULL,NULL)",tenant,m.Version(),auditWorker,auditDigest)
	code(err,"23514")
	if res,err:=winner.store.Commit(ctx,winner.claim,nil);err!=nil||res.Winner!=nil{t.Fatalf("canonical no-fill %v",err)}
	if res,found,err:=b.Read(ctx,request("claim-race"));err!=nil||!found||res.Winner!=nil{t.Fatalf("committed no-fill unavailable: %v",err)}
	if got:=observe("claim-race",decision.AdmissionCommittedNoFill,1,1);got.DecisionRuntime!=m.Version(){t.Fatal("no-fill version lost")}
	if got,err:=observer.Lookup(ctx,"claim-race","i",auction.Request{Currency:"EUR",Floor:1});err==nil||got.State!=""{t.Fatal("decision request conflict accepted")}else{code(err,"23505")}

	firstEntered,firstRelease:=make(chan struct{}),make(chan struct{})
	staleEntered,staleRelease:=make(chan struct{}),make(chan struct{})
	var calls atomic.Int32
	adapter:=admissionBidder(func(c context.Context,r demand.Request)(demand.Quote,bool,error){
		n:=calls.Add(1)
		var release chan struct{}
		switch {
		case r.AuctionID=="same"&&n==1:
			close(firstEntered);release=firstRelease
		case r.AuctionID=="stale":
			// Only the intended admission may enter this barrier.
			if n!=2{return demand.Quote{},false,errors.New("unexpected repeat demand")}
			close(staleEntered);release=staleRelease
		}
		if release!=nil{select{case <-release:case <-c.Done():return demand.Quote{},false,c.Err()}}
		return demand.Quote{BidID:"bid-"+r.AuctionID,Currency:"USD",Price:101},true,nil
	})
	build:=func(db *sql.DB,f *decision.FencedStore)*gateway.Gateway{
		t.Helper()
		engine,err:=demand.New(2,10*time.Second,[]demand.Adapter{{ID:"mock",Bidder:adapter}})
		if err!=nil{t.Fatal(err)}
		funds,err:=reservation.NewCanonical(db)
		if err!=nil{t.Fatal(err)}
		auth,err:=policyservice.NewDelivery(delivery)
		if err!=nil{t.Fatal(err)}
		g,err:=gateway.NewFencedPolicyDelivery(engine,8,funds,f,auth,map[string]gateway.Route{
			"mock":{TenantID:tenant,CampaignID:"campaign",ContractVersion:"contract-v2",Currency:"USD"},
		},tenant,m.Version(),2*time.Second)
		if err!=nil{t.Fatal(err)}
		return g
	}
	ga,gb,gn:=build(aDB,a),build(bDB,b),build(bDB,next)
	send:=func(h http.Handler,id string)*httptest.ResponseRecorder{
		r:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		r.Header.Set("Content-Type","application/json")
		w:=httptest.NewRecorder();h.ServeHTTP(w,r);return w
	}
	want:=func(w *httptest.ResponseRecorder,status int){t.Helper();if w.Code!=status{t.Fatalf("status %d want %d: %s",w.Code,status,w.Body.String())}}
	wait:=func(ch <-chan struct{}){t.Helper();select{case <-ch:case <-ctx.Done():t.Fatal(ctx.Err());case <-time.After(5*time.Second):t.Fatal("demand did not enter")}}
	finished:=func(ch <-chan *httptest.ResponseRecorder)*httptest.ResponseRecorder{t.Helper();select{case w:=<-ch:return w;case <-ctx.Done():t.Fatal(ctx.Err());return nil}}
	first:=make(chan *httptest.ResponseRecorder,1)
	go func(){first<-send(ga,"same")}()
	wait(firstEntered)
	observe("same",decision.AdmissionUnresolvedCurrent,1,1)
	var cutoff time.Time
	if err:=admin.QueryRowContext(ctx,"SELECT clock_timestamp()").Scan(&cutoff);err!=nil{t.Fatal(err)}
	pendingRows,err:=observer.OldestUnresolved(ctx,cutoff,10)
	if err!=nil||len(pendingRows)!=1||pendingRows[0].AuctionID!="same"||pendingRows[0].Observation.State!=decision.AdmissionUnresolvedCurrent{t.Fatalf("in-flight backlog %+v %v",pendingRows,err)}
	want(send(gb,"same"),503)
	if calls.Load()!=1{t.Fatal("duplicate worker entered demand")}
	close(firstRelease)
	granted:=finished(first);want(granted,200)
	if got:=observe("same",decision.AdmissionCommittedWinner,1,1);got.DecisionRuntime!=m.Version(){t.Fatal("winner version lost")}
	replay:=send(gb,"same");want(replay,200)
	if replay.Body.String()!=granted.Body.String()||!strings.Contains(granted.Body.String(),"DELIVERY_AUTHORIZED")||calls.Load()!=1{t.Fatal("canonical grant replay changed")}
	stale:=make(chan *httptest.ResponseRecorder,1)
	go func(){stale<-send(ga,"stale")}()
	wait(staleEntered)
	observe("stale",decision.AdmissionUnresolvedCurrent,1,1)
	// Same digest, NEW generation: source cutover must proceed while demand
	// waits (nothing holds the source transaction lock during the call).
	two:=sourceEpoch(2,1,"worker-b")
	if err:=projector.Project(ctx,two);err!=nil{t.Fatal(err)}
	observe("stale",decision.AdmissionUnresolvedStale,2,1)
	observe("same",decision.AdmissionCommittedWinner,2,1)
	close(staleRelease)
	want(finished(stale),503)
	want(send(ga,"never-admitted"),503)
	want(send(gn,"stale"),503) // abandoned claim is not reissued
	if calls.Load()!=2{t.Fatal("stale/abandoned claim triggered demand")}
	want(send(gn,"fresh"),200)
	if calls.Load()!=3{t.Fatalf("demand calls=%d",calls.Load())}
	code(projector.Project(ctx,one),"40001")
	// Observe the actual database wait, not a sleep-based approximation.
	// A claim already exists; the pending source epoch transaction must
	// serialize with its commit. Rollback permits the old epoch, commit fences it.
	bDB.SetMaxOpenConns(1)
	three:=sourceEpoch(3,2,"worker-b")
	projectSQL:="SELECT adtech_budget.project_auction_admission_epoch($1,$2,$3,$4,$5,$6,$7,$8)"
	for _,commitCutover:=range []bool{false,true}{
		id:="cutover-rollback"
		if commitCutover{id="cutover-commit"}
		claim,err:=next.Claim(ctx,request(id))
		if err!=nil||claim==nil{t.Fatalf("claim %s: %v",id,err)}
		var traderPID,projectorPID int
		if err:=bDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&traderPID);err!=nil{t.Fatal(err)}
		pending,err:=projectDB.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
		if err!=nil{t.Fatal(err)}
		defer pending.Rollback()
		if err:=pending.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&projectorPID);err!=nil{t.Fatal(err)}
		var generation int64
		if err:=pending.QueryRowContext(ctx,projectSQL,tenant,three.Generation,three.Expected,three.OperationID,three.Runtime,three.Snapshot,three.Canonical,pq.Array(three.Workers)).Scan(&generation);err!=nil||generation!=3{t.Fatalf("pending epoch %d %v",generation,err)}
		// A read-only observer sees the last committed snapshot even while
		// the pending projector holds the tenant admission lock.
		readCtx,readCancel:=context.WithTimeout(ctx,2*time.Second)
		got,readErr:=observer.Lookup(readCtx,id,"i",request(id).Auction)
		readCancel()
		if readErr!=nil||got.SourceGeneration!=2||got.State!=decision.AdmissionUnresolvedCurrent{t.Fatalf("pending epoch leaked or blocked observer: %+v %v",got,readErr)}
		done:=make(chan error,1)
		go func(){_,err:=next.Commit(ctx,claim,nil);done<-err}()
		deadline:=time.Now().Add(5*time.Second)
		for {
			var waiting bool
			if err:=admin.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",projectorPID,traderPID).Scan(&waiting);err!=nil{t.Fatal(err)}
			if waiting{break}
			select{case err:=<-done:t.Fatalf("commit did not wait for source epoch: %v",err);default:}
			if time.Now().After(deadline){t.Fatal("source lock overlap not observed")}
			time.Sleep(20*time.Millisecond)
		}
		if commitCutover{err=pending.Commit()}else{err=pending.Rollback()}
		if err!=nil{t.Fatal(err)}
		select{
		case err:=<-done:
			if commitCutover{code(err,"40001")}else if err!=nil{t.Fatal(err)}
		case <-ctx.Done():t.Fatal(ctx.Err())
		}
	}
	if err:=projector.Project(ctx,three);err!=nil{t.Fatal(err)}
	if _,found,err:=next.Read(ctx,request("cutover-rollback"));err!=nil||!found{t.Fatalf("canonical no-fill after cutover %v %v",found,err)}
	if _,found,err:=next.Read(ctx,request("cutover-commit"));err!=nil||found{t.Fatalf("stale commit persisted %v %v",found,err)}
	observe("cutover-rollback",decision.AdmissionCommittedNoFill,3,2)
	observe("cutover-commit",decision.AdmissionUnresolvedStale,3,2)
	observe("stale",decision.AdmissionUnresolvedStale,3,1)
	observe("never-admitted",decision.AdmissionAbsent,3,0)
	if err:=admin.QueryRowContext(ctx,"SELECT clock_timestamp()").Scan(&cutoff);err!=nil{t.Fatal(err)}
	rows,err:=observer.OldestUnresolved(ctx,cutoff,100)
	if err!=nil||len(rows)!=2{t.Fatalf("unresolved sample %+v %v",rows,err)}
	seen:=map[string]bool{}
	for _,row:=range rows{
		if row.Observation.State!=decision.AdmissionUnresolvedStale||row.Observation.SourceGeneration!=3||row.ImpressionID!="i"||row.Auction.Currency!="USD"||row.Auction.Floor!=1{t.Fatalf("bad backlog row %+v",row)}
		seen[row.AuctionID]=true
	}
	if !seen["stale"]||!seen["cutover-commit"]{t.Fatalf("unexpected backlog %+v",rows)}
	limited,err:=observer.OldestUnresolved(ctx,cutoff,1)
	if err!=nil||len(limited)!=1||limited[0].AuctionID!=rows[0].AuctionID||!limited[0].Observation.ClaimedAt.Equal(rows[0].Observation.ClaimedAt){t.Fatalf("limit/order %+v %v",limited,err)}
	empty,err:=observer.OldestUnresolved(ctx,rows[0].Observation.ClaimedAt.Add(-time.Microsecond),100)
	if err!=nil||len(empty)!=0{t.Fatalf("cutoff ignored %+v %v",empty,err)}
	if got,err:=observer.OldestUnresolved(ctx,cutoff,101);err==nil||got!=nil{t.Fatal("oversized backlog accepted")}
	_,err=observerDB.ExecContext(ctx,"SELECT * FROM adtech_budget.list_unresolved_auction_admissions($1,$2,101)",tenant,cutoff);code(err,"23514")
	cancelled,cancelRead:=context.WithCancel(ctx);cancelRead()
	if got,err:=observer.Lookup(cancelled,"stale","i",request("stale").Auction);err==nil||got.State!=""{t.Fatal("cancelled observation appeared authoritative")}
	if err:=observerDB.Close();err!=nil{t.Fatal(err)}
	if got,err:=observer.Lookup(ctx,"stale","i",request("stale").Auction);err==nil||got.State!=""{t.Fatal("observer outage appeared absent")}
	if got,err:=observer.OldestUnresolved(ctx,cutoff,10);err==nil||got!=nil{t.Fatal("observer outage appeared empty")}
	if calls.Load()!=3{t.Fatal("observation changed demand call count")}
	var claims,decisions,grants,reserved,consumed,journal,drift int64
	err=admin.QueryRowContext(ctx,`SELECT
	 (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
	 reserved_nano,consumed_nano,
	 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.reconciliation_violations)
	 FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&claims,&decisions,&grants,&reserved,&consumed,&journal,&drift)
	if err!=nil||claims!=6||decisions!=5||grants!=2||reserved!=202||consumed!=0||journal!=0||drift!=0{t.Fatalf("counts claims=%d decisions=%d grants=%d reserved=%d consumed=%d journal=%d drift=%d %v",claims,decisions,grants,reserved,consumed,journal,drift,err)}
	var staleDecision bool
	if err:=admin.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM adtech_budget.auction_decision WHERE tenant_id=$1 AND auction_id='stale')",tenant).Scan(&staleDecision);err!=nil||staleDecision{t.Fatalf("stale decision persisted %v %v",staleDecision,err)}
	t.Log("PASS: source-local one-shot claim, two worker pools, same-digest epoch fencing, no duplicate demand, stale decision refused, legacy bypass denied, two grants and zero drift")
}
