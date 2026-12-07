package demo

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

// Exercise the registered control/source chain and exact historical replay.
// New preparation is observational, never a durable ACK or activation.
func TestPostgresConfirmedPolicyRuntime(t *testing.T) {
	if os.Getenv("ADTECH_CONFIRMED_RUNTIME_TEST") != "1" { t.Skip("explicit disposable runtime integration required") }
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
	installer,err:=configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"));if err!=nil{t.Fatal(err)}
	verifier,err:=configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"));if err!=nil{t.Fatal(err)}
	writer,err:=configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	reader,err:=configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"));if err!=nil{t.Fatal(err)}
	publisher,err:=configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"));if err!=nil{t.Fatal(err)}
	controllerDB:=open("ADTECH_PROJECTION_CONTROLLER_DSN")
	controller,err:=configsnapshot.NewProjectionReconciler(controllerDB,reader,installer,verifier);if err!=nil{t.Fatal(err)}
	rw,err:=configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	rr,err:=configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"));if err!=nil{t.Fatal(err)}
	trader,delivery,billing:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN"),open("ADTECH_POLICY_BILLING_DSN")
	const tenant="confirmed-runtime-go"
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'campaign','USD',1000)",tenant);err!=nil{t.Fatal(err)}
	mock,err:=MockDSP("USD","0.000101");if err!=nil{t.Fatal(err)}
	var calls atomic.Int32
	dsp:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		calls.Add(1);mock.ServeHTTP(w,r)
	}))
	defer dsp.Close()
	s,d:=policyManifestFixture(t,tenant,dsp.URL+"/bid")
	first,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
	d.CredentialRevision="rev2"
	second,err:=configsnapshot.CompileRuntime(s,d);if err!=nil{t.Fatal(err)}
	if err:=writer.Put(ctx,s);err!=nil{t.Fatal(err)}
	for _,m:=range []*configsnapshot.RuntimeManifest{first,second}{
		if err:=rw.Put(ctx,m,s);err!=nil{t.Fatal(err)}
	}
	request:=func(op string, expected int64){
		t.Helper()
		if g,err:=publisher.Request(ctx,op,expected,s);err!=nil||g!=expected+1{t.Fatalf("request %d: %v",g,err)}
	}
	reconcile:=func(g int64,m *configsnapshot.RuntimeManifest){
		t.Helper()
		if err:=controller.ReconcileRegistered(ctx,tenant,g,s.Version(),m.Version(),rr);err!=nil{t.Fatal(err)}
	}
	resolver:=func(revision string) CredentialResolver {
		return func(_ context.Context,got CredentialReference)(CredentialMaterial,error){
			want:=CredentialReference{Tenant:tenant,KeyID:"producer-A_1",Revision:revision}
			if got!=want{t.Fatal("unexpected credential revision")}
			secret:=[]byte(strings.Repeat("a",32))
			if revision=="rev2"{secret=[]byte(strings.Repeat("b",32))}
			return CredentialMaterial{Reference:got,Secret:secret},nil
		}
	}
	absent:=func(g int64){
		t.Helper()
		p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,g,rr,reader,verifier,func(context.Context,CredentialReference)(CredentialMaterial,error){
			t.Fatal("unconfirmed or stale generation resolved credential")
			return CredentialMaterial{},nil
		})
		if p!=nil||err==nil{t.Fatal("unconfirmed or stale generation prepared")}
	}
	build:=func(p *PreparedPolicyRuntime,err error)http.Handler{
		t.Helper()
		if err!=nil{t.Fatal(err)}
		h,err:=p.BuildHandler(ctx,trader,delivery,billing);if err!=nil{t.Fatal(err)}
		return h
	}
	request("one",0)
	absent(1)
	// An exact registered binding alone is insufficient before independent
	// source installation and control confirmation.
	var bound int64
	if err:=controllerDB.QueryRowContext(ctx,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",tenant,s.Version(),first.Version()).Scan(&bound);err!=nil||bound!=1{t.Fatalf("bind %d: %v",bound,err)}
	absent(1)
	// A trusted control capability can assert a structurally correct receipt
	// without any actual source installation. The independent source check
	// must still reject preparation before calling the credential resolver.
	var asserted int64
	if err:=controllerDB.QueryRowContext(ctx,"SELECT adtech_config.confirm_projection($1,1,$2,$3,$4)",tenant,s.Version(),first.Version(),len(s.Routes())).Scan(&asserted);err!=nil||asserted!=1{t.Fatalf("asserted confirmation %d: %v",asserted,err)}
	if c,found,err:=reader.CurrentProjectionConfirmation(ctx,tenant);err!=nil||!found||c.Generation!=1||c.RuntimeVersion!=first.Version(){t.Fatalf("expected control receipt: %+v %v %v",c,found,err)}
	absent(1)
	reconcile(1,first)
	// A current receipt with an unavailable independent verifier must also
	// fail closed. Use a separate closed pool to preserve the valid fixture.
	unavailableDB:=open("ADTECH_POLICY_VERIFIER_DSN")
	unavailable,err:=configsnapshot.NewPolicyVerifier(unavailableDB);if err!=nil{t.Fatal(err)}
	if err:=unavailableDB.Close();err!=nil{t.Fatal(err)}
	prepared,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,1,rr,reader,unavailable,func(context.Context,CredentialReference)(CredentialMaterial,error){
		t.Fatal("unavailable source verifier resolved credential")
		return CredentialMaterial{},nil
	})
	if prepared!=nil||err==nil{t.Fatal("unavailable source verifier accepted")}
	type outcome struct{
		Status string `json:"status"`
		Authorization string `json:"authorization_id"`
		Authorized bool `json:"delivery_authorized"`
		Price int64 `json:"price_micro_cpm"`
	}
	auction:=func(h http.Handler,wantStatus int)outcome{
		t.Helper()
		req:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(`{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		req.Header.Set("Content-Type","application/json")
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=wantStatus{t.Fatalf("auction status %d want %d: %s",w.Code,wantStatus,w.Body.String())}
		var result outcome
		if wantStatus==http.StatusOK{if err:=json.Unmarshal(w.Body.Bytes(),&result);err!=nil{t.Fatal(err)}}
		return result
	}
	ackWriter,err:=configsnapshot.NewRuntimeACKWriter(open("ADTECH_ACK_WRITER_DSN"));if err!=nil{t.Fatal(err)}
	historical,err:=PreparePolicyRuntime(ctx,tenant,first.Version(),first,s,resolver("rev1"));if err!=nil{t.Fatal(err)}
	if _,err:=historical.Acknowledge(ctx,ackWriter,"worker-a","boot-1");err==nil{t.Fatal("unconfirmed preparation acknowledged")}
	confirmedRuntime,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,1,rr,reader,verifier,resolver("rev1"))
	h:=build(confirmedRuntime,err)
	receipt,err:=confirmedRuntime.Acknowledge(ctx,ackWriter,"worker-a","boot-1")
	if err!=nil||receipt.Target.Generation!=1||receipt.Target.RuntimeVersion!=first.Version()||receipt.Target.SnapshotVersion!=s.Version(){t.Fatalf("confirmed preparation ACK: %v",err)}
	grant:=auction(h,http.StatusOK)
	if grant.Status!="DELIVERY_AUTHORIZED"||!grant.Authorized||grant.Authorization==""||grant.Price!=101||calls.Load()!=1{t.Fatalf("unexpected synthetic authorization %+v calls=%d",grant,calls.Load())}
	// A valid, independently installed newer manifest cannot replay an
	// existing immutable decision under a different runtime digest.
	request("two",1)
	if _,err:=confirmedRuntime.Acknowledge(ctx,ackWriter,"worker-a","boot-2");err==nil{t.Fatal("stale prepared runtime acknowledged")}
	absent(1)
	absent(2)
	reconcile(2,second)
	auction(build(PrepareConfirmedPolicyRuntime(ctx,tenant,2,rr,reader,verifier,resolver("rev2"))),http.StatusServiceUnavailable)
	// Advance the intent inside the resolver to deterministically exercise a
	// superseded generation between initial and final confirmation reads.
	p,err:=PrepareConfirmedPolicyRuntime(ctx,tenant,2,rr,reader,verifier,func(c context.Context,ref CredentialReference)(CredentialMaterial,error){
		request("three",2)
		return resolver("rev2")(c,ref)
	})
	if p!=nil||err==nil{t.Fatal("superseded preparation escaped final check")}
	absent(2)
	absent(3)
	if calls.Load()!=1{t.Fatal("conflicting runtime re-auctioned")}
	// Reconnect using only tenant and historical generation. No retained
	// manifest bytes are passed to the runtime restoration path.
	fresh,err:=configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"));if err!=nil{t.Fatal(err)}
	old,projection,found,err:=fresh.BoundRuntime(ctx,tenant,1)
	if err!=nil||!found||old==nil||projection==nil{t.Fatalf("historical recovery %v %v",found,err)}
	if old.Version()!=first.Version()||projection.Version()!=s.Version(){t.Fatal("historical identity mismatch")}
	if replay:=auction(build(PreparePolicyRuntime(ctx,tenant,old.Version(),old,projection,resolver("rev1"))),http.StatusOK);replay!=grant||calls.Load()!=1{t.Fatalf("historical replay mismatch %+v calls=%d",replay,calls.Load())}
	var version,bidder,campaign,contract string
	if err:=admin.QueryRowContext(ctx,"SELECT config_version,bidder_id,campaign_id,contract_version FROM adtech_budget.auction_decision WHERE tenant_id=$1",tenant).Scan(&version,&bidder,&campaign,&contract);err!=nil||version!=first.Version()||bidder!="mock"||campaign!="campaign"||contract!="contract-v2"{t.Fatalf("decision identity mismatch: %v",err)}
	var reserved,consumed,decisions,grants,journal int64
	if err:=admin.QueryRowContext(ctx,`SELECT reserved_nano,consumed_nano,
		(SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1)
		FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&reserved,&consumed,&decisions,&grants,&journal);err!=nil||reserved!=101||consumed!=0||decisions!=1||grants!=1||journal!=0{t.Fatalf("financial invariants %d %d %d %d %d: %v",reserved,consumed,decisions,grants,journal,err)}
	var drift int
	if err:=admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift);err!=nil||drift!=0{t.Fatalf("financial drift %d %v",drift,err)}
	t.Log("PASS: registered confirmed generation preparation, stale and in-flight supersession rejected, new version conflict, historical reconnect replay, one reservation and no billing")
}
