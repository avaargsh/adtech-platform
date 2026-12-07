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

// Exercise real handler construction and durable request replay in a
// disposable source database. No traffic cutover, ACK or production spend.
func TestPostgresPreparedPolicyRuntime(t *testing.T) {
	if os.Getenv("ADTECH_PREPARED_RUNTIME_TEST") != "1" { t.Skip("explicit disposable runtime integration required") }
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
	trader,delivery,billing:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN"),open("ADTECH_POLICY_DELIVERY_DSN"),open("ADTECH_POLICY_BILLING_DSN")
	const tenant="prepared-runtime-go"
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
	for _,m:=range []*configsnapshot.RuntimeManifest{first,second}{
		if n,err:=installer.InstallVerified(ctx,m,s);err!=nil||n!=1{t.Fatalf("install %d %v",n,err)}
		if n,err:=verifier.Verify(ctx,m.Version(),s);err!=nil||n!=1{t.Fatalf("readback %d %v",n,err)}
	}
	build:=func(m *configsnapshot.RuntimeManifest,revision string)http.Handler{
		t.Helper()
		ref:=CredentialReference{Tenant:tenant,KeyID:"producer-A_1",Revision:revision}
		p,err:=PreparePolicyRuntime(ctx,tenant,m.Version(),m,s,func(_ context.Context,got CredentialReference)(CredentialMaterial,error){
			if got!=ref{t.Fatal("unexpected credential revision")}
			secret:=[]byte(strings.Repeat("a",32));if revision=="rev2"{secret=[]byte(strings.Repeat("b",32))}
			return CredentialMaterial{Reference:got,Secret:secret},nil
		})
		if err!=nil{t.Fatal(err)}
		h,err:=p.BuildHandler(ctx,trader,delivery,billing);if err!=nil{t.Fatal(err)}
		return h
	}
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
	h:=build(first,"rev1")
	grant:=auction(h,http.StatusOK)
	if grant.Status!="DELIVERY_AUTHORIZED"||!grant.Authorized||grant.Authorization==""||grant.Price!=101||calls.Load()!=1{t.Fatalf("unexpected synthetic authorization %+v calls=%d",grant,calls.Load())}
	// A valid, independently installed newer manifest cannot replay an
	// existing immutable decision under a different runtime digest.
	auction(build(second,"rev2"),http.StatusServiceUnavailable)
	if calls.Load()!=1{t.Fatal("conflicting runtime re-auctioned")}
	// Reconstruct from exact original canonical bytes, not current tuning
	// settings, and recover the previously committed authorization.
	old,err:=configsnapshot.RestoreRuntime(s,tenant,first.Version(),first.Canonical());if err!=nil{t.Fatal(err)}
	if replay:=auction(build(old,"rev1"),http.StatusOK);replay!=grant||calls.Load()!=1{t.Fatalf("historical replay mismatch %+v calls=%d",replay,calls.Load())}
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
	t.Log("PASS: real prepared manifest handler, immutable runtime digest in decision, conflicting-version fail closed before DSP, exact historical replay, one reservation and no billing")
}
