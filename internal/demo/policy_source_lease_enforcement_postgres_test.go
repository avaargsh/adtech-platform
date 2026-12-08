package demo

import (
	"context"
	"database/sql"
	"encoding/json"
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
	"github.com/lib/pq"
)

// Real source20/control9, actual login identities and independent backends.
func TestPostgresSourceWorkerLeaseEnforcement(t *testing.T) {
	if os.Getenv("ADTECH_SOURCE_LEASE_ENFORCEMENT_TEST") != "1" {
		t.Skip("disposable source20/control9 required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	open := func(env string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(env)
		if dsn == "" {
			t.Fatalf("missing %s", env)
		}
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		t.Cleanup(func() { db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		return db
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	fail := func(err error) {
		t.Helper()
		if err == nil {
			t.Fatal("unexpected success")
		}
	}
	code := func(err error, want string) {
		t.Helper()
		var e *pq.Error
		if !errors.As(err, &e) || string(e.Code) != want {
			t.Fatalf("SQLSTATE want %s: %v", want, err)
		}
	}
	admin := open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	projectorDB := open("ADTECH_SOURCE_LEASE_PROJECTOR_DSN")
	enablerDB := open("ADTECH_SOURCE_LEASE_ENABLER_DSN")
	aDB, bDB, cDB, dDB := open("ADTECH_LEASED_ONE_DSN"), open("ADTECH_LEASED_TWO_DSN"), open("ADTECH_LEASED_THREE_DSN"), open("ADTECH_LEASED_FOUR_DSN")
	peerDB := open("ADTECH_LEASED_ONE_DSN")
	oldDB := open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	legacyDB := open("ADTECH_POLICY_GATEWAY_TRADER_DSN")
	delivery := open("ADTECH_POLICY_DELIVERY_DSN")
	epochDB := open("ADTECH_ADMISSION_PROJECTOR_DSN")
	controlDB := open("ADTECH_WORKER_LEASE_EVIDENCE_DSN")
	var sourceName, controlName string
	must(admin.QueryRowContext(ctx, "SELECT current_database()").Scan(&sourceName))
	must(controlDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&controlName))
	if sourceName == controlName {
		t.Fatal("separate source and control DB required")
	}
	writer, _ := configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"))
	reader, _ := configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"))
	publisher, _ := configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"))
	rw, _ := configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	rr, _ := configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	installer, _ := configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"))
	verifier, _ := configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
	reconciler, err := configsnapshot.NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"), reader, installer, verifier)
	must(err)
	acker, _ := configsnapshot.NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
	activator, _ := configsnapshot.NewRuntimeActivator(open("ADTECH_RUNTIME_ACTIVATOR_DSN"), rr)
	epoch, _ := decision.NewEpochProjector(epochDB)
	controllerDB := open("ADTECH_WORKER_LEASE_CONTROLLER_DSN")
	control, _ := configsnapshot.NewWorkerLeaseController(controllerDB)
	evidence, _ := configsnapshot.NewWorkerLeaseEvidenceReader(controlDB)
	controlReader, _ := configsnapshot.NewWorkerLeaseReader(open("ADTECH_WORKER_LEASE_READER_DSN"))
	projector, _ := decision.NewSourceWorkerLeaseProjector(projectorDB)
	retirer, err := decision.NewWorkerLeaseRetirer(projector, control)
	must(err)
	enabler, _ := decision.NewSourceLeaseEnabler(enablerDB)
	history, err := decision.NewHistoricalReader(open("ADTECH_HISTORICAL_READER_DSN"))
	must(err)
	const tenant = "source-lease-enforcement-go"
	auditor, err := decision.NewFirstAttemptAuditReader(open("ADTECH_FIRST_ATTEMPT_AUDIT_DSN"))
	must(err)
	auditRecovery := func(id string, want decision.FirstAttemptRecoveryDisposition, claim, head int64) {
		t.Helper()
		page, err := auditor.List(ctx, decision.FirstAttemptAuditQuery{TenantID: tenant, Limit: 100})
		must(err)
		for _, entry := range page.Entries {
			if entry.Key.AuctionID == id && entry.Key.ImpressionID == "i" {
				if entry.Recovery.Disposition != want || entry.ClaimGeneration != claim || entry.SourceGeneration != head || entry.Recovery.ClaimedAt == nil || entry.Recovery.ReservationPresent {
					t.Fatalf("recovery evidence for %s: %+v", id, entry)
				}
				return
			}
		}
		t.Fatalf("missing recovery evidence for %s", id)
	}
	key := func(g int64, w, l string) configsnapshot.WorkerLeaseKey {
		return configsnapshot.WorkerLeaseKey{TenantID: tenant, Generation: g, WorkerID: w, LeaseID: l}
	}
	a, b, c, d := key(1, "worker-a", "lease-a"), key(1, "worker-b", "lease-b"), key(1, "worker-c", "lease-c"), key(2, "worker-a", "lease-d")
	_, err = admin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)", tenant)
	must(err)
	mock, err := MockDSP("USD", "0.000101")
	must(err)
	var calls atomic.Int32
	dspEntered, releaseDSP := make(chan struct{}), make(chan struct{})
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(dspEntered)
			select {
			case <-releaseDSP:
			case <-r.Context().Done():
				return
			}
		}
		mock.ServeHTTP(w, r)
	}))
	defer dsp.Close()
	s, draft := policyManifestFixture(t, tenant, dsp.URL+"/bid")
	m, err := configsnapshot.CompileRuntime(s, draft)
	must(err)
	must(writer.Put(ctx, s))
	must(rw.Put(ctx, m, s))
	stage := func(g int64, keys []configsnapshot.WorkerLeaseKey, pools []*sql.DB) []*StagedWorkerRuntime {
		t.Helper()
		if got, err := publisher.Request(ctx, fmt.Sprintf("publish-%d", g), g-1, s); err != nil || got != g {
			t.Fatalf("publish %d %v", got, err)
		}
		must(reconciler.ReconcileRegistered(ctx, tenant, g, s.Version(), m.Version(), rr))
		p, err := PrepareConfirmedPolicyRuntime(ctx, tenant, g, rr, reader, verifier, func(_ context.Context, ref CredentialReference) (CredentialMaterial, error) {
			return CredentialMaterial{Reference: ref, Secret: []byte(strings.Repeat("x", 32))}, nil
		})
		must(err)
		wrong, err := p.BuildAndStageLeasedWorkerRuntime(ctx, keys[0], acker, oldDB, delivery)
		if err == nil || wrong != nil {
			t.Fatal("unleased pool staged")
		}
		var stages []*StagedWorkerRuntime
		var workers []string
		for i, k := range keys {
			st, err := p.BuildAndStageLeasedWorkerRuntime(ctx, k, acker, pools[i], delivery)
			must(err)
			stages = append(stages, st)
			workers = append(workers, k.WorkerID)
		}
		must(activator.Activate(ctx, tenant, configsnapshot.RuntimeActivation{Generation: g, ExpectedEffectiveGeneration: g - 1, OperationID: fmt.Sprintf("activate-%d", g), SnapshotVersion: s.Version(), RuntimeVersion: m.Version(), WorkerIDs: workers}))
		must(ProjectEffectiveSourceEpoch(ctx, tenant, g, g-1, rr, epoch))
		return stages
	}
	stages := stage(1, []configsnapshot.WorkerLeaseKey{a, b, c}, []*sql.DB{aDB, bDB, cDB})
	leaseStore := func(db *sql.DB, k configsnapshot.WorkerLeaseKey) *decision.FencedStore {
		t.Helper()
		st, e := decision.NewLeasedFencedStore(db, k, m.Version())
		must(e)
		return st
	}
	aStore, bStore, cStore := leaseStore(aDB, a), leaseStore(bDB, b), leaseStore(cDB, c)
	old, err := decision.NewFencedStore(oldDB, tenant, 1, m.Version(), a.WorkerID)
	must(err)
	request := func(id string) decision.Request {
		return decision.Request{TenantID: tenant, AuctionID: id, ImpressionID: "i", ConfigVersion: m.Version(), Auction: auction.Request{Currency: "USD", Floor: 1}}
	}
	claim := func(st *decision.FencedStore, id string) *decision.FirstClaim {
		t.Helper()
		cl, e := st.Claim(ctx, request(id))
		must(e)
		if cl == nil {
			t.Fatal("no new claim")
		}
		return cl
	}
	rejectClaim := func(st *decision.FencedStore, id string) {
		t.Helper()
		cl, e := st.Claim(ctx, request(id))
		if e == nil || cl != nil {
			t.Fatalf("%s unexpected claim", id)
		}
	}
	// Legacy tenant before opt-in, including claims that will be left unresolved.
	before := claim(old, "before")
	_, err = old.Commit(ctx, before, nil)
	must(err)
	abandoned := claim(old, "old-pending")
	rejectClaim(aStore, "premature")
	for _, db := range []*sql.DB{aDB, projectorDB, oldDB, epochDB, admin} {
		wrong, _ := decision.NewSourceLeaseEnabler(db)
		fail(wrong.Enable(ctx, tenant, 1, "wrong"))
	}
	_, err = aDB.ExecContext(ctx, "SELECT adtech_budget.enable_source_worker_lease_enforcement($1,1,'wrong')", tenant)
	code(err, "42501")
	fail(enabler.Enable(ctx, tenant, 2, "wrong-gen"))
	must(enabler.Enable(ctx, tenant, 1, "enable-one"))
	must(enabler.Enable(ctx, tenant, 1, "enable-one"))
	fail(enabler.Enable(ctx, tenant, 1, "reinterpret"))
	rejectClaim(old, "old-bypass")
	_, err = old.Commit(ctx, abandoned, nil)
	code(err, "40001")
	rejectClaim(aStore, "no-grant")
	token := strings.Repeat("a", 64)
	const rawClaim = "SELECT adtech_budget.claim_leased_first_auction($1,$2,'i','USD',1,$3,1,$4,$5,$6)"
	const rawRecord = "SELECT * FROM adtech_budget.record_leased_claimed_auction($1,$2,'i','USD',1,$3,1,$4,$5,$6,NULL,NULL,NULL,NULL,NULL)"
	raw := func(db *sql.DB, q, id, w, l, tok string) error {
		_, err := db.ExecContext(ctx, q, tenant, id, m.Version(), w, tok, l)
		return err
	}
	_, err = legacyDB.ExecContext(ctx, "SELECT * FROM adtech_budget.record_auction_decision($1,'legacy-bypass','i','USD',1,$2,NULL,NULL,NULL,NULL,NULL)", tenant, m.Version())
	code(err, "40001")
	code(raw(oldDB, rawClaim, "old-leased", a.WorkerID, a.LeaseID, token), "42501")
	for _, q := range []string{
		"SELECT * FROM adtech_budget.auction_admission_claim",
		"SELECT adtech_budget.claim_first_auction_internal('t','a','i','USD',1,'r',1,'w','tok',NULL)",
		"SELECT adtech_budget.reserve_candidate('t','c','a','i','USD',1,'v','mock','b')",
		"SELECT adtech_budget.revoke_source_worker_lease('t',1,'w','l',0,'op')",
		"SELECT adtech_budget.claim_first_auction('t','a','i','USD',1,'r',1,'w','tok')",
	} {
		_, err = aDB.ExecContext(ctx, q)
		code(err, "42501")
	}
	// Project actual live control evidence into the source for independent logins.
	grant := func(k configsnapshot.WorkerLeaseKey, login string, ttl time.Duration) decision.SourceLeaseReceipt {
		t.Helper()
		rev, err := control.Issue(ctx, k, ttl)
		must(err)
		if rev != 1 {
			t.Fatal("unexpected initial revision")
		}
		obs, err := projector.Observe(ctx, evidence, k, login, 0)
		must(err)
		rec, err := projector.Apply(ctx, obs, "grant-"+k.LeaseID)
		must(err)
		return rec
	}
	grant(a, "adtech_leased_trader_one", 60*time.Second)
	grant(b, "adtech_leased_trader_two", 60*time.Second)
	must(decision.RequireLeasedTrader(ctx, aDB))
	fail(decision.RequireFencedTrader(ctx, aDB))
	code(raw(bDB, rawClaim, "spoof", a.WorkerID, a.LeaseID, token), "40001")
	code(raw(aDB, rawClaim, "bad-lease", a.WorkerID, "other", token), "40001")
	_, err = aDB.ExecContext(ctx, "SET ROLE adtech_budget_leased_trader")
	must(err)
	code(raw(aDB, rawClaim, "set-role", a.WorkerID, a.LeaseID, token), "42501")
	_, err = aDB.ExecContext(ctx, "RESET ROLE")
	must(err)
	for _, pair := range [][2]string{
		{"GRANT SELECT (lease_id) ON adtech_budget.auction_admission_claim TO adtech_leased_trader_one", "REVOKE SELECT (lease_id) ON adtech_budget.auction_admission_claim FROM adtech_leased_trader_one"},
		{"GRANT adtech_budget_leased_trader TO adtech_leased_trader_one WITH ADMIN OPTION", "REVOKE ADMIN OPTION FOR adtech_budget_leased_trader FROM adtech_leased_trader_one"},
		{"GRANT USAGE ON SCHEMA adtech_budget TO adtech_leased_trader_one WITH GRANT OPTION", "REVOKE USAGE ON SCHEMA adtech_budget FROM adtech_leased_trader_one"},
	} {
		_, err = admin.ExecContext(ctx, pair[0])
		must(err)
		rejectClaim(aStore, "role-drift")
		_, err = admin.ExecContext(ctx, pair[1])
		must(err)
	}
	tx, err := aDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	must(err)
	_, err = tx.ExecContext(ctx, rawClaim, tenant, "rr", m.Version(), a.WorkerID, token, a.LeaseID)
	code(err, "25001")
	must(tx.Rollback())
	// Raw token known to another worker still cannot transfer a claim.
	var accepted bool
	must(aDB.QueryRowContext(ctx, rawClaim, tenant, "known-token", m.Version(), a.WorkerID, token, a.LeaseID).Scan(&accepted))
	if !accepted {
		t.Fatal("no known-token claim")
	}
	code(raw(bDB, rawRecord, "known-token", a.WorkerID, a.LeaseID, token), "40001")
	code(raw(bDB, rawRecord, "known-token", b.WorkerID, b.LeaseID, token), "23514")
	code(raw(aDB, rawRecord, "known-token", a.WorkerID, a.LeaseID, strings.Repeat("b", 64)), "23514")
	must(raw(aDB, rawRecord, "known-token", a.WorkerID, a.LeaseID, token))
	var storedLease, storedLogin string
	var sameOID, hashed bool
	must(admin.QueryRowContext(ctx, "SELECT lease_id,lease_login_name,lease_login_oid=(SELECT oid FROM pg_roles WHERE rolname='adtech_leased_trader_one'),token_digest=sha256(convert_to($2,'UTF8')) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1 AND auction_id='known-token'", tenant, token).Scan(&storedLease, &storedLogin, &sameOID, &hashed))
	if storedLease != a.LeaseID || storedLogin != "adtech_leased_trader_one" || !sameOID || !hashed {
		t.Fatal("claim not bound")
	}
	// Renewal of same incarnation can finish a pending claim. Duplicate never
	// grants a second invocation even with a different independent login.
	renewed := claim(aStore, "renewed")
	if cl, err := bStore.Claim(ctx, request("renewed")); err != nil || cl != nil {
		t.Fatalf("duplicate claim %v", err)
	}
	supervisor, err := decision.NewProjectedWorkerLeaseSupervisor(a, "adtech_leased_trader_one", control, evidence, projector, 1, 60*time.Second, 10*time.Second, 3*time.Second)
	must(err)
	leaseCtx, stopLease := context.WithCancel(ctx)
	leaseDone := make(chan error, 1)
	defer stopLease()
	go func() { leaseDone <- supervisor.Run(leaseCtx) }()
	readyDeadline := time.Now().Add(3 * time.Second)
	for !supervisor.Ready(a) {
		select {
		case err := <-leaseDone:
			t.Fatalf("projected renewal failed: %v", err)
		case <-time.After(5 * time.Millisecond):
			if time.Now().After(readyDeadline) {
				t.Fatal("projected renewal did not become ready")
			}
		}
	}
	op := decision.ProjectedWorkerLeaseRenewalOperationID(a, 2)
	receipt, found, err := projector.Receipt(ctx, a, op)
	must(err)
	if !found || receipt.Kind != "PROJECT" || receipt.ExpectedRevision != 1 || receipt.Revision != 2 {
		t.Fatalf("local readiness without exact source receipt: %+v", receipt)
	}
	_, err = aStore.Commit(ctx, renewed, nil)
	must(err)
	// Stage must match exact lease key at control gate, no generic gate adoption.
	wrongGate, err := NewSourceFencedEffectiveAuctionGate(tenant, a.WorkerID, rr, time.Second)
	must(err)
	fail(wrongGate.Adopt(ctx, stages[0]))
	another := a
	another.LeaseID = "other"
	wrongLeased, err := NewLeasedSourceFencedEffectiveAuctionGate(another, rr, controlReader, time.Second)
	must(err)
	fail(wrongLeased.Adopt(ctx, stages[0]))
	wrongSupervised, err := NewSupervisedSourceFencedEffectiveAuctionGate(another, rr, controlReader, supervisor, time.Second)
	if err == nil || wrongSupervised != nil {
		t.Fatal("wrong supervisor identity accepted")
	}
	gate, err := NewSupervisedSourceFencedEffectiveAuctionGate(a, rr, controlReader, supervisor, time.Second)
	must(err)
	mismatched := decision.WorkerLeaseRetirement{Key: another, SourceRevision: 2, ControlRevision: 2, SourceOperationID: "not-our-gate"}
	_, err = RetireSupervisedWorker(ctx, gate, retirer, mismatched)
	fail(err)
	if draining, _ := gate.DrainStatus(); draining || !supervisor.Ready(a) {
		t.Fatal("wrong retirement identity drained correct gate")
	}
	must(gate.Adopt(ctx, stages[0]))
	router, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, oldDB, delivery, gate)
	must(err)
	send := func(h http.Handler, id string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/auction", strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s status %d want %d: %s", id, w.Code, want, w.Body.String())
		}
		return w
	}
	// Planned drain while a real DSP request is in flight. A canceled
	// wait closes admission but must not stop its renewal or cancel DSP.
	win := httptest.NewRecorder()
	winnerReq := httptest.NewRequest(http.MethodPost, "/v1/auction", strings.NewReader(`{"auction_id":"winner","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
	winnerReq.Header.Set("Content-Type", "application/json")
	winnerDone := make(chan struct{})
	go func() { router.ServeHTTP(win, winnerReq); close(winnerDone) }()
	select {
	case <-dspEntered:
	case <-ctx.Done():
		t.Fatal("DSP request not entered")
	}
	wait, stopWait := context.WithCancel(ctx)
	stopWait()
	if err := QuiesceSupervisedWorker(wait, gate); !errors.Is(err, context.Canceled) {
		t.Fatalf("in-flight drain should be incomplete: %v", err)
	}
	if draining, n := gate.DrainStatus(); !draining || n != 1 || !supervisor.Ready(a) {
		t.Fatal("in-flight retirement stopped renewal prematurely")
	}
	send(gate, "retiring-fresh", 503)
	close(releaseDSP)
	select {
	case <-winnerDone:
	case <-ctx.Done():
		t.Fatal("DSP request did not complete")
	}
	if win.Code != 200 {
		t.Fatalf("retirement interrupted admitted auction: %d %s", win.Code, win.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatal("wrong DSP count")
	}
	var response map[string]any
	must(json.Unmarshal(win.Body.Bytes(), &response))
	grantID, ok := response["authorization_id"].(string)
	if !ok || grantID == "" {
		t.Fatalf("no authorization in %s", win.Body.String())
	}
	// Source revoke wins over two waiting writers (record, fresh claim).
	held := claim(aStore, "record-behind-revoke")
	revokeTx, err := projectorDB.BeginTx(ctx, nil)
	must(err)
	defer revokeTx.Rollback()
	var holder, recordPID, claimPID int
	must(revokeTx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&holder))
	must(aDB.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&recordPID))
	must(peerDB.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&claimPID))
	_, err = revokeTx.ExecContext(ctx, "SELECT adtech_budget.revoke_source_worker_lease($1,1,$2,$3,2,'revoke-a')", tenant, a.WorkerID, a.LeaseID)
	must(err)
	recordDone, claimDone := make(chan error, 1), make(chan error, 1)
	go func() { _, err := aStore.Commit(ctx, held, nil); recordDone <- err }()
	peerStore := leaseStore(peerDB, a)
	go func() { _, err := peerStore.Claim(ctx, request("claim-behind-revoke")); claimDone <- err }()
	until := time.Now().Add(3 * time.Second)
	for {
		var r, p bool
		must(admin.QueryRowContext(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer)),$1::integer=ANY(pg_blocking_pids($3::integer))", holder, recordPID, claimPID).Scan(&r, &p))
		if r && p {
			break
		}
		if time.Now().After(until) {
			t.Fatal("both competing writes did not block behind revoke")
		}
		time.Sleep(10 * time.Millisecond)
	}
	must(revokeTx.Commit())
	code(<-recordDone, "40001")
	code(<-claimDone, "40001")
	auditRecovery("record-behind-revoke", decision.RecoveryCurrentEpochHold, 1, 1)
	if live, err := controlReader.Live(ctx, a); err != nil || !live {
		t.Fatal("independent control lease should still be live")
	}
	send(router, "after-source-revoke", 503)
	if calls.Load() != 1 {
		t.Fatal("revoked worker reached DSP")
	}
	must(QuiesceSupervisedWorker(ctx, gate))
	if err := <-leaseDone; err != nil || supervisor.Ready(a) {
		t.Fatalf("supervised gate did not stop: %v", err)
	}
	fail(supervisor.Run(ctx))
	send(router, "after-supervisor-drain", 503)
	// Source committed directly but no acknowledgement was retained by the
	// orchestrator. A restarted operator may finish ONLY that exact receipt.
	planA := decision.WorkerLeaseRetirement{Key: a, SourceRevision: 2, ControlRevision: 2, SourceOperationID: "revoke-a"}
	restartedRetirer, err := decision.NewWorkerLeaseRetirer(projector, control)
	must(err)
	wrongPlan := planA
	wrongPlan.SourceRevision = 1
	_, err = restartedRetirer.Finish(ctx, wrongPlan)
	fail(err)
	if live, err := controlReader.Live(ctx, a); err != nil || !live {
		t.Fatal("mismatched source receipt revoked control")
	}
	retired, err := restartedRetirer.Finish(ctx, planA)
	must(err)
	if retired.SourceReceipt.Kind != "REVOKE" || retired.SourceReceipt.Revision != 2 || retired.ControlRevision != 3 {
		t.Fatalf("incorrect retirement evidence: %+v", retired)
	}
	_, err = control.Issue(ctx, a, 60*time.Second)
	fail(err)
	_, err = control.Issue(ctx, another, 60*time.Second)
	fail(err)
	_, err = projector.Observe(ctx, evidence, a, "adtech_leased_trader_one", 2)
	fail(err)
	rejectClaim(aStore, "retired-restart")
	if live, err := controlReader.Live(ctx, a); err != nil || live {
		t.Fatal("retired control still live")
	}
	replay := send(router, "winner", 200)
	if replay.Body.String() != win.Body.String() || calls.Load() != 1 {
		t.Fatal("historical winner replay changed")
	}
	send(router, "before", 200)
	if calls.Load() != 1 {
		t.Fatal("historical no-fill contacted DSP")
	}
	// A control-only revoke is NOT an atomic source revocation. Source
	// state is bounded by its own deadline, while an independent control
	// gate refuses new dispatch. Catalog identity cannot be recycled.
	_, err = admin.ExecContext(ctx, "ALTER ROLE adtech_leased_trader_two RENAME TO adtech_leased_trader_two_renamed")
	must(err)
	rejectClaim(bStore, "renamed-login")
	_, err = admin.ExecContext(ctx, "ALTER ROLE adtech_leased_trader_two_renamed RENAME TO adtech_leased_trader_two")
	must(err)
	// Hold the source lock before the projected renewal starts. A second
	// controller advances control while the first waits for its challenge.
	// The supervisor must reject the newer evidence, not skip a revision.
	lockTx, err := admin.BeginTx(ctx, nil)
	must(err)
	defer lockTx.Rollback()
	_, err = lockTx.ExecContext(ctx, "SELECT adtech_budget.lock_auction_admission($1)", tenant)
	must(err)
	racing, err := decision.NewProjectedWorkerLeaseSupervisor(b, "adtech_leased_trader_two", control, evidence, projector, 1, 60*time.Second, 10*time.Second, 3*time.Second)
	must(err)
	racingDone := make(chan error, 1)
	go func() { racingDone <- racing.Run(ctx) }()
	readyDeadline = time.Now().Add(2 * time.Second)
	for {
		e, found, err := evidence.Read(ctx, b)
		must(err)
		if found && e.Revision == 2 {
			break
		}
		if time.Now().After(readyDeadline) {
			t.Fatal("control renewal was not committed behind source lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if racing.Ready(b) {
		t.Fatal("control-only confirmation made supervisor ready")
	}
	rev, err := control.Renew(ctx, b, 2, 60*time.Second)
	must(err)
	if rev != 3 {
		t.Fatal("unexpected racing revision")
	}
	must(lockTx.Commit())
	if err := <-racingDone; err == nil || !strings.Contains(err.Error(), "control revision changed") || racing.Ready(b) {
		t.Fatalf("concurrent revision did not fail-stop: %v", err)
	}
	fail(racing.Run(ctx))
	for _, want := range []int64{2, 3} {
		_, found, err := projector.Receipt(ctx, b, decision.ProjectedWorkerLeaseRenewalOperationID(b, want))
		must(err)
		if found {
			t.Fatal("superseded renewal unexpectedly projected")
		}
	}
	bgate, err := NewLeasedSourceFencedEffectiveAuctionGate(b, rr, controlReader, time.Second)
	must(err)
	must(bgate.Adopt(ctx, stages[1]))
	_, err = control.Revoke(ctx, b, 3)
	must(err)
	send(bgate, "control-revoked-gate", 503)
	if calls.Load() != 1 {
		t.Fatal("control-revoked gate dispatched")
	}
	window := claim(bStore, "bounded-source-window")
	_, err = bStore.Commit(ctx, window, nil)
	must(err)
	must(bDB.Close())
	_, err = admin.ExecContext(ctx, "DROP ROLE adtech_leased_trader_two; CREATE ROLE adtech_leased_trader_two LOGIN PASSWORD 'test-only' IN ROLE adtech_budget_leased_trader")
	must(err)
	bDB = open("ADTECH_LEASED_TWO_DSN")
	bStore = leaseStore(bDB, b)
	must(decision.RequireLeasedTrader(ctx, bDB))
	rejectClaim(bStore, "recreated-login")
	_, err = projector.Revoke(ctx, b, 1, "revoke-b")
	must(err)
	// Real source-clock expiry of a separate incarnation without updating time.
	rec := grant(c, "adtech_leased_trader_three", 3*time.Second)
	expiring := claim(cStore, "expiring")
	planC := decision.WorkerLeaseRetirement{Key: c, SourceRevision: 1, ControlRevision: 1, SourceOperationID: "retire-c"}
	badPlan := planC
	badPlan.SourceRevision = 2
	_, err = retirer.Retire(ctx, badPlan)
	fail(err)
	for _, operation := range []string{"no-such-receipt", "grant-" + c.LeaseID} {
		badPlan = planC
		badPlan.SourceOperationID = operation
		_, err = retirer.Finish(ctx, badPlan)
		fail(err)
	}
	if e, found, err := evidence.Read(ctx, c); err != nil || !found || e.Revision != 1 {
		t.Fatal("failed source CAS or non-REVOKE receipt mutated control")
	}
	for {
		var expired bool
		must(admin.QueryRowContext(ctx, "SELECT clock_timestamp()>=$1", rec.Deadline).Scan(&expired))
		if expired {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	rejectClaim(cStore, "expired")
	_, err = cStore.Commit(ctx, expiring, nil)
	code(err, "40001")
	auditRecovery("expiring", decision.RecoveryCurrentEpochHold, 1, 1)
	// A never-started local supervisor is also terminal on retirement.
	// The source-first operation is valid for an expired source grant.
	csupervisor, err := decision.NewProjectedWorkerLeaseSupervisor(c, "adtech_leased_trader_three", control, evidence, projector, 1, 60*time.Second, 10*time.Second, 3*time.Second)
	must(err)
	cgate, err := NewSupervisedSourceFencedEffectiveAuctionGate(c, rr, controlReader, csupervisor, time.Second)
	must(err)
	// Hold the real control tenant row lock, so the control revocation
	// cannot complete. Observe the committed source tombstone and the
	// actual blocked control backend before releasing that lock.
	controlAdmin := open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
	controlLock, err := controlAdmin.BeginTx(ctx, nil)
	must(err)
	defer controlLock.Rollback()
	_, err = controlLock.ExecContext(ctx, "SELECT 1 FROM adtech_config.publication_head WHERE tenant_id=$1 FOR UPDATE", tenant)
	must(err)
	var controlHolder, controllerPID int
	must(controlLock.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&controlHolder))
	must(controllerDB.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&controllerPID))
	type retirementOutcome struct {
		result decision.WorkerLeaseRetirementResult
		err    error
	}
	retireDone := make(chan retirementOutcome, 1)
	go func() {
		result, err := RetireSupervisedWorker(ctx, cgate, retirer, planC)
		retireDone <- retirementOutcome{result, err}
	}()
	until = time.Now().Add(3 * time.Second)
	for {
		got, found, err := projector.Receipt(ctx, c, planC.SourceOperationID)
		must(err)
		var blocked bool
		must(controlLock.QueryRowContext(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer))", controlHolder, controllerPID).Scan(&blocked))
		if found && got.Kind == "REVOKE" && got.Revision == 1 && blocked {
			break
		}
		if time.Now().After(until) {
			t.Fatal("source-first retirement/control lock overlap not observed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	var controlRevision int64
	var unrevoked bool
	must(controlLock.QueryRowContext(ctx, "SELECT revision,revoked_at IS NULL FROM adtech_config.worker_incarnation_lease WHERE tenant_id=$1 AND generation=$2 AND worker_id=$3", tenant, c.Generation, c.WorkerID).Scan(&controlRevision, &unrevoked))
	if controlRevision != 1 || !unrevoked {
		t.Fatal("control modified before source-first overlap was confirmed")
	}
	select {
	case outcome := <-retireDone:
		t.Fatalf("retirement completed before control lock released: %+v", outcome)
	default:
	}
	must(controlLock.Commit())
	outcome := <-retireDone
	must(outcome.err)
	retired = outcome.result
	if retired.SourceReceipt.Kind != "REVOKE" || retired.SourceReceipt.OperationID != planC.SourceOperationID || retired.ControlRevision != 2 {
		t.Fatalf("source-first retirement not confirmed: %+v", retired)
	}
	fail(csupervisor.Run(ctx))
	rejectClaim(cStore, "retired-expired")
	// Same-digest generation advance, marker remains enabled, and old
	// unresolved claims require explicit stale-claim resolution, not reauction.
	next := stage(2, []configsnapshot.WorkerLeaseKey{d}, []*sql.DB{dDB})
	must(enabler.Enable(ctx, tenant, 1, "enable-one"))
	fail(enabler.Enable(ctx, tenant, 2, "new-enable"))
	old2, err := decision.NewFencedStore(oldDB, tenant, 2, m.Version(), d.WorkerID)
	must(err)
	rejectClaim(old2, "new-gen-legacy")
	rejectClaim(bStore, "superseded")
	dStore := leaseStore(dDB, d)
	rejectClaim(dStore, "new-gen-no-grant")
	grant(d, "adtech_leased_trader_four", 60*time.Second)
	dgate, err := NewLeasedSourceFencedEffectiveAuctionGate(d, rr, controlReader, time.Second)
	must(err)
	must(dgate.Adopt(ctx, next[0]))
	drouter, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, oldDB, delivery, dgate)
	must(err)
	auditRecovery("record-behind-revoke", decision.RecoveryStaleSealCandidate, 1, 2)
	auditRecovery("expiring", decision.RecoveryStaleSealCandidate, 1, 2)
	send(drouter, "record-behind-revoke", 503)
	if calls.Load() != 1 {
		t.Fatal("unresolved claim reauctioned")
	}
	// After epoch advance the existing explicit resolution authority
	// may close the abandoned leased claim as canonical no-fill, never DSP.
	resolverDB := open("ADTECH_CLAIM_RESOLVER_DSN")
	_, err = resolverDB.ExecContext(ctx, "SELECT adtech_budget.resolve_stale_auction_claim($1,'record-behind-revoke','i','USD',1,$2,1,2,'resolve-abandoned')", tenant, m.Version())
	must(err)
	auditRecovery("record-behind-revoke", decision.RecoveryTerminalSeal, 1, 2)
	send(drouter, "record-behind-revoke", 200)
	// Record wins first: hold the source lock through the canonical
	// no-fill insert, observe revoke waiting, then commit and replay.
	claim2 := strings.Replace(rawClaim, "$3,1,", "$3,2,", 1)
	record2 := strings.Replace(rawRecord, "$3,1,", "$3,2,", 1)
	must(dDB.QueryRowContext(ctx, claim2, tenant, "record-wins", m.Version(), d.WorkerID, token, d.LeaseID).Scan(&accepted))
	if !accepted {
		t.Fatal("no gen2 claim")
	}
	recordTx, err := dDB.BeginTx(ctx, nil)
	must(err)
	defer recordTx.Rollback()
	var winnerPID, projectorPID int
	must(recordTx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&winnerPID))
	must(projectorDB.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&projectorPID))
	_, err = recordTx.ExecContext(ctx, record2, tenant, "record-wins", m.Version(), d.WorkerID, token, d.LeaseID)
	must(err)
	revokeDone := make(chan error, 1)
	go func() { _, err := projector.Revoke(ctx, d, 1, "revoke-d"); revokeDone <- err }()
	until = time.Now().Add(3 * time.Second)
	for {
		var blocked bool
		must(admin.QueryRowContext(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer))", winnerPID, projectorPID).Scan(&blocked))
		if blocked {
			break
		}
		if time.Now().After(until) {
			t.Fatal("record-before-revoke overlap not observed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	must(recordTx.Commit())
	must(<-revokeDone)
	send(drouter, "record-wins", 200)
	send(drouter, "after-record-revoke", 503)
	// A source-tombstoned incarnation can still be renewed on independent
	// control. This partial commit must be terminal, not retried or readied.
	failed, err := decision.NewProjectedWorkerLeaseSupervisor(d, "adtech_leased_trader_four", control, evidence, projector, 1, 60*time.Second, 10*time.Second, 3*time.Second)
	must(err)
	if err := failed.Run(ctx); err == nil || !strings.Contains(err.Error(), "source observation") || failed.Ready(d) {
		t.Fatalf("source failure did not fail-stop: %v", err)
	}
	fail(failed.Run(ctx))
	e, found, err := evidence.Read(ctx, d)
	must(err)
	if !found || e.Revision != 2 {
		t.Fatal("partial control commit not observed exactly once")
	}
	_, found, err = projector.Receipt(ctx, d, decision.ProjectedWorkerLeaseRenewalOperationID(d, 2))
	must(err)
	if found {
		t.Fatal("failed source projection has a receipt")
	}
	planD := decision.WorkerLeaseRetirement{Key: d, SourceRevision: 1, ControlRevision: 1, SourceOperationID: "revoke-d"}
	retired, err = retirer.Finish(ctx, planD)
	fail(err)
	if retired.SourceReceipt.Kind != "REVOKE" || retired.SourceReceipt.Revision != 1 || retired.ControlRevision != 0 {
		t.Fatalf("partial retirement progress misreported: %+v", retired)
	}
	e, found, err = evidence.Read(ctx, d)
	must(err)
	if !found || e.Revision != 2 {
		t.Fatal("stale control retirement unexpectedly changed revision")
	}
	planD.ControlRevision = 2
	retired, err = retirer.Finish(ctx, planD)
	must(err)
	if retired.SourceReceipt.Revision != 1 || retired.ControlRevision != 3 {
		t.Fatalf("independent revision reconciliation failed: %+v", retired)
	}
	// Exact source receipt does not make control revoke idempotent: a
	// repeated control CAS must never return success from non-live state.
	retired, err = retirer.Finish(ctx, planD)
	fail(err)
	if retired.ControlRevision != 0 || retired.SourceReceipt.Kind != "REVOKE" {
		t.Fatal("non-live control was interpreted as acknowledged revocation")
	}
	// No extra financial effects for rejected/expired/cutover claims.
	var grants, reserved, consumed, journal, drift, forbidden int
	must(admin.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),reserved_nano,consumed_nano,
 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
 (SELECT count(*) FROM adtech_budget.reconciliation_violations),
 (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1 AND auction_id IN ('claim-behind-revoke','after-source-revoke','old-bypass','expired','new-gen-legacy','renamed-login','recreated-login','after-record-revoke','control-revoked-gate','after-supervisor-drain','retired-restart','retired-expired','retiring-fresh'))
 FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`, tenant).Scan(&grants, &reserved, &consumed, &journal, &drift, &forbidden))
	if grants != 1 || reserved != 101 || consumed != 0 || journal != 0 || drift != 0 || forbidden != 0 || calls.Load() != 1 {
		t.Fatalf("unexpected grant/reserved/consumed/journal/drift/forbidden/calls %d/%d/%d/%d/%d/%d/%d", grants, reserved, consumed, journal, drift, forbidden, calls.Load())
	}
	t.Log("PASS: real leased handler, monotonic opt-in, restricted login, two blocked source writes, exact supervised renewal, concurrent control revision rejection, partial commit fail-stop, in-flight DSP drain, source-first control-lock overlap, exact receipt recovery, independent revision reconciliation, source-only revoke, real expiry, recovery hold/candidate/seal evidence, history replay, epoch cutover and zero reconciliation drift")
}
