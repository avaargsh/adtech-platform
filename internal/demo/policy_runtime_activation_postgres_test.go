package demo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/lib/pq"
)

func TestPostgresRuntimeActivation(t *testing.T) {
	if os.Getenv("ADTECH_RUNTIME_ACTIVATION_TEST") != "1" {
		t.Skip("explicit disposable runtime activation integration required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" { t.Fatalf("missing %s", key) }
		db, err := sql.Open("postgres", dsn)
		if err != nil { t.Fatal(err) }
		t.Cleanup(func() { db.Close() })
		if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
		return db
	}
	writerDB, readerDB := open("ADTECH_PROJECTION_WRITER_DSN"), open("ADTECH_PROJECTION_READER_DSN")
	publisherDB, controllerDB, admin := open("ADTECH_PROJECTION_PUBLISHER_DSN"), open("ADTECH_PROJECTION_CONTROLLER_DSN"), open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN")
	runtimeWriterDB, runtimeReaderDB := open("ADTECH_RUNTIME_WRITER_DSN"), open("ADTECH_RUNTIME_READER_DSN")
	ackDB, activationDB := open("ADTECH_RUNTIME_ACK_DSN"), open("ADTECH_RUNTIME_ACTIVATION_DSN")
	writer, _ := configsnapshot.NewRegistryWriter(writerDB)
	reader, _ := configsnapshot.NewRegistryReader(readerDB)
	publisher, _ := configsnapshot.NewPublisher(publisherDB)
	rw, _ := configsnapshot.NewRuntimeRegistryWriter(runtimeWriterDB)
	rr, _ := configsnapshot.NewRuntimeRegistryReader(runtimeReaderDB)
	installer, _ := configsnapshot.NewPolicyInstaller(open("ADTECH_POLICY_INSTALLER_DSN"))
	verifier, _ := configsnapshot.NewPolicyVerifier(open("ADTECH_POLICY_VERIFIER_DSN"))
	reconciler, err := configsnapshot.NewProjectionReconciler(controllerDB, reader, installer, verifier)
	if err != nil { t.Fatal(err) }
	acker, err := configsnapshot.NewRuntimePreparationAcker(ackDB)
	if err != nil { t.Fatal(err) }
	activator, err := configsnapshot.NewRuntimeActivator(activationDB)
	if err != nil { t.Fatal(err) }
	trader, delivery, billing := open("ADTECH_POLICY_GATEWAY_TRADER_DSN"), open("ADTECH_POLICY_DELIVERY_DSN"), open("ADTECH_POLICY_BILLING_DSN")
	source := open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	publisherDB.SetMaxOpenConns(1)
	activationDB.SetMaxOpenConns(1)

	const tenant = "runtime-activation-go"
	s, draft := policyManifestFixture(t, tenant, "http://127.0.0.1:8080/bid")
	m, err := configsnapshot.CompileRuntime(s, draft)
	if err != nil { t.Fatal(err) }
	if err := writer.Put(ctx, s); err != nil { t.Fatal(err) }
	if err := rw.Put(ctx, m, s); err != nil { t.Fatal(err) }
	if _, err := source.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign','USD',1000)", tenant); err != nil { t.Fatal(err) }
	resolve := func(_ context.Context, ref CredentialReference) (CredentialMaterial, error) {
		return CredentialMaterial{Reference:ref, Secret:[]byte(strings.Repeat("a",32))}, nil
	}
	code := func(err error, want string) {
		t.Helper()
		var e *pq.Error
		if !errors.As(err, &e) || string(e.Code) != want { t.Fatalf("SQLSTATE want %s: %v", want, err) }
	}
	const statement = "SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5)"
	sqlActivate := func(g int64, worker string) error {
		var stored int64
		err := activationDB.QueryRowContext(ctx, statement, tenant, g, worker, s.Version(), m.Version()).Scan(&stored)
		if err == nil && stored != g { t.Fatalf("unexpected activation %d", stored) }
		return err
	}
	identity := func(g int64, worker string) configsnapshot.RuntimePreparationACK {
		return configsnapshot.RuntimePreparationACK{Generation:g, WorkerID:worker, SnapshotVersion:s.Version(), RuntimeVersion:m.Version()}
	}
	current := func(g int64, worker string) {
		t.Helper()
		got, found, err := rr.CurrentRuntimeActivation(ctx, tenant)
		if err != nil { t.Fatal(err) }
		if g == 0 {
			if found || got != (configsnapshot.RuntimeActivation{}) { t.Fatalf("unexpected active selection %+v", got) }
			return
		}
		want := configsnapshot.RuntimeActivation{Generation:g, WorkerID:worker, SnapshotVersion:s.Version(), RuntimeVersion:m.Version()}
		if !found || got != want { t.Fatalf("selection %+v found=%v want=%+v", got, found, want) }
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := admin.QueryRowContext(ctx, "SELECT count(*) FROM adtech_config.runtime_activation WHERE tenant_id=$1", tenant).Scan(&n); err != nil || n != want { t.Fatalf("activation count %d want %d: %v", n, want, err) }
	}
	stage := func(g int64, workers ...string) {
		t.Helper()
		if err := reconciler.ReconcileRegistered(ctx,tenant,g,s.Version(),m.Version(),rr); err != nil { t.Fatal(err) }
		p, err := PrepareConfirmedPolicyRuntime(ctx,tenant,g,rr,reader,verifier,resolve)
		if err != nil { t.Fatal(err) }
		for _, worker := range workers {
			if h, err := p.BuildAndAcknowledge(ctx,worker,acker,trader,delivery,billing); err != nil || h == nil { t.Fatalf("stage %s: %v",worker,err) }
		}
	}
	if g, err := publisher.Request(ctx,"first",0,s); err != nil || g != 1 { t.Fatalf("publish %d %v",g,err) }
	current(0,"")
	code(sqlActivate(1,"worker-1"),"23514")
	stage(1,"worker-1","worker-2")
	// Preparation of two workers is not an activation of either.
	current(0,"")
	count(0)
	code(sqlActivate(1,"unprepared"),"23514")
	tx, err := activationDB.BeginTx(ctx,nil)
	if err != nil { t.Fatal(err) }
	defer tx.Rollback()
	var tentative int64
	if err := tx.QueryRowContext(ctx,statement,tenant,1,"worker-1",s.Version(),m.Version()).Scan(&tentative); err != nil || tentative != 1 { t.Fatalf("tentative selection %d %v",tentative,err) }
	current(0,"")
	if err := tx.Rollback(); err != nil { t.Fatal(err) }
	current(0,"")
	count(0)
	for i := 0; i < 2; i++ {
		if err := activator.Activate(ctx,rr,tenant,identity(1,"worker-1")); err != nil { t.Fatal(err) }
	}
	current(1,"worker-1")
	count(1)
	code(sqlActivate(1,"worker-2"),"23505")
	code(activator.Activate(ctx,rr,tenant,identity(1,"worker-2")),"23505")
	current(1,"worker-1")

	// Exercise both outcomes of a publication transaction while the exact
	// selected backend is visibly blocked on the same generation lock.
	overlap := func(op string, expected int64, commit bool) {
		t.Helper()
		held, err := publisherDB.BeginTx(ctx,nil)
		if err != nil { t.Fatal(err) }
		defer held.Rollback()
		var publisherPID, activationPID int
		var g int64
		if err := held.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,$2,$3,$4)",tenant,op,expected,s.Version()).Scan(&g); err != nil || g != expected+1 { t.Fatalf("held publication %d %v",g,err) }
		if err := held.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&publisherPID); err != nil { t.Fatal(err) }
		if err := activationDB.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&activationPID); err != nil { t.Fatal(err) }
		done := make(chan error,1)
		go func() {
			var stored int64
			done <- activationDB.QueryRowContext(ctx,statement,tenant,expected,"worker-1",s.Version(),m.Version()).Scan(&stored)
		}()
		deadline := time.Now().Add(5*time.Second)
		for {
			var blocked bool
			if err := admin.QueryRowContext(ctx,"SELECT $1::integer=ANY(pg_blocking_pids($2::integer))",publisherPID,activationPID).Scan(&blocked); err != nil { t.Fatal(err) }
			if blocked { break }
			select { case err := <-done: t.Fatalf("no observed activation overlap: %v",err); default: }
			if time.Now().After(deadline) { t.Fatal("activation did not block on publisher") }
			time.Sleep(20*time.Millisecond)
		}
		current(expected,"worker-1")
		if commit {
			if err := held.Commit(); err != nil { t.Fatal(err) }
			code(<-done,"40001")
			current(0,"")
		} else {
			if err := held.Rollback(); err != nil { t.Fatal(err) }
			if err := <-done; err != nil { t.Fatal(err) }
			current(expected,"worker-1")
		}
	}
	overlap("rollback",1,false)
	overlap("same-digest",1,true)
	count(1)
	code(sqlActivate(1,"worker-1"),"40001")
	code(sqlActivate(2,"worker-1"),"23514")
	stage(2,"worker-1")
	current(0,"")
	if err := activator.Activate(ctx,rr,tenant,identity(2,"worker-1")); err != nil { t.Fatal(err) }
	current(2,"worker-1")
	independent, err := configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	if err != nil { t.Fatal(err) }
	got, found, err := independent.CurrentRuntimeActivation(ctx,tenant)
	if err != nil || !found || got.Generation != 2 || got.WorkerID != "worker-1" || got.SnapshotVersion != s.Version() || got.RuntimeVersion != m.Version() { t.Fatalf("fresh read %+v %v %v",got,found,err) }
	if got,found,err := independent.CurrentRuntimeActivation(ctx,"unrelated-activation"); err != nil || found || got != (configsnapshot.RuntimeActivation{}) { t.Fatalf("tenant separation %+v %v %v",got,found,err) }
	count(2)
	for _, db := range []*sql.DB{writerDB,readerDB,publisherDB,controllerDB,runtimeWriterDB,runtimeReaderDB,ackDB} {
		_,err := db.ExecContext(ctx,statement,tenant,2,"worker-1",s.Version(),m.Version())
		code(err,"42501")
	}
	_,err = activationDB.ExecContext(ctx,"SELECT * FROM adtech_config.runtime_activation")
	code(err,"42501")
	_,err = activationDB.ExecContext(ctx,"SELECT adtech_config.record_runtime_preparation_ack($1,2,'forged',$2,$3)",tenant,s.Version(),m.Version())
	code(err,"42501")
	_,err = activationDB.ExecContext(ctx,"SELECT * FROM adtech_config.read_current_runtime_activation($1)",tenant)
	code(err,"42501")
	_,err = admin.ExecContext(ctx,"DELETE FROM adtech_config.runtime_activation WHERE tenant_id=$1",tenant)
	code(err,"23514")
	count(2)
	// A trusted direct SQL ACK can refer to digest-consistent but noncanonical
	// bytes. Neither the typed activation nor its reader may accept that as
	// a usable selection. This intentionally asserts only control evidence.
	badTenant := "runtime-activation-noncanonical"
	bs, bd := policyManifestFixture(t,badTenant,"http://127.0.0.1:8080/bid")
	bm, err := configsnapshot.CompileRuntime(bs,bd)
	if err != nil { t.Fatal(err) }
	if err := writer.Put(ctx,bs); err != nil { t.Fatal(err) }
	raw := append([]byte(" "),bm.Canonical()...)
	digest := sha256.Sum256(raw)
	badVersion := "runtime-sha256:"+hex.EncodeToString(digest[:])
	if _,err := runtimeWriterDB.ExecContext(ctx,"SELECT adtech_config.put_runtime_manifest($1,$2,$3,$4)",badTenant,badVersion,bs.Version(),raw); err != nil { t.Fatal(err) }
	if g,err := publisher.Request(ctx,"noncanonical-activation",0,bs); err != nil || g != 1 { t.Fatalf("bad publish %d %v",g,err) }
	if _,err := controllerDB.ExecContext(ctx,"SELECT adtech_config.bind_registered_projection($1,1,$2,$3)",badTenant,bs.Version(),badVersion); err != nil { t.Fatal(err) }
	if _,err := controllerDB.ExecContext(ctx,"SELECT adtech_config.confirm_projection($1,1,$2,$3,1)",badTenant,bs.Version(),badVersion); err != nil { t.Fatal(err) }
	if err := acker.Record(ctx,badTenant,1,"worker-1",bs.Version(),badVersion); err != nil { t.Fatal(err) }
	badIdentity := configsnapshot.RuntimePreparationACK{Generation:1,WorkerID:"worker-1",SnapshotVersion:bs.Version(),RuntimeVersion:badVersion}
	if err := activator.Activate(ctx,rr,badTenant,badIdentity); err == nil { t.Fatal("typed activation accepted noncanonical ACK") }
	var badCount int
	if err := admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_activation WHERE tenant_id=$1",badTenant).Scan(&badCount); err != nil || badCount != 0 { t.Fatalf("invalid activation persisted %d %v",badCount,err) }
	if _,err := activationDB.ExecContext(ctx,statement,badTenant,1,"worker-1",bs.Version(),badVersion); err != nil { t.Fatal(err) }
	if a,found,err := rr.CurrentRuntimeActivation(ctx,badTenant); err == nil || found || a != (configsnapshot.RuntimeActivation{}) { t.Fatalf("noncanonical selection became usable %+v %v %v",a,found,err) }
	// Read failures are errors, never interpreted as absence.
	closedDB := open("ADTECH_RUNTIME_READER_DSN")
	closedReader, err := configsnapshot.NewRuntimeRegistryReader(closedDB)
	if err != nil { t.Fatal(err) }
	if err := closedDB.Close(); err != nil { t.Fatal(err) }
	if a,found,err := closedReader.CurrentRuntimeActivation(ctx,tenant); err == nil || found || a != (configsnapshot.RuntimeActivation{}) { t.Fatalf("closed control read %+v %v %v",a,found,err) }
	if err := activator.Activate(ctx,closedReader,tenant,identity(2,"worker-1")); err == nil { t.Fatal("activation ignored failed ACK read") }
	var n int
	if err := source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)",tenant).Scan(&n); err != nil || n != 0 { t.Fatalf("activation changed funds %d %v",n,err) }
	if err := source.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.reconciliation_violations").Scan(&n); err != nil || n != 0 { t.Fatalf("financial drift %d %v",n,err) }
	t.Log("PASS: current exact ACK activation selection, distinct roles, invisible rollback, single worker, observed publisher commit/rollback fence, same-digest supersession, independent read, zero financial drift")
}
