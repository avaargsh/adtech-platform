package demo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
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
	_ "github.com/lib/pq"
)

func TestPrepareRegisteredPolicyRuntimeMissingAuthority(t *testing.T) {
	calls := 0
	resolve := func(_ context.Context, ref CredentialReference) (CredentialMaterial, error) {
		calls++
		return CredentialMaterial{Reference: ref, Secret: make([]byte, 32)}, nil
	}
	for _, registry := range []*configsnapshot.RuntimeRegistryReader{nil, &configsnapshot.RuntimeRegistryReader{}} {
		p, err := PrepareRegisteredPolicyRuntime(context.Background(), "tenant", "runtime-sha256:"+strings.Repeat("0", 64), registry, resolve)
		if p != nil || err == nil || calls != 0 {
			t.Fatal("missing registry authority resolved credentials or prepared a runtime")
		}
	}
}

// Test the persisted control registry -> source installation -> synthetic
// auction -> historical digest -> fresh registry reader -> replay path.
// The admin decision query is a fixture, not a runtime decision reader.
func TestPostgresRegisteredPolicyRuntime(t *testing.T) {
	if os.Getenv("ADTECH_REGISTERED_RUNTIME_TEST") != "1" {
		t.Skip("explicit disposable two-database runtime integration required")
	}
	testPostgresRegisteredPolicyRuntime(t, false, false, false, false)
}

func TestPostgresHistoricalDecisionRuntime(t *testing.T) {
	if os.Getenv("ADTECH_HISTORICAL_RUNTIME_TEST") != "1" {
		t.Skip("explicit disposable decision recovery integration required")
	}
	testPostgresRegisteredPolicyRuntime(t, true, false, false, false)
}

// Combine both independent authority chains without treating ACK as serving
// permission. The test invokes the synthetic handler in-process only.
func TestPostgresACKHistoricalDecisionRuntime(t *testing.T) {
	if os.Getenv("ADTECH_ACK_HISTORICAL_RUNTIME_TEST") != "1" {
		t.Skip("explicit disposable ACK and historical decision integration required")
	}
	testPostgresRegisteredPolicyRuntime(t, true, true, false, false)
}

func TestPostgresHistoricalReplayOnly(t *testing.T) {
	if os.Getenv("ADTECH_HISTORICAL_REPLAY_TEST") != "1" {
		t.Skip("explicit disposable replay-only integration required")
	}
	testPostgresRegisteredPolicyRuntime(t, true, true, true, false)
}

// Activation remains observational here: the fixture invokes handlers directly,
// not through a serving fence. Historical replay must leave effective and ACK
// authority untouched even after a new runtime digest becomes effective.
func TestPostgresActivatedHistoricalReplay(t *testing.T) {
	if os.Getenv("ADTECH_ACTIVATED_HISTORICAL_REPLAY_TEST") != "1" {
		t.Skip("explicit disposable activation and replay integration required")
	}
	testPostgresRegisteredPolicyRuntime(t, true, true, true, true)
}

func testPostgresRegisteredPolicyRuntime(t *testing.T, decisionLookup, ackMode, replayOnly, activationMode bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(name string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(name)
		if dsn == "" { t.Fatalf("missing %s", name) }
		db, err := sql.Open("postgres", dsn)
		if err != nil { t.Fatal(err) }
		t.Cleanup(func() { db.Close() })
		if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
		return db
	}
	admin := open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	registryDB := open("ADTECH_RUNTIME_READER_DSN")
	runtimeWriterDB := open("ADTECH_RUNTIME_WRITER_DSN")
	var controlDatabase, sourceDatabase string
	if err := registryDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&controlDatabase); err != nil { t.Fatal(err) }
	if err := admin.QueryRowContext(ctx, "SELECT current_database()").Scan(&sourceDatabase); err != nil { t.Fatal(err) }
	if controlDatabase == sourceDatabase { t.Fatal("control and source must be distinct databases") }

	writer, err := configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"))
	if err != nil { t.Fatal(err) }
	reader, err := configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"))
	if err != nil { t.Fatal(err) }
	publisher, err := configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"))
	if err != nil { t.Fatal(err) }
	rw, err := configsnapshot.NewRuntimeRegistryWriter(runtimeWriterDB)
	if err != nil { t.Fatal(err) }
	rr, err := configsnapshot.NewRuntimeRegistryReader(registryDB)
	if err != nil { t.Fatal(err) }
	installer, err := configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"))
	if err != nil { t.Fatal(err) }
	verifier, err := configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
	if err != nil { t.Fatal(err) }
	controller, err := configsnapshot.NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"), reader, installer, verifier)
	if err != nil { t.Fatal(err) }
	trader, delivery, billing := open("ADTECH_POLICY_GATEWAY_TRADER_DSN"), open("ADTECH_POLICY_DELIVERY_DSN"), open("ADTECH_POLICY_BILLING_DSN")
	tenant := "registered-prepared-runtime-go"
	if decisionLookup { tenant = "decision-history-runtime-go" }
	if ackMode { tenant = "ack-history-runtime-go" }
	if replayOnly { tenant = "decision-replay-only-go" }
	if activationMode { tenant = "activated-history-replay-go" }
	if _, err := admin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ($1,'campaign','USD',1000)", tenant); err != nil { t.Fatal(err) }

	mock, err := MockDSP("USD", "0.000101")
	if err != nil { t.Fatal(err) }
	var calls atomic.Int32
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		mock.ServeHTTP(w, r)
	}))
	defer dsp.Close()

	s, d := policyManifestFixture(t, tenant, dsp.URL+"/bid")
	if err := writer.Put(ctx, s); err != nil { t.Fatal(err) }
	stage := func(op string, expected int64, draft configsnapshot.RuntimeDraft) string {
		t.Helper()
		m, err := configsnapshot.CompileRuntime(s, draft)
		if err != nil { t.Fatal(err) }
		if err := rw.Put(ctx, m, s); err != nil { t.Fatal(err) }
		g, err := publisher.Request(ctx, op, expected, s)
		if err != nil || g != expected+1 { t.Fatalf("publish generation %d: %v", g, err) }
		if err := controller.ReconcileRegistered(ctx, tenant, g, s.Version(), m.Version(), rr); err != nil { t.Fatal(err) }
		return m.Version()
	}
	// The preparation path accepts only a trusted tenant and digest. The
	// staging closure does not retain or return full manifest bytes.
	firstVersion := stage("registered-first", 0, d)

	resolutions := 0
	resolve := func(revision string) CredentialResolver {
		return func(_ context.Context, got CredentialReference) (CredentialMaterial, error) {
			resolutions++
			want := CredentialReference{Tenant: tenant, KeyID: "producer-A_1", Revision: revision}
			if got != want { t.Fatal("unexpected credential identity or revision") }
			secret := []byte(strings.Repeat("a", 32))
			if revision == "rev2" { secret = []byte(strings.Repeat("b", 32)) }
			return CredentialMaterial{Reference: got, Secret: secret}, nil
		}
	}
	const worker = "historical-replay-worker-1"
	var acker *configsnapshot.RuntimePreparationAcker
	if ackMode {
		acker, err = configsnapshot.NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
		if err != nil { t.Fatal(err) }
	}
	var activator *configsnapshot.RuntimeActivator
	if activationMode {
		activator, err = configsnapshot.NewRuntimeActivator(open("ADTECH_RUNTIME_ACTIVATOR_DSN"), rr)
		if err != nil { t.Fatal(err) }
	}
	checkEffective := func(registry *configsnapshot.RuntimeRegistryReader, generation int64, digest string) {
		t.Helper()
		if !activationMode { return }
		a, m, snap, found, err := registry.EffectiveRuntime(ctx, tenant)
		if err != nil { t.Fatal(err) }
		if generation == 0 {
			if found || m != nil || snap != nil || a.Generation != 0 { t.Fatal("preparation automatically activated a runtime") }
			return
		}
		if !found || m == nil || snap == nil || a.Generation != generation ||
			a.ExpectedEffectiveGeneration != generation-1 || a.OperationID != fmt.Sprintf("activate-history-%d", generation) ||
			a.RuntimeVersion != digest || a.SnapshotVersion != s.Version() ||
			m.Version() != digest || snap.Version() != s.Version() || len(a.WorkerIDs) != 1 || a.WorkerIDs[0] != worker {
			t.Fatalf("effective runtime mismatch: %+v found=%t", a, found)
		}
	}
	activate := func(generation int64, digest string) {
		t.Helper()
		if !activationMode { return }
		if err := activator.Activate(ctx, tenant, configsnapshot.RuntimeActivation{
			Generation: generation, ExpectedEffectiveGeneration: generation-1,
			OperationID: fmt.Sprintf("activate-history-%d", generation),
			SnapshotVersion: s.Version(), RuntimeVersion: digest, WorkerIDs: []string{worker},
		}); err != nil { t.Fatal(err) }
		checkEffective(rr, generation, digest)
	}
	checkACK := func(registry *configsnapshot.RuntimeRegistryReader, generation int64, digest string) {
		t.Helper()
		a, found, err := registry.CurrentPreparationACK(ctx, tenant, worker)
		want := configsnapshot.RuntimePreparationACK{Generation:generation, WorkerID:worker, SnapshotVersion:s.Version(), RuntimeVersion:digest}
		if err != nil || !found || a != want { t.Fatalf("current ACK mismatch: %+v %v %v", a, found, err) }
	}
	build := func(registry *configsnapshot.RuntimeRegistryReader, digest, revision string) http.Handler {
		t.Helper()
		if ackMode {
			generation := int64(1)
			if revision == "rev2" { generation = 2 }
			p, err := PrepareConfirmedPolicyRuntime(ctx, tenant, generation, registry, reader, verifier, resolve(revision))
			if err != nil { t.Fatal(err) }
			if p.config.Version != digest { t.Fatal("confirmed preparation chose the wrong runtime") }
			h, err := p.BuildAndAcknowledge(ctx, worker, acker, trader, delivery, billing)
			if err != nil || h == nil { t.Fatalf("build and ACK: %v",err) }
			checkACK(registry,generation,digest)
			return h
		}
		p, err := PrepareRegisteredPolicyRuntime(ctx, tenant, digest, registry, resolve(revision))
		if err != nil { t.Fatal(err) }
		h, err := p.BuildHandler(ctx, trader, delivery, billing)
		if err != nil { t.Fatal(err) }
		return h
	}
	type outcome struct {
		Status string `json:"status"`
		Authorization string `json:"authorization_id"`
		Authorized bool `json:"delivery_authorized"`
		Price int64 `json:"price_micro_cpm"`
	}
	sendAuction := func(h http.Handler, wantStatus int) outcome {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/auction", strings.NewReader(`{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != wantStatus { t.Fatalf("auction status %d want %d: %s", w.Code, wantStatus, w.Body.String()) }
		var result outcome
		if wantStatus == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil { t.Fatal(err) }
		}
		return result
	}

	firstHandler := build(rr, firstVersion, "rev1")
	checkEffective(rr, 0, "")
	activate(1, firstVersion)
	grant := sendAuction(firstHandler, http.StatusOK)
	if grant.Status != "DELIVERY_AUTHORIZED" || !grant.Authorized || grant.Authorization == "" || grant.Price != 101 || calls.Load() != 1 {
		t.Fatalf("unexpected synthetic authorization %+v calls=%d", grant, calls.Load())
	}
	d.CredentialRevision = "rev2"
	secondVersion := stage("registered-second", 1, d)
	if firstVersion == secondVersion { t.Fatal("changed revision did not change runtime digest") }
	checkEffective(rr, 1, firstVersion)
	if ackMode {
		if a,found,err := rr.CurrentPreparationACK(ctx,tenant,worker); err!=nil || found || a!=(configsnapshot.RuntimePreparationACK{}) {
			t.Fatalf("superseded first ACK presented as current: %+v %v %v",a,found,err)
		}
	}
	confirmation, found, err := reader.CurrentProjectionConfirmation(ctx, tenant)
	if err != nil || !found || confirmation.Generation != 2 || confirmation.RuntimeVersion != secondVersion {
		t.Fatalf("unexpected current projection confirmation %+v %v %v", confirmation, found, err)
	}
	secondHandler := build(rr, secondVersion, "rev2")
	checkEffective(rr, 1, firstVersion)
	activate(2, secondVersion)
	sendAuction(secondHandler, http.StatusServiceUnavailable)
	if calls.Load() != 1 { t.Fatal("conflicting runtime re-auctioned") }

	// Close the original runtime-reader pool and use a new independent
	// restricted login. Obtain the old digest only from the durable decision.
	if err := registryDB.Close(); err != nil { t.Fatal(err) }
	fresh, err := configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	if err != nil { t.Fatal(err) }
	var recordedVersion, bidder, campaign, contract string
	if err := admin.QueryRowContext(ctx, "SELECT config_version,bidder_id,campaign_id,contract_version FROM adtech_budget.auction_decision WHERE tenant_id=$1", tenant).Scan(&recordedVersion, &bidder, &campaign, &contract); err != nil || recordedVersion != firstVersion || bidder != "mock" || campaign != "campaign" || contract != "contract-v2" {
		t.Fatalf("decision identity mismatch: %v", err)
	}
	var historicalHandler http.Handler
	if decisionLookup {
		// The fixture above verifies persisted state, but the recovery API is
		// given only normalized request identity and two restricted readers.
		sourceReaderDB := open("ADTECH_HISTORICAL_READER_DSN")
		var readerDatabase string
		if err:=sourceReaderDB.QueryRowContext(ctx,"SELECT current_database()").Scan(&readerDatabase);err!=nil||readerDatabase!=sourceDatabase{t.Fatalf("historical reader source database mismatch: %v",err)}
		history, err := decision.NewHistoricalReader(sourceReaderDB)
		if err != nil { t.Fatal(err) }
		request := decision.HistoricalRequest{TenantID:tenant,AuctionID:"a",ImpressionID:"i",Auction:auction.Request{Currency:"USD",Floor:1}}
		bad := request; bad.Auction.Floor++
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,bad,history,fresh,resolve("rev1"));p!=nil||found||err==nil||resolutions!=2{t.Fatal("changed request reached credentials")}
		bad=request;bad.Auction.Currency="EUR"
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,bad,history,fresh,resolve("rev1"));p!=nil||found||err==nil||resolutions!=2{t.Fatal("changed currency reached credentials")}
		bad=request;bad.AuctionID="absent"
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,bad,history,fresh,resolve("rev1"));p!=nil||found||err!=nil||resolutions!=2{t.Fatal("missing decision was not clean absence")}
		bad=request;bad.TenantID=tenant+"-other"
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,bad,history,fresh,resolve("rev1"));p!=nil||found||err!=nil||resolutions!=2{t.Fatal("other tenant lookup crossed key boundary")}
		// A committed decision with no matching registry record is an error,
		// not permission to choose a currently available manifest.
		fixtureStore,err:=decision.New(trader)
		if err!=nil{t.Fatal(err)}
		if _,err:=fixtureStore.Record(ctx,decision.Request{TenantID:bad.TenantID,AuctionID:bad.AuctionID,ImpressionID:bad.ImpressionID,Auction:bad.Auction,ConfigVersion:firstVersion},nil);err!=nil{t.Fatal(err)}
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,bad,history,fresh,resolve("rev1"));p!=nil||found||err==nil||resolutions!=2{t.Fatal("missing registry record was treated as absence")}
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,request,history,rr,resolve("rev1"));p!=nil||found||err==nil||resolutions!=2{t.Fatal("unavailable control registry was treated as absence")}
		p,found,err:=PrepareHistoricalDecisionRuntime(ctx,request,history,fresh,resolve("rev1"))
		if err!=nil||!found||p==nil||p.config.Version!=firstVersion{t.Fatalf("historical decision preparation failed: %v %v",found,err)}
		if ackMode {
			if h,err:=p.BuildAndAcknowledge(ctx,"historical-only-worker",acker,trader,delivery,billing);err==nil||h!=nil {
				t.Fatal("historical decision preparation could acknowledge a current runtime")
			}
			checkACK(fresh,2,secondVersion)
		}
		historicalHandler,err=p.BuildHandler(ctx,trader,delivery,billing)
		if err!=nil{t.Fatal(err)}
		if replayOnly {
			// No secret resolver, billing pool, demand engine or decision writer
			// is needed by this entry point. It returns only a bound auction handler.
			h,found,err:=PrepareHistoricalReplayHandler(ctx,request,history,fresh,trader,delivery)
			if err!=nil||!found||h==nil||resolutions!=3{t.Fatalf("replay-only preparation failed %v %v",found,err)}
			for _,badBody:=range []string{
				`{"auction_id":"new","impression_id":"i","currency":"USD","floor":0.000001}`,
				`{"auction_id":"a","impression_id":"new","currency":"USD","floor":0.000001}`,
				`{"auction_id":"a","impression_id":"i","currency":"EUR","floor":0.000001}`,
				`{"auction_id":"a","impression_id":"i","currency":"USD","floor":0.000002}`,
			}{
				r:=httptest.NewRequest(http.MethodPost,"/v1/auction",strings.NewReader(badBody)).WithContext(ctx)
				r.Header.Set("Content-Type","application/json")
				w:=httptest.NewRecorder();h.ServeHTTP(w,r)
				if w.Code!=http.StatusServiceUnavailable||calls.Load()!=1{t.Fatalf("unbound request escaped replay gateway %d",w.Code)}
			}
			w:=httptest.NewRecorder()
			h.ServeHTTP(w,httptest.NewRequest(http.MethodPost,"/v1/impressions",strings.NewReader("{}")).WithContext(ctx))
			if w.Code!=http.StatusNotFound{t.Fatalf("replay gateway exposed impression route %d",w.Code)}
			bad:=request;bad.AuctionID="absent"
			if h,found,err:=PrepareHistoricalReplayHandler(ctx,bad,history,fresh,trader,delivery);err!=nil||found||h!=nil{t.Fatal("absence was not distinct")}
			bad=request;bad.Auction.Floor++
			if h,found,err:=PrepareHistoricalReplayHandler(ctx,bad,history,fresh,trader,delivery);err==nil||found||h!=nil{t.Fatal("mismatched request prepared")}
			bad=request;bad.TenantID=tenant+"-other"
			if h,found,err:=PrepareHistoricalReplayHandler(ctx,bad,history,fresh,trader,delivery);err==nil||found||h!=nil{t.Fatal("missing registry record became absence")}
			// Independent authority outages must remain errors, not absence
			// or a reason to fall back to a full auction handler.
			if unavailable,found,err:=PrepareHistoricalReplayHandler(ctx,request,history,rr,trader,delivery);unavailable!=nil||found||err==nil{t.Fatal("closed registry prepared replay")}
			closedTrader:=open("ADTECH_POLICY_GATEWAY_TRADER_DSN")
			if err:=closedTrader.Close();err!=nil{t.Fatal(err)}
			if unavailable,found,err:=PrepareHistoricalReplayHandler(ctx,request,history,fresh,closedTrader,delivery);unavailable!=nil||found||err==nil{t.Fatal("closed trader prepared replay")}
			closedDelivery:=open("ADTECH_POLICY_DELIVERY_DSN")
			if err:=closedDelivery.Close();err!=nil{t.Fatal(err)}
			if unavailable,found,err:=PrepareHistoricalReplayHandler(ctx,request,history,fresh,trader,closedDelivery);unavailable!=nil||found||err==nil{t.Fatal("closed delivery authority prepared replay")}
			cancelled,stop:=context.WithCancel(ctx);stop()
			if unavailable,found,err:=PrepareHistoricalReplayHandler(cancelled,request,history,fresh,trader,delivery);unavailable!=nil||found||err!=context.Canceled{t.Fatal("cancelled replay prepared")}
			if calls.Load()!=1||resolutions!=3{t.Fatal("failed replay preparation reached demand or credentials")}
			checkEffective(fresh,2,secondVersion)
			checkACK(fresh,2,secondVersion)
			historicalHandler=h
		}
		if err:=sourceReaderDB.Close();err!=nil{t.Fatal(err)}
		if p,found,err:=PrepareHistoricalDecisionRuntime(ctx,request,history,fresh,resolve("rev1"));p!=nil||found||err==nil||resolutions!=3{t.Fatal("closed decision reader was treated as absence")}
		if replayOnly {
			if h,found,err:=PrepareHistoricalReplayHandler(ctx,request,history,fresh,trader,delivery);h!=nil||found||err==nil{t.Fatal("closed decision reader prepared replay")}
		}
	} else {
		historicalHandler=build(fresh, recordedVersion, "rev1")
	}
	if replay := sendAuction(historicalHandler, http.StatusOK); replay != grant || calls.Load() != 1 {
		t.Fatalf("historical replay mismatch %+v calls=%d", replay, calls.Load())
	}
	if resolutions != 3 { t.Fatalf("unexpected credential resolution count %d", resolutions) }
	checkEffective(fresh, 2, secondVersion)
	if ackMode {
		checkACK(fresh,2,secondVersion)
		a,found,err:=fresh.CurrentPreparationACK(ctx,tenant,"historical-only-worker")
		if err!=nil||found||a!=(configsnapshot.RuntimePreparationACK{}){t.Fatalf("unexpected historical-only ACK: %+v %v %v",a,found,err)}
		t.Log("PASS: current generation ACK unchanged by exact historical decision recovery; history cannot issue current ACK")
	}

	// Digest-valid and structurally correlated SQL bytes can still be
	// noncanonical. Never resolve credentials on a bad or absent record.
	m, err := configsnapshot.CompileRuntime(s, d)
	if err != nil { t.Fatal(err) }
	raw := append([]byte(" "), m.Canonical()...)
	badVersion := fmt.Sprintf("runtime-sha256:%x", sha256.Sum256(raw))
	if _, err := runtimeWriterDB.ExecContext(ctx, "SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)", tenant, badVersion, s.Version(), raw); err != nil { t.Fatal(err) }
	for _, bad := range []struct{ tenant, version string; registry *configsnapshot.RuntimeRegistryReader }{
		{tenant, "runtime-sha256:"+strings.Repeat("0", 64), fresh},
		{"another-tenant", recordedVersion, fresh},
		{tenant, badVersion, fresh},
		{tenant, recordedVersion, rr}, // closed original pool
	} {
		p, err := PrepareRegisteredPolicyRuntime(ctx, bad.tenant, bad.version, bad.registry, resolve("rev1"))
		if p != nil || err == nil || resolutions != 3 || calls.Load() != 1 { t.Fatal("failed registry lookup prepared or resolved runtime") }
	}
	var reserved, consumed, decisions, grants, journal int64
	if err := admin.QueryRowContext(ctx, `SELECT reserved_nano,consumed_nano,
		(SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
		(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1)
		FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`, tenant).Scan(&reserved, &consumed, &decisions, &grants, &journal); err != nil || reserved != 101 || consumed != 0 || decisions != 1 || grants != 1 || journal != 0 {
		t.Fatalf("financial invariants %d %d %d %d %d: %v", reserved, consumed, decisions, grants, journal, err)
	}
	var drift int
	if err := admin.QueryRowContext(ctx, "SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&drift); err != nil || drift != 0 {
		t.Fatalf("financial drift %d: %v", drift, err)
	}
	if activationMode {
		controlAdmin := open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
		var receipts, workers int
		if err := controlAdmin.QueryRowContext(ctx, "SELECT count(*) FROM adtech_config.runtime_activation WHERE tenant_id=$1", tenant).Scan(&receipts); err != nil || receipts != 2 {
			t.Fatalf("unexpected activation receipts %d: %v", receipts, err)
		}
		if err := controlAdmin.QueryRowContext(ctx, "SELECT count(*) FROM adtech_config.runtime_activation_worker WHERE tenant_id=$1", tenant).Scan(&workers); err != nil || workers != 2 {
			t.Fatalf("unexpected activation worker evidence %d: %v", workers, err)
		}
		t.Log("PASS: desired and preparation do not activate; explicit effective generation change preserves original replay, current ACK, activation receipt counts and financial invariants")
	}
	t.Log("PASS: persisted historical runtime loaded by recorded digest through fresh restricted control login; revision mismatch fails closed; no duplicate DSP, decision, grant or reservation; no billing")
}
