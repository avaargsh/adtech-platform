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

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
)

func TestPostgresConvergedAuctionAdmission(t *testing.T) {
	if os.Getenv("ADTECH_CONVERGED_ADMISSION_TEST") != "1" {
		t.Skip("explicit disposable two-database fence integration required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" {
			t.Fatalf("missing %s", key)
		}
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		return db
	}
	writerDB, readerDB, publisherDB, controllerDB := open("ADTECH_PROJECTION_WRITER_DSN"), open("ADTECH_PROJECTION_READER_DSN"), open("ADTECH_PROJECTION_PUBLISHER_DSN"), open("ADTECH_PROJECTION_CONTROLLER_DSN")
	rwDB, rrDB, ackDB, actDB := open("ADTECH_RUNTIME_WRITER_DSN"), open("ADTECH_RUNTIME_READER_DSN"), open("ADTECH_RUNTIME_ACK_DSN"), open("ADTECH_RUNTIME_ACTIVATOR_DSN")
	source, cutoverDB, trader := open("ADTECH_POLICY_INSTALL_ADMIN_DSN"), open("ADTECH_ADMISSION_PROJECTOR_DSN"), open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	delivery := open("ADTECH_POLICY_DELIVERY_DSN")
	legacy := open("ADTECH_POLICY_GATEWAY_TRADER_DSN")
	history, err := decision.NewHistoricalReader(open("ADTECH_HISTORICAL_READER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	installerDB, verifierDB := open("ADTECH_POLICY_INSTALLER_DSN"), open("ADTECH_POLICY_VERIFIER_DSN")
	writer, _ := configsnapshot.NewRegistryWriter(writerDB)
	reader, _ := configsnapshot.NewRegistryReader(readerDB)
	publisher, _ := configsnapshot.NewPublisher(publisherDB)
	rw, _ := configsnapshot.NewRuntimeRegistryWriter(rwDB)
	rr, _ := configsnapshot.NewRuntimeRegistryReader(rrDB)
	installer, _ := configsnapshot.NewPolicyInstaller(installerDB)
	verifier, _ := configsnapshot.NewPolicyVerifier(verifierDB)
	controller, err := configsnapshot.NewProjectionReconciler(controllerDB, reader, installer, verifier)
	if err != nil {
		t.Fatal(err)
	}
	acker, _ := configsnapshot.NewRuntimePreparationAcker(ackDB)
	activator, err := configsnapshot.NewRuntimeActivator(actDB, rr)
	if err != nil {
		t.Fatal(err)
	}
	cutover, err := decision.NewEpochProjector(cutoverDB)
	if err != nil {
		t.Fatal(err)
	}
	advance := func(tenant string, generation, expected int64) error {
		return ProjectEffectiveSourceEpoch(ctx, tenant, generation, expected, rr, cutover)
	}
	const tenant = "converged-auction-admission-go"
	const worker = "worker-fence-1"
	const peer = "worker-fence-2"
	leaseController, err := configsnapshot.NewWorkerLeaseController(open("ADTECH_WORKER_LEASE_CONTROLLER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	leaseDB := open("ADTECH_WORKER_LEASE_READER_DSN")
	leaseReader, err := configsnapshot.NewWorkerLeaseReader(leaseDB)
	if err != nil {
		t.Fatal(err)
	}
	leaseAdmin := open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
	leaseKey := func(g int64, id string) configsnapshot.WorkerLeaseKey {
		return configsnapshot.WorkerLeaseKey{TenantID: tenant, Generation: g, WorkerID: worker, LeaseID: id}
	}
	key1, key2 := leaseKey(1, "lease-one"), leaseKey(2, "lease-two")
	leasedRouter := func(key configsnapshot.WorkerLeaseKey) (*EffectiveAuctionGate, http.Handler) {
		t.Helper()
		g, err := NewLeasedSourceFencedEffectiveAuctionGate(key, rr, leaseReader, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		h, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, trader, delivery, g)
		if err != nil {
			t.Fatal(err)
		}
		return g, h
	}
	leasedOne, routeOne := leasedRouter(key1)
	leasedTwo, routeTwo := leasedRouter(key2)
	peerTrader := open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	// A separate disposable login lets CI inject drift without changing the
	// actual service group's privilege contract or the active worker pools.
	driftTrader := open("ADTECH_DRIFT_TRADER_DSN")
	requireClean := func() {
		t.Helper()
		if err := decision.RequireFencedTrader(ctx, driftTrader); err != nil {
			t.Fatalf("clean restricted login rejected: %v", err)
		}
	}
	withDrift := func(grantSQL, revokeSQL string, test func()) {
		t.Helper()
		if _, err := source.ExecContext(ctx, grantSQL); err != nil {
			t.Fatal(err)
		}
		defer func() {
			cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			if _, err := source.ExecContext(cleanup, revokeSQL); err != nil {
				t.Errorf("remove disposable drift: %v", err)
			}
		}()
		if err := decision.RequireFencedTrader(ctx, driftTrader); err == nil {
			t.Fatal("privilege drift accepted")
		}
		test()
	}
	requireClean()
	const grantLegacy = "GRANT EXECUTE ON FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) TO adtech_fenced_drift_test"
	const revokeLegacy = "REVOKE EXECUTE ON FUNCTION adtech_budget.reserve_candidate(text,text,text,text,text,bigint,text,text,text) FROM adtech_fenced_drift_test"
	const grantColumn = "GRANT SELECT (token_digest) ON adtech_budget.auction_admission_claim TO adtech_fenced_drift_test"
	const revokeColumn = "REVOKE SELECT (token_digest) ON adtech_budget.auction_admission_claim FROM adtech_fenced_drift_test"
	const grantMixed = "GRANT adtech_budget_delivery TO adtech_fenced_drift_test"
	const revokeMixed = "REVOKE adtech_budget_delivery FROM adtech_fenced_drift_test"
	// Direct delegation of an otherwise allowed function/schema must be
	// rejected even though the effective EXECUTE/USAGE allowlist is unchanged.
	const grantDelegate = "GRANT EXECUTE ON FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text) TO adtech_fenced_drift_test WITH GRANT OPTION"
	const revokeDelegate = "REVOKE EXECUTE ON FUNCTION adtech_budget.read_auction_decision(text,text,text,text,bigint,text) FROM adtech_fenced_drift_test"
	const grantSchemaDelegate = "GRANT USAGE ON SCHEMA adtech_budget TO adtech_fenced_drift_test WITH GRANT OPTION"
	const revokeSchemaDelegate = "REVOKE USAGE ON SCHEMA adtech_budget FROM adtech_fenced_drift_test"
	var sourceName, controlName string
	if err := source.QueryRowContext(ctx, "SELECT current_database()").Scan(&sourceName); err != nil {
		t.Fatal(err)
	}
	if err := rrDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&controlName); err != nil {
		t.Fatal(err)
	}
	if sourceName == controlName {
		t.Fatal("expected independent source and control databases")
	}
	if _, err := source.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)", tenant); err != nil {
		t.Fatal(err)
	}

	mock, err := MockDSP("USD", "0.000101")
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		mock.ServeHTTP(w, r)
	}))
	defer dsp.Close()
	s, draft := policyManifestFixture(t, tenant, dsp.URL+"/bid")
	draft.DemandTimeout = time.Second
	m, err := configsnapshot.CompileRuntime(s, draft)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := rw.Put(ctx, m, s); err != nil {
		t.Fatal(err)
	}
	stage := func(gen int64, publishOp string) (*StagedWorkerRuntime, *StagedWorkerRuntime) {
		t.Helper()
		if got, err := publisher.Request(ctx, publishOp, gen-1, s); err != nil || got != gen {
			t.Fatalf("publication %d %v", got, err)
		}
		if err := controller.ReconcileRegistered(ctx, tenant, gen, s.Version(), m.Version(), rr); err != nil {
			t.Fatal(err)
		}
		p, err := PrepareConfirmedPolicyRuntime(ctx, tenant, gen, rr, reader, verifier, func(_ context.Context, ref CredentialReference) (CredentialMaterial, error) {
			return CredentialMaterial{Reference: ref, Secret: []byte(strings.Repeat("x", 32))}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if gen == 1 {
			assertNoACK := func(worker string, pool *sql.DB) {
				t.Helper()
				if wrong, err := p.BuildAndStageClaimedWorkerRuntime(ctx, worker, acker, pool, delivery); err == nil || wrong != nil {
					t.Fatalf("unsafe %s staged as fenced", worker)
				}
				if _, found, err := rr.CurrentPreparationACK(ctx, tenant, worker); err != nil || found {
					t.Fatalf("unsafe %s ACK %v %v", worker, found, err)
				}
			}
			assertNoACK("wrong-role-worker", legacy)
			assertNoACK("admin-role-worker", source)
			assertNoACK("projector-role-worker", cutoverDB)
			for _, drift := range []struct{ worker, grant, revoke string }{
				{"extra-function-worker", grantLegacy, revokeLegacy},
				{"extra-column-worker", grantColumn, revokeColumn},
				{"mixed-delivery-worker", grantMixed, revokeMixed},
				{"function-delegate-worker", grantDelegate, revokeDelegate},
				{"schema-delegate-worker", grantSchemaDelegate, revokeSchemaDelegate},
			} {
				withDrift(drift.grant, drift.revoke, func() { assertNoACK(drift.worker, driftTrader) })
				requireClean()
			}
		}
		staged, err := p.BuildAndStageClaimedWorkerRuntime(ctx, worker, acker, trader, delivery)
		if err != nil || staged == nil {
			t.Fatalf("build and ACK fenced worker: %v", err)
		}
		stagedPeer, err := p.BuildAndStageClaimedWorkerRuntime(ctx, peer, acker, peerTrader, delivery)
		if err != nil || stagedPeer == nil {
			t.Fatalf("build peer: %v", err)
		}
		return staged, stagedPeer
	}
	activate := func(gen int64, op string) error {
		a := configsnapshot.RuntimeActivation{Generation: gen, ExpectedEffectiveGeneration: gen - 1, OperationID: op, SnapshotVersion: s.Version(), RuntimeVersion: m.Version(), WorkerIDs: []string{peer, worker}}
		return activator.Activate(ctx, tenant, a)
	}
	gate, err := NewSourceFencedEffectiveAuctionGate(tenant, worker, rr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	router, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, trader, delivery, gate)
	if err != nil {
		t.Fatal(err)
	}
	peerGate, err := NewSourceFencedEffectiveAuctionGate(tenant, peer, rr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	peerRouter, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, peerTrader, delivery, peerGate)
	if err != nil {
		t.Fatal(err)
	}
	legacyGate, err := NewEffectiveAuctionGate(tenant, worker, rr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, trader, delivery, legacyGate); err == nil || h != nil {
		t.Fatal("legacy gate accepted by fenced router")
	}
	type response struct {
		Status        string `json:"status"`
		Authorization string `json:"authorization_id"`
		Authorized    bool   `json:"delivery_authorized"`
		Price         int64  `json:"price_micro_cpm"`
	}
	send := func(h http.Handler, id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/auction", strings.NewReader(`{"auction_id":"`+id+`","impression_id":"i","currency":"USD","floor":0.000001}`)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	grant := func(w *httptest.ResponseRecorder) response {
		t.Helper()
		var r response
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Status != "DELIVERY_AUTHORIZED" || !r.Authorized || r.Authorization == "" || r.Price != 101 {
			t.Fatalf("no grant: %d %s", w.Code, w.Body.String())
		}
		return r
	}
	deny := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("unexpected stale response %d %s", w.Code, w.Body.String())
		}
	}
	one, onePeer := stage(1, "desired-one")
	if err := advance(tenant, 1, 0); err == nil {
		t.Fatal("unactivated runtime projected")
	}
	if err := activate(1, "effective-one"); err != nil {
		t.Fatal(err)
	}
	legacyToken := *one
	legacyToken.sourceFenced = false
	if err := gate.Adopt(ctx, &legacyToken); err == nil {
		t.Fatal("legacy token adopted by fenced gate")
	}
	if err := legacyGate.Adopt(ctx, one); err == nil {
		t.Fatal("fenced token adopted by legacy gate")
	}
	if err := gate.Adopt(ctx, one); err != nil {
		t.Fatal(err)
	}
	if err := peerGate.Adopt(ctx, onePeer); err != nil {
		t.Fatal(err)
	}
	deny(send(router, "before-source-fence"))
	if calls.Load() != 0 {
		t.Fatal("missing source fence reached demand")
	}
	for i := 0; i < 2; i++ {
		if err := advance(tenant, 1, 0); err != nil {
			t.Fatal(err)
		}
	}
	// The real lease authority is independent of the source database.
	if err := leasedOne.Adopt(ctx, one); err == nil {
		t.Fatal("unissued lease adopted")
	}
	deny(send(routeOne, "first"))
	if calls.Load() != 0 {
		t.Fatal("unissued lease reached DSP")
	}
	checkNoClaim := func(id string) {
		t.Helper()
		var n int
		if err := source.QueryRowContext(ctx, "SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1 AND auction_id=$2", tenant, id).Scan(&n); err != nil || n != 0 {
			t.Fatalf("denied lease consumed claim %d %v", n, err)
		}
	}
	checkNoClaim("first")
	if rev, err := leaseController.Issue(ctx, key1, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("issue first lease %d %v", rev, err)
	}
	if err := leasedOne.Adopt(ctx, one); err != nil {
		t.Fatal(err)
	}
	// The real supervisor runs outside the handler with the controller login.
	// Its first acknowledged renewal grants local readiness; the gate still
	// independently reads the DB using the separate restricted reader.
	supervisor, err := configsnapshot.NewWorkerLeaseSupervisor(key1, leaseController, 1, 60*time.Second, 20*time.Second, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	supervisedGate, err := NewSupervisedSourceFencedEffectiveAuctionGate(key1, rr, leaseReader, supervisor, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	supervisedRoute, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, trader, delivery, supervisedGate)
	if err != nil {
		t.Fatal(err)
	}
	if err := supervisedGate.Adopt(ctx, one); err == nil {
		t.Fatal("unstarted real supervisor adopted")
	}
	deny(send(supervisedRoute, "before-supervisor"))
	checkNoClaim("before-supervisor")
	supervisorCtx, stopSupervisor := context.WithCancel(ctx)
	supervisorDone := make(chan error, 1)
	go func() { supervisorDone <- supervisor.Run(supervisorCtx) }()
	defer stopSupervisor()
	deadline := time.Now().Add(5 * time.Second)
	for !supervisor.Ready(key1) {
		if time.Now().After(deadline) {
			t.Fatal("real supervisor not ready")
		}
		select {
		case err := <-supervisorDone:
			t.Fatalf("supervisor stopped before readiness: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := supervisedGate.Adopt(ctx, one); err != nil {
		t.Fatal(err)
	}

	// Independent routers and independent restricted trader pools race on
	// the same request. A losing claim may return 503 until canonical history
	// is durable; neither a local router lock nor a shared Go object suffices.
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, h := range []http.Handler{supervisedRoute, peerRouter} {
		go func(h http.Handler) { <-start; results <- send(h, "first") }(h)
	}
	close(start)
	var first response
	winners := 0
	for i := 0; i < 2; i++ {
		select {
		case w := <-results:
			if w.Code == http.StatusOK {
				got := grant(w)
				if winners > 0 && got != first {
					t.Fatal("divergent grants")
				}
				first = got
				winners++
			} else {
				deny(w)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if winners < 1 || calls.Load() != 1 {
		t.Fatalf("first grant count=%d DSP calls=%d", winners, calls.Load())
	}
	if got := grant(send(peerRouter, "first")); got != first {
		t.Fatal("peer replay changed grant")
	}
	// An independent gate drain is terminal even with a still-live DB lease.
	// Keep routeOne un-drained so the following revocation is tested independently.
	drainedGate, drainedRoute := leasedRouter(key1)
	if err := drainedGate.Adopt(ctx, one); err != nil {
		t.Fatal(err)
	}
	if err := drainedGate.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if draining, inFlight := drainedGate.DrainStatus(); !draining || inFlight != 0 {
		t.Fatalf("unexpected drained gate state %v %d", draining, inFlight)
	}
	deny(send(drainedRoute, "drained-live-lease"))
	checkNoClaim("drained-live-lease")
	if got := grant(send(drainedRoute, "first")); got != first || calls.Load() != 1 {
		t.Fatal("drain broke canonical replay")
	}
	if live, err := leaseReader.Live(ctx, key1); err != nil || !live {
		t.Fatalf("local drain unexpectedly changed DB lease %v %v", live, err)
	}
	if err := drainedGate.Adopt(ctx, one); err == nil {
		t.Fatal("drained gate readopted runtime")
	}
	stopSupervisor()
	select {
	case err := <-supervisorDone:
		if err != context.Canceled {
			t.Fatalf("supervisor exit %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if supervisor.Ready(key1) {
		t.Fatal("stopped supervisor retained readiness")
	}
	if live, err := leaseReader.Live(ctx, key1); err != nil || !live {
		t.Fatalf("DB lease should remain live after local cancellation: %v %v", live, err)
	}
	deny(send(supervisedRoute, "stopped-supervisor"))
	checkNoClaim("stopped-supervisor")
	if got := grant(send(supervisedRoute, "first")); got != first || calls.Load() != 1 {
		t.Fatal("local supervisor stop broke history")
	}
	if rev, err := leaseController.Revoke(ctx, key1, 2); err != nil || rev != 3 {
		t.Fatalf("revoke first lease %d %v", rev, err)
	}
	deny(send(routeOne, "revoked-lease"))
	checkNoClaim("revoked-lease")
	if got := grant(send(routeOne, "first")); got != first || calls.Load() != 1 {
		t.Fatal("revocation broke history")
	}
	driftRouter, err := NewSourceFencedEffectivePolicyAuctionRouter(8, history, rr, driftTrader, delivery, gate)
	if err != nil {
		t.Fatal(err)
	}
	if got := grant(send(driftRouter, "first")); got != first {
		t.Fatal("clean independent replay changed grant")
	}
	withDrift(grantLegacy, revokeLegacy, func() {
		deny(send(driftRouter, "first"))
		if calls.Load() != 1 {
			t.Fatal("drifted historical authority fell through to DSP")
		}
	})
	requireClean()
	if got := grant(send(driftRouter, "first")); got != first {
		t.Fatal("recovered historical pool changed grant")
	}
	two, twoPeer := stage(2, "desired-two") // same runtime bytes, effective still 1
	if err := advance(tenant, 2, 1); err == nil {
		t.Fatal("desired-only generation projected")
	}
	if got := grant(send(router, "first")); got != first {
		t.Fatal("desired changed historical grant")
	}
	if err := activate(2, "effective-two"); err != nil {
		t.Fatal(err)
	}
	deny(send(router, "local-stale"))
	if err := gate.Adopt(ctx, two); err != nil {
		t.Fatal(err)
	}
	if err := peerGate.Adopt(ctx, twoPeer); err != nil {
		t.Fatal(err)
	}
	deny(send(router, "ahead-of-source"))
	if calls.Load() != 1 {
		t.Fatal("ahead-of-source gate reached demand")
	}
	if err := advance(tenant, 2, 1); err != nil {
		t.Fatal(err)
	}
	deny(send(one.handler, "old-pinned-after-cutover"))
	// Historical request uses canonical reservation through the dedicated
	// restricted role; it neither consults effective worker nor calls DSP.
	request := decision.HistoricalRequest{TenantID: tenant, AuctionID: "first", ImpressionID: "i", Auction: auction.Request{Currency: "USD", Floor: 1}}
	replay, found, err := PrepareFencedHistoricalReplayHandler(ctx, request, history, rr, trader, delivery)
	if err != nil || !found || replay == nil {
		t.Fatalf("fenced historical preparation %v %v", found, err)
	}
	if got := grant(send(replay, "first")); got != first {
		t.Fatal("historical grant changed")
	}
	deny(send(replay, "new-replay-key"))
	if h, _, err := PrepareFencedHistoricalReplayHandler(ctx, request, history, rr, legacy, delivery); err == nil || h != nil {
		t.Fatal("legacy replay pool accepted")
	}
	if got := grant(send(peerRouter, "first")); got != first {
		t.Fatal("history-first router grant changed")
	}
	if err := leasedOne.Adopt(ctx, two); err == nil {
		t.Fatal("old lease reused for new generation")
	}
	if err := leasedTwo.Adopt(ctx, two); err == nil {
		t.Fatal("new generation adopted without lease")
	}
	deny(send(routeTwo, "second"))
	checkNoClaim("second")
	if rev, err := leaseController.Issue(ctx, key2, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("issue second lease %d %v", rev, err)
	}
	if err := leasedTwo.Adopt(ctx, two); err != nil {
		t.Fatal(err)
	}
	second := grant(send(routeTwo, "second"))
	// Deterministically age only the disposable control fixture, no sleep.
	if _, err := leaseAdmin.ExecContext(ctx, "UPDATE adtech_config.worker_incarnation_lease SET issued_at=clock_timestamp()-interval '2 minutes',expires_at=clock_timestamp()-interval '1 minute' WHERE tenant_id=$1 AND generation=2 AND worker_id=$2", tenant, worker); err != nil {
		t.Fatal(err)
	}
	deny(send(routeTwo, "expired-lease"))
	checkNoClaim("expired-lease")
	if got := grant(send(routeTwo, "second")); got != second {
		t.Fatal("expiry broke history")
	}
	if err := leaseDB.Close(); err != nil {
		t.Fatal(err)
	}
	deny(send(routeTwo, "lease-reader-offline"))
	checkNoClaim("lease-reader-offline")
	if got := grant(send(routeTwo, "first")); got != first {
		t.Fatal("lease reader outage broke history")
	}
	if second.Authorization == first.Authorization || calls.Load() != 2 {
		t.Fatal("new generation failed distinct fresh auction")
	}
	if err := advance(tenant, 1, 0); err == nil {
		t.Fatal("superseded source projection")
	}
	// A separate closed control reader cannot assert a source advancement.
	closedDB := open("ADTECH_RUNTIME_READER_DSN")
	closedReader, err := configsnapshot.NewRuntimeRegistryReader(closedDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := closedDB.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ProjectEffectiveSourceEpoch(ctx, tenant, 3, 2, closedReader, cutover); err == nil {
		t.Fatal("unavailable control reader projected")
	}
	var epochs, claims, decisions, grants, reserved, consumed, journal, drift int64
	err = source.QueryRowContext(ctx, `SELECT
	  (SELECT count(*) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
	  reserved_nano,consumed_nano,
	  (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
	  (SELECT count(*) FROM adtech_budget.reconciliation_violations)
	  FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`, tenant).Scan(&epochs, &claims, &decisions, &grants, &reserved, &consumed, &journal, &drift)
	if err != nil || epochs != 2 || claims != 2 || decisions != 2 || grants != 2 || reserved != 202 || consumed != 0 || journal != 0 || drift != 0 {
		t.Fatalf("epoch=%d claims=%d decisions=%d grants=%d reserved=%d consumed=%d journal=%d drift=%d %v", epochs, claims, decisions, grants, reserved, consumed, journal, drift, err)
	}
	t.Log("PASS: actual controller renewal, supervisor readiness, local drain and cancellation deny fresh demand while DB lease remains live; history unaffected")
	t.Log("PASS: actual FencedTrader privilege drift rejected before ACK and historical completion; restored grants replay exactly")
	t.Log("PASS: dual database effective epoch projection, independent ACKed worker routers, one demand per key, exact history replay, restricted roles and zero drift")
}
