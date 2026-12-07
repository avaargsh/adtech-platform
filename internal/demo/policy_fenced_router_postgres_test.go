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
	_ "github.com/lib/pq"
)

// Private synthetic integration of one-shot claims, effective worker admission
// and source generation fencing. ACK alone is not serving permission.
func TestPostgresDurableFirstAttemptRouter(t *testing.T) { testPostgresFirstAttemptRouter(t,false) }
func TestPostgresClaimBoundFirstAttemptRouter(t *testing.T) { testPostgresFirstAttemptRouter(t,true) }
func testPostgresFirstAttemptRouter(t *testing.T,strong bool) {
	if os.Getenv("ADTECH_DURABLE_FIRST_ATTEMPT_TEST")!="1"{t.Skip("explicit disposable dual-DB router integration required")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
	open:=func(name string)*sql.DB{
		t.Helper()
		dsn:=os.Getenv(name);if dsn==""{t.Fatalf("missing %s",name)}
		db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
		t.Cleanup(func(){db.Close()})
		if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
		return db
	}
	admin:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	sourceReaderDB:=open("ADTECH_HISTORICAL_READER_DSN")
	registryDB:=open("ADTECH_RUNTIME_READER_DSN")
	var controlDB,sourceDB,lookupDB string
	for _,x:=range []struct{db *sql.DB; name *string}{{admin,&sourceDB},{sourceReaderDB,&lookupDB},{registryDB,&controlDB}}{
		if err:=x.db.QueryRowContext(ctx,"SELECT current_database()").Scan(x.name);err!=nil{t.Fatal(err)}
	}
	if sourceDB!=lookupDB||sourceDB==controlDB{t.Fatal("incorrect logical database boundary")}
	history,err:=decision.NewHistoricalReader(sourceReaderDB);if err!=nil{t.Fatal(err)}
	registry,err:=configsnapshot.NewRuntimeRegistryReader(registryDB);if err!=nil{t.Fatal(err)}
	writer,err:=configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	reader,err:=configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"));if err!=nil{t.Fatal(err)}
	rw,err:=configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	publisher,err:=configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"));if err!=nil{t.Fatal(err)}
	installer,err:=configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"));if err!=nil{t.Fatal(err)}
	verifier,err:=configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"));if err!=nil{t.Fatal(err)}
	controller,err:=configsnapshot.NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"),reader,installer,verifier);if err!=nil{t.Fatal(err)}
	acker,err:=configsnapshot.NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"));if err!=nil{t.Fatal(err)}
	trader,delivery:=open("ADTECH_SOURCE_FENCED_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN")
	trader2:=trader
	replayTrader:=trader
	if strong{
		trader=open("ADTECH_CLAIM_BOUND_TRADER_DSN")
		trader2=open("ADTECH_CLAIM_BOUND_TRADER_DSN")
		replayTrader=open("ADTECH_CLAIM_BOUND_TRADER_DSN")
		for _,db:=range []*sql.DB{trader,trader2,replayTrader}{
			var source string
			if err:=db.QueryRowContext(ctx,"SELECT current_database()").Scan(&source);err!=nil||source!=sourceDB{t.Fatal("claim-bound trader not on canonical source")}
		}
	}
	activator,err:=configsnapshot.NewRuntimeActivator(open("ADTECH_RUNTIME_ACTIVATOR_DSN"),registry);if err!=nil{t.Fatal(err)}
	cutover,err:=configsnapshot.NewSourceDecisionFence(open("ADTECH_SOURCE_CUTOVER_DSN"),registry);if err!=nil{t.Fatal(err)}
	tenant:="durable-first-attempt-router-go"
	if strong{tenant="claim-bound-first-attempt-router-go"}
	const worker="durable-first-worker"
	newGate:=NewFencedEffectiveAuctionGate
	if strong{newGate=NewClaimBoundEffectiveAuctionGate}
	gate1,err:=newGate(tenant,worker,registry,2*time.Second);if err!=nil{t.Fatal(err)}
	gate2,err:=newGate(tenant,worker,registry,2*time.Second);if err!=nil{t.Fatal(err)}
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
	mock,err:=MockDSP("USD","0.000101");if err!=nil{t.Fatal(err)}
	var calls atomic.Int32
	entered,release:=make(chan struct{}),make(chan struct{})
	dsp:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if calls.Add(1)==1{
			close(entered)
			select{case <-release:case <-r.Context().Done():return;case <-ctx.Done():return}
		}
		mock.ServeHTTP(w,r)
	}))
	defer dsp.Close()
	s,d:=policyManifestFixture(t,tenant,dsp.URL+"/bid")
	d.DemandTimeout=time.Second
	if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
	stage:=func(op,revision string,expected int64,beforeCutover func())string{
		t.Helper()
		d.CredentialRevision=revision
		m,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
		if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}
		g,err:=publisher.Request(ctx,op,expected,s);if err!=nil||g!=expected+1{t.Fatalf("publication %d %v",g,err)}
		if err:=controller.ReconcileRegistered(ctx,tenant,g,s.Version(),m.Version(),registry);err!=nil{t.Fatal(err)}
		p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,g,registry,reader,verifier,func(_ context.Context,ref CredentialReference)(CredentialMaterial,error){
			if ref.Tenant!=tenant||ref.Revision!=revision||ref.KeyID!="producer-A_1"{return CredentialMaterial{},errors.New("unexpected credential reference")}
			return CredentialMaterial{Reference:ref,Secret:[]byte(strings.Repeat("a",32))},nil
		})
		if err!=nil{t.Fatal(err)}
		build:=p.BuildAndStageFencedWorkerRuntime
		if strong{
			build=p.BuildAndStageClaimBoundWorkerRuntime
			if h,err:=build(ctx,worker,acker,open("ADTECH_SOURCE_FENCED_TRADER_DSN"),delivery);err==nil||h!=nil{t.Fatal("old trader accepted by claim-bound builder")}
		}
		token,err:=build(ctx,worker,acker,trader,delivery);if err!=nil||token==nil{t.Fatalf("prepare and ACK %v",err)}
		token2:=token
		if strong{token2,err=build(ctx,worker,acker,trader2,delivery);if err!=nil||token2==nil{t.Fatalf("independent preparation %v",err)}}
		a:=configsnapshot.RuntimeActivation{Generation:g,ExpectedEffectiveGeneration:expected,OperationID:"activate-"+op,SnapshotVersion:s.Version(),RuntimeVersion:m.Version(),WorkerIDs:[]string{worker}}
		if err:=activator.Activate(ctx,tenant,a);err!=nil{t.Fatal(err)}
		if beforeCutover==nil{if err:=cutover.Advance(ctx,tenant,g,expected);err!=nil{t.Fatal(err)}}
		if err:=gate1.Adopt(ctx,token);err!=nil{t.Fatal(err)}
		if strong{
			weak:=*token
			weak.claimBound=false
			if err:=gate2.Adopt(ctx,&weak);err==nil{t.Fatal("unclaimed token accepted by strong gate")}
		}
		if err:=gate2.Adopt(ctx,token2);err!=nil{t.Fatal(err)}
		if beforeCutover!=nil{
			beforeCutover()
			if err:=cutover.Advance(ctx,tenant,g,expected);err!=nil{t.Fatal(err)}
		}
		return m.Version()
	}
	initialVersion:=stage("first","rev1",0,nil)
	claimDB1,claimDB2:=open("ADTECH_FIRST_ATTEMPT_DSN"),open("ADTECH_FIRST_ATTEMPT_DSN")
	for _,db:=range []*sql.DB{claimDB1,claimDB2}{
		var claimSource string
		if err:=db.QueryRowContext(ctx,"SELECT current_database()").Scan(&claimSource);err!=nil||claimSource!=sourceDB{t.Fatal("claim not on canonical source")}
	}
	claim1,err:=decision.NewFirstAttemptClaimer(claimDB1);if err!=nil{t.Fatal(err)}
	claim2,err:=decision.NewFirstAttemptClaimer(claimDB2);if err!=nil{t.Fatal(err)}
	var router,router2 http.Handler
	if strong{
		router,err=NewClaimBoundEffectivePolicyAuctionRouter(4,history,registry,replayTrader,delivery,gate1)
		if err!=nil{t.Fatal(err)}
		router2,err=NewClaimBoundEffectivePolicyAuctionRouter(4,history,registry,replayTrader,delivery,gate2)
		if err!=nil{t.Fatal(err)}
		if h,err:=NewClaimedFencedEffectivePolicyAuctionRouter(4,history,registry,replayTrader,delivery,gate1,claim1);err==nil||h!=nil{t.Fatal("cooperative claim stacked on claim-bound gate")}
	}else{
		router,err=NewClaimedFencedEffectivePolicyAuctionRouter(4,history,registry,trader,delivery,gate1,claim1)
		if err!=nil{t.Fatal(err)}
		router2,err=NewClaimedFencedEffectivePolicyAuctionRouter(4,history,registry,trader,delivery,gate2,claim2)
		if err!=nil{t.Fatal(err)}
	}
	legacyGate,err:=NewEffectiveAuctionGate(tenant,worker,registry,time.Second);if err!=nil{t.Fatal(err)}
	if h,err:=NewClaimedFencedEffectivePolicyAuctionRouter(4,history,registry,trader,delivery,legacyGate,claim1);err==nil||h!=nil{t.Fatal("legacy gate accepted")}
	if h,err:=NewClaimedFencedEffectivePolicyAuctionRouter(4,history,registry,trader,delivery,gate1,nil);err==nil||h!=nil{t.Fatal("missing claim authority accepted")}
	// Independently authenticated session cannot inspect or mutate claim or
	// financial rows, or execute the canonical decision lookup.
	for _,q:=range []string{
		"SELECT * FROM adtech_budget.auction_first_attempt",
		"DELETE FROM adtech_budget.auction_first_attempt",
		"SELECT * FROM adtech_budget.auction_decision",
		"SELECT * FROM adtech_budget.read_decision_runtime('a','a','i','USD',1)",
	}{
		if _,err:=claimDB1.ExecContext(ctx,q);err==nil{t.Fatalf("claim role unexpectedly allowed %s",q)}
	}
	type outcome struct{
		Status string `json:"status"`
		Authorization string `json:"authorization_id"`
		Authorized bool `json:"delivery_authorized"`
		Price int64 `json:"price_micro_cpm"`
	}
	const body=`{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.000001}`
	sendTo:=func(router http.Handler,raw string)*httptest.ResponseRecorder{
		r:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(raw)).WithContext(ctx)
		r.Header.Set("Content-Type","application/json")
		w:=httptest.NewRecorder();router.ServeHTTP(w,r);return w
	}
	send:=func(raw string)*httptest.ResponseRecorder{return sendTo(router,raw)}
	read:=func(w *httptest.ResponseRecorder)outcome{
		t.Helper()
		var out outcome
		if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&out)!=nil||out.Status!="DELIVERY_AUTHORIZED"||!out.Authorized||out.Authorization==""||out.Price!=101{t.Fatalf("invalid result %d %s",w.Code,w.Body.String())}
		return out
	}
	// Known unadopted or unavailable gates must not burn a permanent
	// claim. Both checks use the key later handled by the healthy router.
	unadopted,err:=newGate(tenant,worker,registry,time.Second);if err!=nil{t.Fatal(err)}
	makeRouter:=func(gate *EffectiveAuctionGate)(http.Handler,error){
		if strong{return NewClaimBoundEffectivePolicyAuctionRouter(4,history,registry,replayTrader,delivery,gate)}
		return NewClaimedFencedEffectivePolicyAuctionRouter(4,history,registry,trader,delivery,gate,claim2)
	}
	unadoptedRouter,err:=makeRouter(unadopted);if err!=nil{t.Fatal(err)}
	if w:=sendTo(unadoptedRouter,body);w.Code!=503||calls.Load()!=0{t.Fatal("unadopted gate admitted first request")}
	checkUnclaimed:=func(){
		t.Helper()
		var n int
		if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1 AND auction_id='a' AND impression_id='i'",tenant).Scan(&n);err!=nil||n!=0{t.Fatalf("unavailable gate consumed first claim: %d %v",n,err)}
	}
	checkUnclaimed()
	unavailableDB:=open("ADTECH_RUNTIME_READER_DSN")
	unavailableReader,err:=configsnapshot.NewRuntimeRegistryReader(unavailableDB);if err!=nil{t.Fatal(err)}
	unavailableGate,err:=newGate(tenant,worker,unavailableReader,time.Second);if err!=nil{t.Fatal(err)}
	if err:=unavailableGate.Adopt(ctx,gate1.active.Load());err!=nil{t.Fatal(err)}
	if err:=unavailableDB.Close();err!=nil{t.Fatal(err)}
	unavailableRouter,err:=makeRouter(unavailableGate);if err!=nil{t.Fatal(err)}
	if w:=sendTo(unavailableRouter,body);w.Code!=503||calls.Load()!=0{t.Fatal("unavailable gate admitted first request")}
	checkUnclaimed()
	results:=make(chan *httptest.ResponseRecorder,2)
	go func(){results<-send(body)}()
	select{case <-entered:case <-ctx.Done():t.Fatal("first DSP not entered")}
	// The second independent router observes no canonical row while the
	// first is blocked in DSP. It must lose the durable claim and reject.
	w:=sendTo(router2,body)
	if w.Code!=503||calls.Load()!=1{t.Fatalf("second router admitted first attempt %d",w.Code)}
	close(release)
	var first outcome
	select{case got:=<-results:first=read(got);case <-ctx.Done():t.Fatal("first router did not finish")}
	if out:=read(sendTo(router2,body));out!=first||calls.Load()!=1{t.Fatal("second router did not replay canonical grant")}
	// Simulate an acknowledged claim followed by process loss prior to
	// canonical commit. No new instance can reclaim this unresolved key.
	stranded:=decision.HistoricalRequest{TenantID:tenant,AuctionID:"stranded",ImpressionID:"i",Auction:auction.Request{Currency:"USD",Floor:1}}
	// Deliberately use a fixed synthetic token for SQL negative tests; the
	// real staged stores use independent private crypto/rand tokens.
	testToken:=[]byte(strings.Repeat("x",32))
	otherToken:=[]byte(strings.Repeat("y",32))
	recordSQL:="SELECT count(*) FROM adtech_budget.record_claimed_auction_decision($1,$2,$3,'i','USD',$4,$5,$6,NULL,NULL,NULL,NULL,NULL)"
	claimSQL:="SELECT adtech_budget.claim_fenced_first_attempt($1,$2,'stranded','i','USD',1,$3,$4)"
	if strong{
		var ok bool
		if err:=trader.QueryRowContext(ctx,recordSQL,int64(1),tenant,"unclaimed",int64(1),initialVersion,testToken).Scan(new(int));err==nil{t.Fatal("unclaimed direct commit accepted")}
		if err:=trader.QueryRowContext(ctx,claimSQL,int64(1),tenant,initialVersion,testToken).Scan(&ok);err!=nil||!ok{t.Fatalf("stranded claim %v %v",ok,err)}
		if err:=trader2.QueryRowContext(ctx,claimSQL,int64(1),tenant,initialVersion,otherToken).Scan(&ok);err!=nil||ok{t.Fatalf("duplicate strong claim %v %v",ok,err)}
		if err:=trader2.QueryRowContext(ctx,recordSQL,int64(1),tenant,"stranded",int64(1),initialVersion,otherToken).Scan(new(int));err==nil{t.Fatal("wrong claim token accepted")}
		if err:=trader.QueryRowContext(ctx,recordSQL,int64(1),tenant,"stranded",int64(2),initialVersion,testToken).Scan(new(int));err==nil{t.Fatal("changed request accepted")}
		tx,err:=trader.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelRepeatableRead});if err!=nil{t.Fatal(err)}
		err=tx.QueryRowContext(ctx,recordSQL,int64(1),tenant,"stranded",int64(1),initialVersion,testToken).Scan(new(int))
		tx.Rollback();if err==nil{t.Fatal("repeatable-read record accepted")}
	}else{
		ok,err:=claim1.Claim(ctx,stranded);if err!=nil||!ok{t.Fatalf("stranded claim %v %v",ok,err)}
		if ok,err:=claim2.Claim(ctx,stranded);err!=nil||ok{t.Fatalf("duplicate durable claim %v %v",ok,err)}
	}
	if w:=sendTo(router2,strings.Replace(body,`"a"`,`"stranded"`,1));w.Code!=503||calls.Load()!=1{t.Fatal("unresolved claim was retried")}
	if w:=sendTo(router2,strings.Replace(strings.Replace(body,`"a"`,`"stranded"`,1),"USD","EUR",1));w.Code!=503||calls.Load()!=1{t.Fatal("conflicting claim bypassed")}
	nextVersion:=stage("second","rev2",1,func(){
		// The control plane is already effective and locally adopted, but
		// source cutover has not committed. This must not burn the key.
		if w:=send(strings.Replace(body,`"a"`,`"new"`,1));w.Code!=503||calls.Load()!=1{t.Fatal("source gap admitted first request")}
		var n int
		if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1 AND auction_id='new' AND impression_id='i'",tenant).Scan(&n);err!=nil||n!=0{t.Fatalf("source gap consumed first claim: %d %v",n,err)}
		if out:=read(send(body));out!=first||calls.Load()!=1{t.Fatal("source gap blocked historical replay")}
	})
	if nextVersion==initialVersion{t.Fatal("new revision did not change digest")}
	if strong{
		if err:=trader.QueryRowContext(ctx,recordSQL,int64(1),tenant,"stranded",int64(1),initialVersion,testToken).Scan(new(int));err==nil{t.Fatal("stale original claim committed after source cutover")}
		var ok bool
		if err:=trader2.QueryRowContext(ctx,claimSQL,int64(2),tenant,nextVersion,otherToken).Scan(&ok);err!=nil||ok{t.Fatalf("stranded claim reclaimed %v %v",ok,err)}
	}
	if w:=sendTo(router2,strings.Replace(body,`"a"`,`"stranded"`,1));w.Code!=503||calls.Load()!=1{t.Fatal("generation switch reclaimed unresolved claim")}
	if out:=read(send(body));out!=first||calls.Load()!=1{t.Fatal("history failed after runtime switch")}
	for _,bad:=range []string{strings.Replace(body,"0.000001","0.000002",1),strings.Replace(body,"USD","EUR",1)}{
		if w:=send(bad);w.Code!=503||calls.Load()!=1{t.Fatal("conflict fell through to new auction")}
	}
	next:=read(send(strings.Replace(body,`"a"`,`"new"`,1)))
	if next.Authorization==first.Authorization||calls.Load()!=2{t.Fatal("fresh request did not select new fixture runtime")}
	for _,x:=range []struct{auction,digest string}{{"a",initialVersion},{"new",nextVersion}}{
		var got string
		if err:=admin.QueryRowContext(ctx,"SELECT config_version FROM adtech_budget.auction_decision WHERE tenant_id=$1 AND auction_id=$2",tenant,x.auction).Scan(&got);err!=nil||got!=x.digest{t.Fatalf("wrong durable decision version %q %v",got,err)}
	}
	ack,found,err:=registry.CurrentPreparationACK(ctx,tenant,worker)
	if err!=nil||!found||ack.Generation!=2||ack.RuntimeVersion!=nextVersion{t.Fatalf("history altered current ACK %+v %v %v",ack,found,err)}
	active,_,_,found,err:=registry.EffectiveRuntime(ctx,tenant)
	if err!=nil||!found||active.Generation!=2||active.RuntimeVersion!=nextVersion{t.Fatalf("wrong effective runtime %v %v",found,err)}
	var sourceGeneration int64
	if err:=admin.QueryRowContext(ctx,"SELECT generation FROM adtech_budget.decision_fence_head WHERE tenant_id=$1",tenant).Scan(&sourceGeneration);err!=nil||sourceGeneration!=2{t.Fatalf("wrong source generation %d %v",sourceGeneration,err)}
	if strong{
		if err:=trader2.Close();err!=nil{t.Fatal(err)}
	}else{
		if err:=claimDB2.Close();err!=nil{t.Fatal(err)}
	}
	if out:=read(sendTo(router2,body));out!=first{t.Fatal("claim outage blocked history")}
	if w:=sendTo(router2,strings.Replace(body,`"a"`,`"claim-offline"`,1));w.Code!=503||calls.Load()!=2{t.Fatal("claim outage admitted first attempt")}
	var claims int
	if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1",tenant).Scan(&claims);err!=nil||claims!=3{t.Fatalf("wrong claim count %d %v",claims,err)}
	if strong{
		var bound int
		if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1 AND generation IS NOT NULL AND octet_length(token_digest)=32 AND ((auction_id='new' AND generation=2 AND runtime_version=$3) OR (auction_id IN ('a','stranded') AND generation=1 AND runtime_version=$2))",tenant,initialVersion,nextVersion).Scan(&bound);err!=nil||bound!=3{t.Fatalf("claim binding count %d %v",bound,err)}
	}
	if err:=registryDB.Close();err!=nil{t.Fatal(err)}
	if w:=send(body);w.Code!=503||calls.Load()!=2{t.Fatal("unavailable registry fell through")}
	if err:=sourceReaderDB.Close();err!=nil{t.Fatal(err)}
	if w:=send(strings.Replace(body,`"a"`,`"unseen"`,1));w.Code!=503||calls.Load()!=2{t.Fatal("unavailable history fell through")}
	var reserved,consumed,decisions,grants,journal int64
	if err:=admin.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
		(SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1)
		FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&reserved,&consumed,&decisions,&grants,&journal);err!=nil||reserved!=202||consumed!=0||decisions!=2||grants!=2||journal!=0{t.Fatalf("financial invariants %d %d %d %d %d %v",reserved,consumed,decisions,grants,journal,err)}
	var drift int
	if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("drift %d %v",drift,err)}
	t.Log("PASS: actual dual-DB effective/source-fenced two-router first-attempt exclusion, stranded claim fails closed, history survives claim outage and runtime switch, two unique decisions/reservations/grants, no billing/drift")
}
