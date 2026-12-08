package demo

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
)

// Actual dual DB, trusted operator fixture. This tests projection only;
// there are deliberately no leased claim/record functions or opt-in yet.
func TestPostgresSourceWorkerLeaseProjection(t *testing.T) {
	if os.Getenv("ADTECH_SOURCE_LEASE_PROJECTION_TEST") != "1" {
		t.Skip("disposable two-database source19/control9 required")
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
		t.Cleanup(func() { db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		return db
	}
	admin := open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	projectorDB := open("ADTECH_SOURCE_LEASE_PROJECTOR_DSN")
	peerDB := open("ADTECH_SOURCE_LEASE_PROJECTOR_DSN")
	peerDB.SetMaxOpenConns(1)
	pending := open("ADTECH_SOURCE_LEASE_PENDING_DSN")
	oldTrader := open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	epochDB := open("ADTECH_ADMISSION_PROJECTOR_DSN")
	controlDB := open("ADTECH_WORKER_LEASE_EVIDENCE_DSN")
	var sourceName, controlName string
	if err := admin.QueryRowContext(ctx, "SELECT current_database()").Scan(&sourceName); err != nil {
		t.Fatal(err)
	}
	if err := controlDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&controlName); err != nil || sourceName == controlName {
		t.Fatal("independent control databases required")
	}
	writer, _ := configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"))
	reader, _ := configsnapshot.NewRegistryReader(open("ADTECH_PROJECTION_READER_DSN"))
	publisher, _ := configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"))
	rw, _ := configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	rr, _ := configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	installer, _ := configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"))
	verifier, _ := configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
	reconciler, err := configsnapshot.NewProjectionReconciler(open("ADTECH_PROJECTION_CONTROLLER_DSN"), reader, installer, verifier)
	if err != nil {
		t.Fatal(err)
	}
	acker, _ := configsnapshot.NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
	activator, _ := configsnapshot.NewRuntimeActivator(open("ADTECH_RUNTIME_ACTIVATOR_DSN"), rr)
	epoch, _ := decision.NewEpochProjector(epochDB)
	control, _ := configsnapshot.NewWorkerLeaseController(open("ADTECH_WORKER_LEASE_CONTROLLER_DSN"))
	evidence, _ := configsnapshot.NewWorkerLeaseEvidenceReader(controlDB)
	projector, _ := decision.NewSourceWorkerLeaseProjector(projectorDB)
	peer, _ := decision.NewSourceWorkerLeaseProjector(peerDB)
	const tenant = "source-lease-projection-go"
	const login1 = "adtech_lease_pending_one"
	const login2 = "adtech_lease_pending_two"
	const login3 = "adtech_lease_pending_three"
	const login4 = "adtech_lease_pending_four"
	if _, err := admin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)", tenant); err != nil {
		t.Fatal(err)
	}
	s, draft := policyManifestFixture(t, tenant, "http://127.0.0.1:19200/bid") // no DSP is invoked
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
	workers := []string{"worker-one", "worker-two", "worker-three"}
	stage := func(g int64, publishOp, activeOp string) {
		t.Helper()
		if v, err := publisher.Request(ctx, publishOp, g-1, s); err != nil || v != g {
			t.Fatalf("publication %d %v", v, err)
		}
		if err := reconciler.ReconcileRegistered(ctx, tenant, g, s.Version(), m.Version(), rr); err != nil {
			t.Fatal(err)
		}
		// Trusted ACK fixture; does not claim the pending source login can trade.
		for _, w := range workers {
			if err := acker.Record(ctx, tenant, g, w, s.Version(), m.Version()); err != nil {
				t.Fatal(err)
			}
		}
		if err := activator.Activate(ctx, tenant, configsnapshot.RuntimeActivation{Generation: g, ExpectedEffectiveGeneration: g - 1, OperationID: activeOp, SnapshotVersion: s.Version(), RuntimeVersion: m.Version(), WorkerIDs: workers}); err != nil {
			t.Fatal(err)
		}
		if err := ProjectEffectiveSourceEpoch(ctx, tenant, g, g-1, rr, epoch); err != nil {
			t.Fatal(err)
		}
	}
	key := func(g int64, w, l string) configsnapshot.WorkerLeaseKey {
		return configsnapshot.WorkerLeaseKey{TenantID: tenant, Generation: g, WorkerID: w, LeaseID: l}
	}
	k1, k2, k3 := key(1, workers[0], "lease-one"), key(1, workers[1], "lease-two"), key(1, workers[2], "lease-three")
	const beginSQL = "SELECT adtech_budget.begin_source_worker_lease_observation($1,$2,$3,$4,$5,$6)"
	mustFail := func(err error) {
		t.Helper()
		if err == nil {
			t.Fatal("expected failure, operation succeeded")
		}
	}
	stage(1, "publish-one", "activate-one")
	for _, db := range []*sql.DB{pending, oldTrader, epochDB} {
		_, err := db.ExecContext(ctx, beginSQL, tenant, 1, k1.WorkerID, k1.LeaseID, login1, 0)
		mustFail(err)
	}
	if _, err := projectorDB.ExecContext(ctx, "SELECT * FROM adtech_budget.source_worker_lease"); err == nil {
		t.Fatal("projector got direct table access")
	}
	if _, err := pending.ExecContext(ctx, "SELECT adtech_budget.read_auction_decision($1,'a','i','USD',1,$2)", tenant, m.Version()); err == nil {
		t.Fatal("pending login can read source")
	}
	for _, db := range []*sql.DB{admin, oldTrader, epochDB} {
		wrong, _ := decision.NewSourceWorkerLeaseProjector(db)
		_, err := wrong.Observe(ctx, evidence, k1, login1, 0)
		mustFail(err)
	}
	_, err = projector.Observe(ctx, evidence, key(1, "not-selected", "bad"), login1, 0)
	mustFail(err)
	_, err = projector.Observe(ctx, evidence, k1, "adtech_fenced_trader_test", 0)
	mustFail(err)
	_, err = projector.Observe(ctx, evidence, k1, login1, 0)
	mustFail(err) // no live control evidence
	if _, found, err := projector.Receipt(ctx, k1, "absent"); err != nil || found {
		t.Fatalf("absent receipt %v %v", found, err)
	}
	if rev, err := control.Issue(ctx, k1, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("issue %d %v", rev, err)
	}
	obs, err := projector.Observe(ctx, evidence, k1, login1, 0)
	if err != nil {
		t.Fatal(err)
	}
	var started time.Time
	if err := admin.QueryRowContext(ctx, "SELECT challenge_started_at FROM adtech_budget.source_worker_lease WHERE tenant_id=$1 AND generation=1 AND worker_id=$2", tenant, k1.WorkerID).Scan(&started); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond) // elapsed source time must NOT become fresh TTL
	first, err := projector.Apply(ctx, obs, "project-one")
	if err != nil || first.Revision != 1 || first.Kind != "PROJECT" {
		t.Fatalf("first receipt %v %v", first, err)
	}
	var remaining int
	if err := admin.QueryRowContext(ctx, "SELECT remaining_ms FROM adtech_budget.source_worker_lease_receipt WHERE tenant_id=$1 AND operation_id='project-one'", tenant).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if !first.Deadline.Equal(started.Add(time.Duration(remaining-1000)*time.Millisecond)) || first.Deadline.After(started.Add(59*time.Second)) {
		t.Fatal("deadline was extended on receipt")
	}
	same, err := projector.Apply(ctx, obs, "project-one")
	if err != nil || !same.Deadline.Equal(first.Deadline) {
		t.Fatal("exact retry extended deadline")
	}
	_, err = projector.Apply(ctx, obs, "different-operation")
	mustFail(err)
	recovered, found, err := peer.Receipt(ctx, k1, "project-one")
	if err != nil || !found || recovered.Revision != 1 || !recovered.Deadline.Equal(first.Deadline) {
		t.Fatal("independent receipt recovery failed")
	}
	_, _, err = peer.Receipt(ctx, k2, "project-one")
	mustFail(err)
	// A point-in-time catalog check on each real transaction, not constructor.
	if _, err := admin.ExecContext(ctx, "GRANT SELECT (revision) ON adtech_budget.source_worker_lease TO adtech_source_lease_projector_test"); err != nil {
		t.Fatal(err)
	}
	_, _, err = projector.Receipt(ctx, k1, "project-one")
	mustFail(err)
	if _, err := admin.ExecContext(ctx, "REVOKE SELECT (revision) ON adtech_budget.source_worker_lease FROM adtech_source_lease_projector_test"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := projector.Receipt(ctx, k1, "project-one"); err != nil || !found {
		t.Fatal("restored capability rejected")
	}
	if _, err := admin.ExecContext(ctx, "GRANT adtech_budget_lease_projector TO adtech_source_lease_projector_test WITH ADMIN OPTION"); err != nil {
		t.Fatal(err)
	}
	_, _, err = projector.Receipt(ctx, k1, "project-one")
	mustFail(err)
	if _, err := admin.ExecContext(ctx, "REVOKE ADMIN OPTION FOR adtech_budget_lease_projector FROM adtech_source_lease_projector_test"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := projector.Receipt(ctx, k1, "project-one"); err != nil || !found {
		t.Fatal("restored membership rejected")
	}
	staleTx, err := projectorDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	_, err = staleTx.ExecContext(ctx, beginSQL, tenant, 1, k1.WorkerID, k1.LeaseID, login1, 1)
	mustFail(err)
	staleTx.Rollback()
	// Newer control revision, existing source CAS, replacement invalidates old challenge.
	if rev, err := control.Renew(ctx, k1, 1, 30*time.Second); err != nil || rev != 2 {
		t.Fatalf("renew %d %v", rev, err)
	}
	old, err := projector.Observe(ctx, evidence, k1, login1, 1)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := projector.Observe(ctx, evidence, k1, login1, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = projector.Apply(ctx, old, "stale-challenge")
	mustFail(err)
	second, err := projector.Apply(ctx, latest, "project-two")
	if err != nil || second.Revision != 2 || !second.Deadline.Before(first.Deadline) {
		t.Fatalf("shortened renewal %v %v", second, err)
	}
	_, err = projector.Observe(ctx, evidence, k1, login1, 2)
	mustFail(err) // control revision equality
	if rev, err := control.Renew(ctx, k1, 2, 60*time.Second); err != nil || rev != 3 {
		t.Fatalf("renew %d %v", rev, err)
	}
	delayed, err := projector.Observe(ctx, evidence, k1, login1, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Explicitly observed lock overlap, with old source projection waiting BEHIND revoke.
	tx, err := projectorDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var revokePID, applyPID int
	if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&revokePID); err != nil {
		t.Fatal(err)
	}
	if err := peerDB.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&applyPID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT adtech_budget.revoke_source_worker_lease($1,1,$2,$3,2,'revoke-one')", tenant, k1.WorkerID, k1.LeaseID).Scan(new(int64)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := peer.Apply(ctx, delayed, "late-apply"); done <- err }()
	until := time.Now().Add(3 * time.Second)
	for {
		var blocked bool
		if err := admin.QueryRowContext(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer))", revokePID, applyPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("apply escaped lock: %v", err)
		default:
		}
		if time.Now().After(until) {
			t.Fatal("source revoke/apply lock overlap not observed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		mustFail(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, found, err := peer.Receipt(ctx, k1, "late-apply"); err != nil || found {
		t.Fatal("rejected apply wrote receipt")
	}
	revocation, found, err := peer.Receipt(ctx, k1, "revoke-one")
	if err != nil || !found || revocation.Kind != "REVOKE" || revocation.Revision != 2 {
		t.Fatalf("revocation receipt %v %v %v", revocation, found, err)
	}
	if r, err := peer.Revoke(ctx, k1, 2, "revoke-one"); err != nil || r.Revision != 2 {
		t.Fatal("exact revoke retry unsuccessful")
	}
	_, err = peer.Revoke(ctx, k1, 2, "revoke-different")
	mustFail(err)
	if live, found, err := evidence.Read(ctx, k1); err != nil || !found || live.Revision != 3 {
		t.Fatal("source revoke changed control")
	}
	oldReplay, err := peer.Apply(ctx, obs, "project-one")
	if err != nil || !oldReplay.Deadline.Equal(first.Deadline) {
		t.Fatal("historical receipt not recoverable")
	}
	// First-revocation tombstone: no login, no lease, no delayed challenge can revive it.
	if _, err := peer.Revoke(ctx, k2, 0, "tombstone-two"); err != nil {
		t.Fatal(err)
	}
	if _, err := control.Issue(ctx, k2, 60*time.Second); err != nil {
		t.Fatal(err)
	}
	_, err = peer.Observe(ctx, evidence, k2, login2, 0)
	mustFail(err)
	_, err = peer.Observe(ctx, evidence, key(1, workers[1], "replacement"), login2, 0)
	mustFail(err)
	// Five-second real source clock challenge expiry, then a fresh deliberate observation.
	if _, err := control.Issue(ctx, k3, 60*time.Second); err != nil {
		t.Fatal(err)
	}
	elapsed, err := peer.Observe(ctx, evidence, k3, login3, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5100 * time.Millisecond)
	_, err = peer.Apply(ctx, elapsed, "elapsed")
	mustFail(err)
	// Pending worker with delegation permission is not a safe incarnation.
	if _, err := admin.ExecContext(ctx, "GRANT adtech_budget_leased_trader TO adtech_lease_pending_three WITH ADMIN OPTION"); err != nil {
		t.Fatal(err)
	}
	_, err = peer.Observe(ctx, evidence, k3, login3, 0)
	mustFail(err)
	if _, err := admin.ExecContext(ctx, "REVOKE ADMIN OPTION FOR adtech_budget_leased_trader FROM adtech_lease_pending_three"); err != nil {
		t.Fatal(err)
	}
	// Real direct SQL validation on the restricted projector, including
	// malformed evidence fields and a conservatively shortened lifetime.
	var challenge string
	if err := projectorDB.QueryRowContext(ctx, beginSQL, tenant, 1, k3.WorkerID, k3.LeaseID, login3, 0).Scan(&challenge); err != nil {
		t.Fatal(err)
	}
	ev, found, err := evidence.Read(ctx, k3)
	if err != nil || !found || ev.Remaining < 2*time.Second {
		t.Fatal("no control evidence")
	}
	const applySQL = "SELECT adtech_budget.project_source_worker_lease($1,1,$2,$3,$4,0,$5,$6,$7,$8,$9,$10,$11)"
	for _, bad := range []struct {
		runtime, activation string
		milliseconds        int
	}{
		{"wrong", ev.ActivationOperationID, 1200}, {ev.RuntimeVersion, "wrong", 1200},
		{ev.RuntimeVersion, ev.ActivationOperationID, 1000}, {ev.RuntimeVersion, ev.ActivationOperationID, 60001},
	} {
		_, err := projectorDB.ExecContext(ctx, applySQL, tenant, k3.WorkerID, k3.LeaseID, login3, challenge, "invalid-evidence", ev.Revision, ev.SnapshotVersion, bad.runtime, bad.activation, bad.milliseconds)
		mustFail(err)
	}
	// The trusted projector may conservatively shorten the observed bound.
	// A 3s bound minus the fixed margin gives <=2s, still under live
	// control duration. No fixture changes to the source deadline.
	var shortDeadline time.Time
	if err := projectorDB.QueryRowContext(ctx, applySQL, tenant, k3.WorkerID, k3.LeaseID, login3, challenge, "project-three", ev.Revision, ev.SnapshotVersion, ev.RuntimeVersion, ev.ActivationOperationID, 3000).Scan(&shortDeadline); err != nil {
		t.Fatal(err)
	}
	waitUntil := time.Now().Add(5 * time.Second)
	for {
		var expired bool
		if err := admin.QueryRowContext(ctx, "SELECT clock_timestamp()>=$1", shortDeadline).Scan(&expired); err != nil {
			t.Fatal(err)
		}
		if expired {
			break
		}
		if time.Now().After(waitUntil) {
			t.Fatal("short source lease did not expire")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := control.Renew(ctx, k3, 1, 60*time.Second); err != nil {
		t.Fatal(err)
	}
	_, err = peer.Observe(ctx, evidence, k3, login3, 1)
	mustFail(err)
	// Same-digest generation change does not reuse worker lease or login.
	stage(2, "publish-two", "activate-two")
	_, err = peer.Observe(ctx, evidence, k3, login3, 1)
	mustFail(err)
	if _, found, err := peer.Receipt(ctx, k1, "project-one"); err != nil || !found {
		t.Fatal("cutover erased history")
	}
	k4 := key(2, workers[0], "lease-four")
	if _, err := control.Issue(ctx, k4, 60*time.Second); err != nil {
		t.Fatal(err)
	}
	_, err = peer.Observe(ctx, evidence, k4, login1, 0)
	mustFail(err)
	changed, err := peer.Observe(ctx, evidence, k4, login4, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, "ALTER ROLE adtech_lease_pending_four RENAME TO adtech_lease_pending_four_old"); err != nil {
		t.Fatal(err)
	}
	_, err = peer.Apply(ctx, changed, "renamed-login")
	mustFail(err)
	if _, err := peer.Revoke(ctx, k4, 0, "retire-renamed-login"); err != nil {
		t.Fatal("revocation requires no login", err)
	}
	// No financial or admission effects in this slice.
	var claims, decisions, reservations, journal, drift int64
	if err := admin.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
  (SELECT count(*) FROM adtech_budget.reconciliation_violations)`, tenant).Scan(&claims, &decisions, &reservations, &journal, &drift); err != nil {
		t.Fatal(err)
	}
	if claims != 0 || decisions != 0 || reservations != 0 || journal != 0 || drift != 0 {
		t.Fatalf("unexpected trading effects %d %d %d %d %d", claims, decisions, reservations, journal, drift)
	}
	t.Log("PASS: dual DB challenge-before-read, bounded source deadline, revision CAS, receipts, terminal tombstone, observed revoke/apply lock overlap, login binding, epoch cutover and zero trading effects")
}
