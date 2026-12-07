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

// Control-only trusted fixture. Source/traffic authorization is not tested.
func TestPostgresWorkerIncarnationLease(t *testing.T) {
	if os.Getenv("ADTECH_WORKER_LEASE_TEST") != "1" {
		t.Skip("disposable control DB required")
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
	writer, _ := NewRegistryWriter(open("ADTECH_CONFIG_WRITER_DSN"))
	rw, _ := NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	rr, _ := NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	pub, _ := NewPublisher(open("ADTECH_CONFIG_PUBLISHER_DSN"))
	acker, _ := NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
	actDB := open("ADTECH_RUNTIME_ACTIVATOR_DSN")
	activator, _ := NewRuntimeActivator(actDB, rr)
	controller, admin := open("ADTECH_CONFIG_CONTROLLER_DSN"), open("ADTECH_CONFIG_ADMIN_DSN")
	issuer, reader := open("ADTECH_WORKER_LEASE_CONTROLLER_DSN"), open("ADTECH_WORKER_LEASE_READER_DSN")
	const tenant = "worker-incarnation-lease"
	const worker = "worker.boot-1"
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
	issue := func(db *sql.DB, g int64, w, id string, ttl int) (int64, error) {
		var revision int64
		err := db.QueryRowContext(ctx, "SELECT adtech_config.issue_worker_lease($1,$2,$3,$4,$5)", tenant, g, w, id, ttl).Scan(&revision)
		return revision, err
	}
	renew := func(g, revision int64, id string, ttl int) (int64, error) {
		var next int64
		err := issuer.QueryRowContext(ctx, "SELECT adtech_config.renew_worker_lease($1,$2,$3,$4,$5,$6)", tenant, g, worker, id, revision, ttl).Scan(&next)
		return next, err
	}
	live := func(g int64, w, id string, want bool) {
		t.Helper()
		var got bool
		if err := reader.QueryRowContext(ctx, "SELECT adtech_config.worker_lease_live($1,$2,$3,$4)", tenant, g, w, id).Scan(&got); err != nil || got != want {
			t.Fatalf("lease live=%v want=%v: %v", got, want, err)
		}
	}
	publish(1, "lease-desired-one")
	if _, err := issue(issuer, 1, worker, "lease-one", 60); err == nil {
		t.Fatal("ACK granted lease")
	}
	activate(1, "lease-effective-one")
	for _, bad := range []struct {
		w, id string
		ttl   int
	}{{"worker.boot-2", "lease-one", 60}, {worker, "lease-one", 61}, {worker, "", 60}} {
		if _, err := issue(issuer, 1, bad.w, bad.id, bad.ttl); err == nil {
			t.Fatal("invalid lease issued")
		}
	}
	if _, err := issue(reader, 1, worker, "lease-one", 60); err == nil {
		t.Fatal("reader issued lease")
	}
	if rev, err := issue(issuer, 1, worker, "lease-one", 60); err != nil || rev != 1 {
		t.Fatalf("issue %d %v", rev, err)
	}
	var expiry time.Time
	if err := admin.QueryRowContext(ctx, "SELECT expires_at FROM adtech_config.worker_incarnation_lease WHERE tenant_id=$1 AND generation=1 AND worker_id=$2", tenant, worker).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	if rev, err := issue(issuer, 1, worker, "lease-one", 60); err != nil || rev != 1 {
		t.Fatalf("exact retry %d %v", rev, err)
	}
	var after time.Time
	if err := admin.QueryRowContext(ctx, "SELECT expires_at FROM adtech_config.worker_incarnation_lease WHERE tenant_id=$1 AND generation=1 AND worker_id=$2", tenant, worker).Scan(&after); err != nil || !after.Equal(expiry) {
		t.Fatal("issue retry extended expiry")
	}
	live(1, worker, "lease-one", true)
	live(1, worker, "wrong", false)
	// SQL EXECUTE privilege alone is not an acceptable Go capability: an
	// admin, mixed-role login, or a post-construction drift must fail closed.
	// Exact issue retry here is deliberately nonmutating, even on RED.
	guardKey := WorkerLeaseKey{TenantID: tenant, Generation: 1, WorkerID: worker, LeaseID: "lease-one"}
	t.Run("exact lease identities", func(t *testing.T) {
		broadWriter, _ := NewWorkerLeaseController(admin)
		broadReader, _ := NewWorkerLeaseReader(admin)
		if rev, err := broadWriter.Issue(ctx, guardKey, 60*time.Second); err == nil || rev != 0 {
			t.Error("administrator accepted as lease controller")
		}
		if got, err := broadReader.Live(ctx, guardKey); err == nil || got {
			t.Error("administrator accepted as lease reader")
		}
		typedWriter, _ := NewWorkerLeaseController(issuer)
		typedReader, _ := NewWorkerLeaseReader(reader)
		for _, change := range []struct {
			grant, revoke string
			check         func()
		}{
			{"GRANT SELECT ON adtech_config.worker_incarnation_lease TO adtech_worker_lease_reader_test",
				"REVOKE SELECT ON adtech_config.worker_incarnation_lease FROM adtech_worker_lease_reader_test", func() {
					if got, err := typedReader.Live(ctx, guardKey); err == nil || got {
						t.Error("reader direct table drift accepted")
					}
				}},
			{"GRANT EXECUTE ON FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) TO adtech_worker_lease_controller_test",
				"REVOKE EXECUTE ON FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) FROM adtech_worker_lease_controller_test", func() {
					if rev, err := typedWriter.Issue(ctx, guardKey, 60*time.Second); err == nil || rev != 0 {
						t.Error("controller extra function drift accepted")
					}
				}},
			{"GRANT adtech_config_worker_lease_controller TO adtech_worker_lease_reader_test",
				"REVOKE adtech_config_worker_lease_controller FROM adtech_worker_lease_reader_test", func() {
					if got, err := typedReader.Live(ctx, guardKey); err == nil || got {
						t.Error("mixed lease reader accepted")
					}
				}},
			{"REVOKE EXECUTE ON FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) FROM adtech_config_worker_lease_reader",
				"GRANT EXECUTE ON FUNCTION adtech_config.worker_lease_live(text,bigint,text,text) TO adtech_config_worker_lease_reader", func() {
					if got, err := typedReader.Live(ctx, guardKey); err == nil || got {
						t.Error("missing reader authority accepted")
					}
				}},
		} {
			if _, err := admin.ExecContext(ctx, change.grant); err != nil {
				t.Fatal(err)
			}
			change.check()
			if _, err := admin.ExecContext(ctx, change.revoke); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := typedReader.Live(ctx, guardKey); err != nil || !got {
			t.Fatalf("restored reader: %v %v", got, err)
		}
		if rev, err := typedWriter.Issue(ctx, guardKey, 60*time.Second); err != nil || rev != 1 {
			t.Fatalf("restored controller: %d %v", rev, err)
		}
	})
	if rev, err := renew(1, 1, "lease-one", 60); err != nil || rev != 2 {
		t.Fatalf("renew %d %v", rev, err)
	}
	if _, err := renew(1, 1, "lease-one", 60); err == nil {
		t.Fatal("stale renewal accepted")
	}
	// Exercise typed adapters over independent restricted pools.
	lc, err := NewWorkerLeaseController(issuer)
	if err != nil {
		t.Fatal(err)
	}
	lr, err := NewWorkerLeaseReader(reader)
	if err != nil {
		t.Fatal(err)
	}
	key := WorkerLeaseKey{TenantID: tenant, Generation: 1, WorkerID: worker, LeaseID: "lease-one"}
	if ok, err := lr.Live(ctx, key); err != nil || !ok {
		t.Fatalf("typed live %v %v", ok, err)
	}
	if rev, err := lc.Renew(ctx, key, 2, 60*time.Second); err != nil || rev != 3 {
		t.Fatalf("typed renewal %d %v", rev, err)
	}
	if rev, err := lc.Renew(ctx, key, 2, 60*time.Second); err == nil || rev != 0 {
		t.Fatal("typed stale revision accepted")
	}
	peerDB := open("ADTECH_WORKER_LEASE_CONTROLLER_DSN")
	peer, err := NewWorkerLeaseController(peerDB)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		rev int64
		err error
	}
	start, results := make(chan struct{}), make(chan outcome, 2)
	for _, controller := range []*WorkerLeaseController{lc, peer} {
		go func(controller *WorkerLeaseController) {
			<-start
			rev, err := controller.Renew(ctx, key, 3, 60*time.Second)
			results <- outcome{rev, err}
		}(controller)
	}
	close(start)
	success := 0
	for i := 0; i < 2; i++ {
		select {
		case got := <-results:
			if got.err == nil {
				if got.rev != 4 {
					t.Fatalf("wrong revision %d", got.rev)
				}
				success++
			} else if got.rev != 0 {
				t.Fatal("failed operation returned a revision")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if success != 1 {
		t.Fatalf("renew CAS winners %d", success)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if ok, err := lr.Live(canceled, key); err == nil || ok {
		t.Fatal("canceled read granted lease")
	}
	if rev, err := lc.Renew(canceled, key, 4, 60*time.Second); err == nil || rev != 0 {
		t.Fatal("canceled renewal succeeded")
	}
	publish(2, "lease-desired-two")
	live(1, worker, "lease-one", true)
	// Verify real lock overlap, not a sleep-based assertion: a pending
	// activation must serialize with renewal of the old generation.
	// Rollback allows the exact renewal; commit must fence it.
	peerDB.SetMaxOpenConns(1)
	var renewPID int
	if err := peerDB.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&renewPID); err != nil {
		t.Fatal(err)
	}
	currentRevision := int64(4)
	for _, commit := range []bool{false, true} {
		pending, err := actDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		defer pending.Rollback()
		var activatePID int
		if err := pending.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&activatePID); err != nil {
			t.Fatal(err)
		}
		var generation int64
		if err := pending.QueryRowContext(ctx, "SELECT adtech_config.activate_runtime($1,2,'lease-effective-two',1,$2,$3,$4)", tenant, s.Version(), m.Version(), pq.Array([]string{worker})).Scan(&generation); err != nil || generation != 2 {
			t.Fatalf("pending activation %d %v", generation, err)
		}
		// The read role sees only committed evidence, without taking the lock.
		live(1, worker, "lease-one", true)
		live(2, worker, "lease-two", false)
		done := make(chan outcome, 1)
		revision := currentRevision
		go func() { rev, err := peer.Renew(ctx, key, revision, 60*time.Second); done <- outcome{rev, err} }()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var waiting bool
			if err := admin.QueryRowContext(ctx, "SELECT $1::integer=ANY(pg_blocking_pids($2::integer))", activatePID, renewPID).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case got := <-done:
				t.Fatalf("renewal escaped pending activation: %+v", got)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("activation/renewal lock overlap not observed")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if commit {
			err = pending.Commit()
		} else {
			err = pending.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-done:
			if commit {
				var pg *pq.Error
				if got.rev != 0 || !errors.As(got.err, &pg) || string(pg.Code) != "40001" {
					t.Fatalf("committed activation did not fence renewal: %+v", got)
				}
			} else {
				if got.err != nil || got.rev != currentRevision+1 {
					t.Fatalf("rollback did not restore renewal: %+v", got)
				}
				currentRevision = got.rev
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	live(1, worker, "lease-one", false)
	if _, err := renew(1, currentRevision, "lease-one", 60); err == nil {
		t.Fatal("old generation renewed")
	}
	// An old MVCC snapshot cannot certify a live worker.
	staleRead, err := reader.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer staleRead.Rollback()
	var staleLive bool
	err = staleRead.QueryRowContext(ctx, "SELECT adtech_config.worker_lease_live($1,1,$2,'lease-one')", tenant, worker).Scan(&staleLive)
	var pg *pq.Error
	if staleLive || !errors.As(err, &pg) || string(pg.Code) != "25001" {
		t.Fatalf("repeatable read lease observation %v %v", staleLive, err)
	}
	if err := staleRead.Rollback(); err != nil {
		t.Fatal(err)
	}
	// Historical revocation is allowed with exact revision but never revives authority.
	if rev, err := lc.Revoke(ctx, key, currentRevision); err != nil || rev != currentRevision+1 {
		t.Fatalf("historical revocation %d %v", rev, err)
	}
	live(1, worker, "lease-one", false)
	t.Log("PASS: observed activation/renewal lock overlap; rollback permits renewal, commit fences it; stale MVCC refused")
	key2 := WorkerLeaseKey{TenantID: tenant, Generation: 2, WorkerID: worker, LeaseID: "lease-two"}
	if rev, err := lc.Issue(ctx, key2, 60*time.Second); err != nil || rev != 1 {
		t.Fatalf("typed issue %d %v", rev, err)
	}
	if rev, err := lc.Revoke(ctx, key2, 1); err != nil || rev != 2 {
		t.Fatalf("typed revoke %d %v", rev, err)
	}
	live(2, worker, "lease-two", false)
	if _, err := issue(issuer, 2, worker, "lease-two", 60); err == nil {
		t.Fatal("revoked lease resurrected")
	}
	if _, err := renew(2, 1, "lease-two", 60); err == nil {
		t.Fatal("revoked lease renewed")
	}
	// A trusted admin fixture sets an already elapsed lease without a sleep.
	publish(3, "lease-desired-three")
	activate(3, "lease-effective-three")
	if rev, err := issue(issuer, 3, worker, "lease-three", 60); err != nil || rev != 1 {
		t.Fatalf("third lease %d %v", rev, err)
	}
	if _, err := admin.ExecContext(ctx, "UPDATE adtech_config.worker_incarnation_lease SET issued_at=clock_timestamp()-interval '2 minutes',expires_at=clock_timestamp()-interval '1 minute' WHERE tenant_id=$1 AND generation=3 AND worker_id=$2", tenant, worker); err != nil {
		t.Fatal(err)
	}
	live(3, worker, "lease-three", false)
	if _, err := renew(3, 1, "lease-three", 60); err == nil {
		t.Fatal("expired lease renewed")
	}
	if _, err := issue(issuer, 3, worker, "replacement", 60); err == nil {
		t.Fatal("expired lease replaced")
	}
	if _, err := issuer.ExecContext(ctx, "SELECT * FROM adtech_config.worker_incarnation_lease"); err == nil {
		t.Fatal("controller direct table access")
	}
	if _, err := reader.ExecContext(ctx, "SELECT * FROM adtech_config.worker_incarnation_lease"); err == nil {
		t.Fatal("reader direct table access")
	}
}
