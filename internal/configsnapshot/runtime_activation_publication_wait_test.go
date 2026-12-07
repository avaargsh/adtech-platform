package configsnapshot

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/lib/pq"
)

// A control-only gate: confirmations/ACKs are trusted fixture assertions.
// The separate demo test covers the source-side build and reconciliation.
func TestPostgresActivationPublicationWait(t *testing.T) {
	if os.Getenv("ADTECH_ACTIVATION_PUBLICATION_WAIT_TEST") != "1" {
		t.Skip("disposable control database required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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
	sqlstate := func(err error, want string) {
		t.Helper()
		var pg *pq.Error
		if !errors.As(err, &pg) || string(pg.Code) != want {
			t.Fatalf("want SQLSTATE %s, got %v", want, err)
		}
	}
	writer, _ := NewRegistryWriter(open("ADTECH_CONFIG_WRITER_DSN"))
	rw, _ := NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	rr, _ := NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	pubDB := open("ADTECH_CONFIG_PUBLISHER_DSN")
	pub, _ := NewPublisher(pubDB)
	controller, admin := open("ADTECH_CONFIG_CONTROLLER_DSN"), open("ADTECH_CONFIG_ADMIN_DSN")
	acker, _ := NewRuntimePreparationAcker(open("ADTECH_RUNTIME_ACK_DSN"))
	actDB := open("ADTECH_RUNTIME_ACTIVATOR_DSN")
	activator, err := NewRuntimeActivator(actDB, rr)
	if err != nil {
		t.Fatal(err)
	}
	const tenant = "activation-first-fence"
	const worker = "worker-a.boot-1"
	seed, draft := runtimeFixture(t)
	s, err := Compile(Draft{TenantID: tenant, Routes: seed.Routes()})
	if err != nil {
		t.Fatal(err)
	}
	m, err := CompileRuntime(s, draft)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Compile(Draft{TenantID: "activation-fence-unrelated", Routes: seed.Routes()})
	if err != nil {
		t.Fatal(err)
	}
	for _, snap := range []*Snapshot{s, other} {
		if err := writer.Put(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}
	if err := rw.Put(ctx, m, s); err != nil {
		t.Fatal(err)
	}
	if g, err := pub.Request(ctx, "desired-one", 0, s); err != nil || g != 1 {
		t.Fatalf("initial publication %d: %v", g, err)
	}

	bind := func(g int64) {
		t.Helper()
		for _, q := range []string{
			"SELECT adtech_config.bind_registered_projection($1,$2,$3,$4)",
			"SELECT adtech_config.confirm_projection($1,$2,$3,$4,1)",
		} {
			if _, err := controller.ExecContext(ctx, q, tenant, g, s.Version(), m.Version()); err != nil {
				t.Fatal(err)
			}
		}
	}
	ack := func(g int64) {
		t.Helper()
		if err := acker.Record(ctx, tenant, g, worker, s.Version(), m.Version()); err != nil {
			t.Fatal(err)
		}
	}
	req := func(g, previous int64, op string) RuntimeActivation {
		return RuntimeActivation{
			Generation: g, ExpectedEffectiveGeneration: previous, OperationID: op,
			SnapshotVersion: s.Version(), RuntimeVersion: m.Version(), WorkerIDs: []string{worker},
		}
	}
	effective := func(reader *RuntimeRegistryReader, want int64, op string) {
		t.Helper()
		a, manifest, snap, found, err := reader.EffectiveRuntime(ctx, tenant)
		if err != nil {
			t.Fatal(err)
		}
		if want == 0 {
			if found || manifest != nil || snap != nil || !reflect.DeepEqual(a, RuntimeActivation{}) {
				t.Fatal("uncommitted activation became visible")
			}
			return
		}
		if !found || manifest == nil || snap == nil || a.Generation != want ||
			a.OperationID != op || manifest.Version() != m.Version() || snap.Version() != s.Version() ||
			!reflect.DeepEqual(a.WorkerIDs, []string{worker}) {
			t.Fatalf("unexpected effective receipt %+v, found=%t", a, found)
		}
	}
	count := func(g int64, want int) {
		t.Helper()
		for _, table := range []string{"runtime_activation", "runtime_activation_worker"} {
			var n int
			q := "SELECT count(*) FROM adtech_config." + table + " WHERE tenant_id=$1 AND generation=$2"
			if err := admin.QueryRowContext(ctx, q, tenant, g).Scan(&n); err != nil || n != want {
				t.Fatalf("%s generation %d count %d want %d: %v", table, g, n, want, err)
			}
		}
	}
	waitForBlock := func(holder, waiter int, done <-chan error) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			var blocked bool
			if err := admin.QueryRowContext(ctx, "SELECT $1::int=ANY(pg_blocking_pids($2::int))", holder, waiter).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			if blocked {
				return
			}
			select {
			case err := <-done:
				t.Fatalf("operation escaped activation lock: %v", err)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("no observed wait on activation transaction")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// All generations intentionally reuse the same immutable digest.
	// A prior ACK must never substitute for the new generation's ACK.
	for _, tc := range []struct {
		g, previous int64
		op, priorOp, nextOp string
		commit bool
	}{
		{1, 0, "activate-one", "", "desired-two", true},
		{2, 1, "activate-two", "activate-one", "desired-three", false},
	} {
		func() {
			bind(tc.g)
			r := req(tc.g, tc.previous, tc.op)
			sqlstate(activator.Activate(ctx, tenant, r), "23514")
			ack(tc.g)
			tx, err := actDB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			var holder, waiter int
			if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&holder); err != nil {
				t.Fatal(err)
			}
			var g int64
			if err := tx.QueryRowContext(ctx, "SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5,$6,$7)", tenant, r.Generation, r.OperationID, r.ExpectedEffectiveGeneration, r.SnapshotVersion, r.RuntimeVersion, pq.Array(r.WorkerIDs)).Scan(&g); err != nil || g != tc.g {
				t.Fatalf("tentative activation %d: %v", g, err)
			}
			conn, err := pubDB.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { tx.Rollback(); conn.Close() }()
			if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&waiter); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				var next int64
				err := conn.QueryRowContext(ctx, "SELECT adtech_config.request_publication($1,$2,$3,$4)", tenant, tc.nextOp, tc.g, s.Version()).Scan(&next)
				if err == nil && next != tc.g+1 {
					err = errors.New("unexpected successor generation")
				}
				done <- err
			}()
			waitForBlock(holder, waiter, done)
			effective(rr, tc.previous, tc.priorOp)
			count(tc.g, 0)
			if tc.g == 1 {
				independentCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				defer stop()
				if g, err := pub.Request(independentCtx, "independent", 0, other); err != nil || g != 1 {
					t.Fatalf("unrelated tenant blocked %d: %v", g, err)
				}
			}
			if tc.commit {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if tc.commit {
				effective(rr, tc.g, tc.op)
				count(tc.g, 1)
			} else {
				effective(rr, tc.previous, tc.priorOp)
				count(tc.g, 0)
			}
			sqlstate(activator.Activate(ctx, tenant, r), "40001")
		}()
	}

	// Two independent activators contend for the same current generation
	// and previous effective head. An exact retry may converge, but a
	// different operation cannot create a second receipt.
	bind(3)
	winner := req(3, 1, "activate-three")
	sqlstate(activator.Activate(ctx, tenant, winner), "23514")
	ack(3)
	func() {
		tx, err := actDB.BeginTx(ctx, nil)
		if err != nil { t.Fatal(err) }
		defer tx.Rollback()
		var holder, waiter int
		if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&holder); err != nil { t.Fatal(err) }
		var g int64
		if err := tx.QueryRowContext(ctx, "SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5,$6,$7)", tenant, winner.Generation, winner.OperationID, winner.ExpectedEffectiveGeneration, winner.SnapshotVersion, winner.RuntimeVersion, pq.Array(winner.WorkerIDs)).Scan(&g); err != nil || g != 3 {
			t.Fatalf("tentative winner %d: %v", g, err)
		}
		contenderDB := open("ADTECH_RUNTIME_ACTIVATOR_DSN")
		conn, err := contenderDB.Conn(ctx)
		if err != nil { t.Fatal(err) }
		defer func() { tx.Rollback(); conn.Close() }()
		if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&waiter); err != nil { t.Fatal(err) }
		done := make(chan error, 1)
		go func() {
			var result int64
			err := conn.QueryRowContext(ctx, "SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5,$6,$7)", tenant, int64(3), "competing-operation", int64(1), s.Version(), m.Version(), pq.Array(winner.WorkerIDs)).Scan(&result)
			done <- err
		}()
		waitForBlock(holder, waiter, done)
		effective(rr, 1, "activate-one")
		count(3, 0)
		if err := tx.Commit(); err != nil { t.Fatal(err) }
		sqlstate(<-done, "40001")
	}()
	if err := activator.Activate(ctx, tenant, winner); err != nil {
		t.Fatalf("exact current retry: %v", err)
	}
	fresh, _ := NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	effective(fresh, 3, "activate-three")
	count(1, 1)
	count(2, 0)
	count(3, 1)
	// Exact operation retry must also serialize while the original receipt
	// is still uncommitted, rather than merely converge after the fact.
	if g,err:=pub.Request(ctx,"desired-four",3,s);err!=nil||g!=4{t.Fatalf("fourth publication %d: %v",g,err)}
	bind(4)
	ack(4)
	four:=req(4,3,"activate-four")
	func(){
		tx,err:=actDB.BeginTx(ctx,nil)
		if err!=nil{t.Fatal(err)}
		defer tx.Rollback()
		var holder,waiter int
		if err:=tx.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&holder);err!=nil{t.Fatal(err)}
		const query="SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5,$6,$7)"
		args:=[]any{tenant,four.Generation,four.OperationID,four.ExpectedEffectiveGeneration,four.SnapshotVersion,four.RuntimeVersion,pq.Array(four.WorkerIDs)}
		var g int64
		if err:=tx.QueryRowContext(ctx,query,args...).Scan(&g);err!=nil||g!=4{t.Fatalf("tentative exact activation %d: %v",g,err)}
		retryDB:=open("ADTECH_RUNTIME_ACTIVATOR_DSN")
		conn,err:=retryDB.Conn(ctx)
		if err!=nil{t.Fatal(err)}
		defer func(){tx.Rollback();conn.Close()}()
		if err:=conn.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&waiter);err!=nil{t.Fatal(err)}
		if holder==waiter{t.Fatal("expected independent activator sessions")}
		done:=make(chan error,1)
		go func(){
			var g int64
			err:=conn.QueryRowContext(ctx,query,args...).Scan(&g)
			if err==nil&&g!=4{err=errors.New("unexpected exact retry generation")}
			done<-err
		}()
		waitForBlock(holder,waiter,done)
		effective(fresh,3,"activate-three")
		count(4,0)
		if err:=tx.Commit();err!=nil{t.Fatal(err)}
		select{case err:=<-done:if err!=nil{t.Fatal(err)};case <-ctx.Done():t.Fatal(ctx.Err())}
	}()
	effective(fresh,4,"activate-four")
	count(4,1)
	var originalTime,retryTime time.Time
	const receiptQuery="SELECT activated_at FROM adtech_config.runtime_activation WHERE tenant_id=$1 AND generation=4"
	if err:=admin.QueryRowContext(ctx,receiptQuery,tenant).Scan(&originalTime);err!=nil||originalTime.IsZero(){t.Fatalf("activation timestamp %v: %v",originalTime,err)}
	if err:=activator.Activate(ctx,tenant,four);err!=nil{t.Fatal(err)}
	if err:=admin.QueryRowContext(ctx,receiptQuery,tenant).Scan(&retryTime);err!=nil||!retryTime.Equal(originalTime){t.Fatalf("exact retry changed receipt timestamp %v %v: %v",originalTime,retryTime,err)}
	count(4,1)
	t.Log("PASS: activation-first publisher wait on commit/rollback, isolated tenant, same-digest ACK fencing, competing activation CAS, concurrent exact retry, stable receipt timestamp and effective readback")
}
