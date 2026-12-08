package configsnapshot

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/lib/pq"
)

// Dedicated control-only evidence test, on the populated schema8 -> schema9
// fixture. This does not authorize source admission.
func TestPostgresWorkerLeaseEvidence(t *testing.T) {
	if os.Getenv("ADTECH_WORKER_LEASE_EVIDENCE_TEST") != "1" {
		t.Skip("disposable schema9 control DB required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	admin := open("ADTECH_CONFIG_ADMIN_DSN")
	issuer := open("ADTECH_WORKER_LEASE_CONTROLLER_DSN")
	oldReader := open("ADTECH_WORKER_LEASE_READER_DSN")
	evidenceDB := open("ADTECH_WORKER_LEASE_EVIDENCE_DSN")
	writer, _ := NewRegistryWriter(open("ADTECH_CONFIG_WRITER_DSN"))
	rw, _ := NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	rr, _ := NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	pub, _ := NewPublisher(open("ADTECH_CONFIG_PUBLISHER_DSN"))
	acker, _ := NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
	activator, _ := NewRuntimeActivator(open("ADTECH_RUNTIME_ACTIVATOR_DSN"), rr)
	controller := open("ADTECH_CONFIG_CONTROLLER_DSN")
	lease, _ := NewWorkerLeaseController(issuer)
	reader, _ := NewWorkerLeaseEvidenceReader(evidenceDB)
	const tenant = "worker-lease-evidence"
	const worker = "evidence-worker"
	seed, draft := runtimeFixture(t)
	s, err := Compile(Draft{TenantID: tenant, Routes: seed.Routes()})
	if err != nil {
		t.Fatal(err)
	}
	m, err := CompileRuntime(s, draft)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := rw.Put(ctx, m, s); err != nil {
		t.Fatal(err)
	}
	publish := func(g int64, op string) {
		t.Helper()
		if got, err := pub.Request(ctx, op, g-1, s); err != nil || got != g {
			t.Fatalf("publish %d %v", got, err)
		}
		for _, q := range []string{"SELECT adtech_config.bind_registered_projection($1,$2,$3,$4)", "SELECT adtech_config.confirm_projection($1,$2,$3,$4,1)"} {
			if _, err := controller.ExecContext(ctx, q, tenant, g, s.Version(), m.Version()); err != nil {
				t.Fatal(err)
			}
		}
		if err := acker.Record(ctx, tenant, g, worker, s.Version(), m.Version()); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(g int64, op string) {
		t.Helper()
		if err := activator.Activate(ctx, tenant, RuntimeActivation{Generation: g, ExpectedEffectiveGeneration: g - 1, OperationID: op, SnapshotVersion: s.Version(), RuntimeVersion: m.Version(), WorkerIDs: []string{worker}}); err != nil {
			t.Fatal(err)
		}
	}
	key := WorkerLeaseKey{TenantID: tenant, Generation: 1, WorkerID: worker, LeaseID: "lease-one"}
	noEvidence := func(k WorkerLeaseKey) {
		t.Helper()
		got, found, err := reader.Read(ctx, k)
		if err != nil || found || got != (WorkerLeaseEvidence{}) {
			t.Fatalf("unexpected evidence found=%v err=%v", found, err)
		}
	}
	require := func(k WorkerLeaseKey, rev int64, op string, max time.Duration) WorkerLeaseEvidence {
		t.Helper()
		got, found, err := reader.Read(ctx, k)
		if err != nil || !found || got.Key != k || got.Revision != rev || got.ActivationOperationID != op || got.RuntimeVersion != m.Version() || got.SnapshotVersion != s.Version() || got.Remaining <= 0 || got.Remaining > max || got.Remaining%time.Millisecond != 0 {
			t.Fatalf("invalid evidence %+v found=%v err=%v", got, found, err)
		}
		return got
	}
	publish(1, "desired-one")
	noEvidence(key)
	activate(1, "active-one")
	noEvidence(key)
	if rev, err := lease.Issue(ctx, key, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("issue %d %v", rev, err)
	}
	first := require(key, 1, "active-one", 60*time.Second)
	legacyReader, _ := NewWorkerLeaseReader(oldReader)
	if live, err := legacyReader.Live(ctx, key); err != nil || !live {
		t.Fatalf("schema8 live reader incompatible: %v %v", live, err)
	}
	wait := time.NewTimer(30 * time.Millisecond)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-wait.C:
	}
	second := require(key, 1, "active-one", first.Remaining)
	if second.Remaining >= first.Remaining {
		t.Fatal("read extended or froze remaining lifetime")
	}
	for _, bad := range []WorkerLeaseKey{{tenant, 1, worker, "wrong"}, {tenant, 1, "wrong", key.LeaseID}, {"other-tenant", 1, worker, key.LeaseID}, {tenant, 2, worker, key.LeaseID}} {
		noEvidence(bad)
	}
	if rev, err := lease.Renew(ctx, key, 1, 30*time.Second); err != nil || rev != 2 {
		t.Fatalf("renew %d %v", rev, err)
	}
	require(key, 2, "active-one", 30*time.Second)
	// Uncommitted updates must not be read as committed authority.
	tx, err := issuer.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var revision int64
	if err := tx.QueryRowContext(ctx, "SELECT adtech_config.renew_worker_lease($1,1,$2,$3,2,60)", tenant, worker, key.LeaseID).Scan(&revision); err != nil || revision != 3 {
		t.Fatalf("pending renewal %d %v", revision, err)
	}
	require(key, 2, "active-one", 30*time.Second)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	require(key, 2, "active-one", 30*time.Second)
	// No predecessor login or additional capabilities accepted by typed reader.
	for _, db := range []*sql.DB{admin, oldReader, issuer} {
		wrong, _ := NewWorkerLeaseEvidenceReader(db)
		if got, found, err := wrong.Read(ctx, key); err == nil || found || got != (WorkerLeaseEvidence{}) {
			t.Error("unsafe evidence reader accepted")
		}
	}
	const signature = "adtech_config.read_worker_lease_evidence(text,bigint,text,text)"
	for _, db := range []*sql.DB{oldReader, issuer} {
		if _, err := db.ExecContext(ctx, "SELECT * FROM adtech_config.read_worker_lease_evidence($1,1,$2,$3)", tenant, worker, key.LeaseID); err == nil {
			t.Error("old role got evidence function")
		}
	}
	for _, q := range []string{"SELECT * FROM adtech_config.worker_incarnation_lease", "SELECT adtech_config.worker_lease_live('worker-lease-evidence',1,'evidence-worker','lease-one')", "SELECT adtech_config.revoke_worker_lease('worker-lease-evidence',1,'evidence-worker','lease-one',2)"} {
		if _, err := evidenceDB.ExecContext(ctx, q); err == nil {
			t.Errorf("evidence role accepted forbidden SQL: %s", q)
		}
	}
	for _, drift := range [][2]string{
		{"GRANT SELECT (revision) ON adtech_config.worker_incarnation_lease TO adtech_worker_lease_evidence_test", "REVOKE SELECT (revision) ON adtech_config.worker_incarnation_lease FROM adtech_worker_lease_evidence_test"},
		{"GRANT EXECUTE ON FUNCTION " + signature + " TO adtech_worker_lease_evidence_test WITH GRANT OPTION", "REVOKE EXECUTE ON FUNCTION " + signature + " FROM adtech_worker_lease_evidence_test"},
		{"GRANT adtech_config_worker_lease_reader TO adtech_worker_lease_evidence_test", "REVOKE adtech_config_worker_lease_reader FROM adtech_worker_lease_evidence_test"},
	} {
		if _, err := admin.ExecContext(ctx, drift[0]); err != nil {
			t.Fatal(err)
		}
		got, found, err := reader.Read(ctx, key)
		if err == nil || found || got != (WorkerLeaseEvidence{}) {
			t.Error("drifted evidence reader accepted")
		}
		if _, err := admin.ExecContext(ctx, drift[1]); err != nil {
			t.Fatal(err)
		}
		require(key, 2, "active-one", 30*time.Second)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if got, found, err := reader.Read(canceled, key); err == nil || found || got != (WorkerLeaseEvidence{}) {
		t.Fatal("canceled evidence accepted")
	}
	stale, err := evidenceDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Rollback()
	_, err = stale.ExecContext(ctx, "SELECT * FROM adtech_config.read_worker_lease_evidence($1,1,$2,$3)", tenant, worker, key.LeaseID)
	var pg *pq.Error
	if !errors.As(err, &pg) || pg.Code != "25001" {
		t.Fatalf("stale snapshot allowed: %v", err)
	}
	stale.Rollback()
	publish(2, "desired-two")
	require(key, 2, "active-one", 30*time.Second)
	activate(2, "active-two")
	noEvidence(key)
	key2 := WorkerLeaseKey{tenant, 2, worker, "lease-two"}
	noEvidence(key2)
	if rev, err := lease.Issue(ctx, key2, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("issue second %d %v", rev, err)
	}
	require(key2, 1, "active-two", 60*time.Second)
	// Actual database clock bound; corrupted fixture-only future deadline
	// must fail closed rather than being capped to a fresh full TTL.
	if _, err := admin.ExecContext(ctx, "UPDATE adtech_config.worker_incarnation_lease SET expires_at=clock_timestamp()+interval '2 minutes' WHERE tenant_id=$1 AND generation=2", tenant); err != nil {
		t.Fatal(err)
	}
	noEvidence(key2)
	if _, err := admin.ExecContext(ctx, "UPDATE adtech_config.worker_incarnation_lease SET issued_at=clock_timestamp()-interval '2 minutes',expires_at=clock_timestamp()-interval '1 minute' WHERE tenant_id=$1 AND generation=2", tenant); err != nil {
		t.Fatal(err)
	}
	noEvidence(key2)
	publish(3, "desired-three")
	activate(3, "active-three")
	key3 := WorkerLeaseKey{tenant, 3, worker, "lease-three"}
	if rev, err := lease.Issue(ctx, key3, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("issue third %d %v", rev, err)
	}
	require(key3, 1, "active-three", 60*time.Second)
	if rev, err := lease.Revoke(ctx, key3, 1); err != nil || rev != 2 {
		t.Fatalf("revoke %d %v", rev, err)
	}
	noEvidence(key3)
	t.Log("PASS: current exact lease tuple, revision, decreasing bounded DB-clock lifetime, committed-only read, actual restricted login and drift rejection")
}
