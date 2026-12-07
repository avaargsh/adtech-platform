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

// Independent control DB acceptance: prove ACK-first serialization without
// waiting for source database tests. Confirmation is a trusted fixture
// assertion; the separate demo gate proves actual source/handler behavior.
func TestPostgresRuntimeACKPublicationWait(t *testing.T) {
	if os.Getenv("ADTECH_ACK_PUBLICATION_WAIT_TEST") != "1" {
		t.Skip("disposable control database required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" { t.Fatalf("missing %s", key) }
		db, err := sql.Open("postgres", dsn)
		if err != nil { t.Fatal(err) }
		t.Cleanup(func(){ db.Close() })
		if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
		return db
	}
	writer, _ := NewRegistryWriter(open("ADTECH_CONFIG_WRITER_DSN"))
	rw, _ := NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	rr, _ := NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	pubDB := open("ADTECH_CONFIG_PUBLISHER_DSN")
	pub, _ := NewPublisher(pubDB)
	controller, admin := open("ADTECH_CONFIG_CONTROLLER_DSN"), open("ADTECH_CONFIG_ADMIN_DSN")
	ackDB := open("ADTECH_RUNTIME_ACK_DSN")
	acker, _ := NewRuntimePreparationAcker(ackDB)
	seed, draft := runtimeFixture(t)
	const tenant = "ack-first-fence"
	s, err := Compile(Draft{TenantID:tenant, Routes:seed.Routes()})
	if err != nil { t.Fatal(err) }
	m, err := CompileRuntime(s,draft)
	if err != nil { t.Fatal(err) }
	if err := writer.Put(ctx,s); err != nil { t.Fatal(err) }
	if err := rw.Put(ctx,m,s); err != nil { t.Fatal(err) }
	other, err := Compile(Draft{TenantID:"ack-first-unrelated", Routes:seed.Routes()})
	if err != nil { t.Fatal(err) }
	if err := writer.Put(ctx,other); err != nil { t.Fatal(err) }
	if g,err := pub.Request(ctx,"first",0,s); err!=nil || g!=1 { t.Fatalf("initial publication %d %v",g,err) }
	absent := func(worker string) {
		t.Helper()
		a,found,err := rr.CurrentPreparationACK(ctx,tenant,worker)
		if err!=nil || found || a!=(RuntimePreparationACK{}) { t.Fatalf("unexpected current ACK %+v %v %v",a,found,err) }
	}
	count := func(g int64,want int) {
		t.Helper()
		var n int
		if err := admin.QueryRowContext(ctx,"SELECT count(*) FROM adtech_config.runtime_preparation_ack WHERE tenant_id=$1 AND generation=$2",tenant,g).Scan(&n); err!=nil || n!=want {
			t.Fatalf("ACK history generation %d count %d want %d: %v",g,n,want,err)
		}
	}
	for _,tc := range []struct{ generation int64; worker,operation string; commit bool }{
		{1,"ack-committed-worker","second",true},
		{2,"ack-aborted-worker","third",false},
	} {
		func(){
			for _,q := range []string{
				"SELECT adtech_config.bind_registered_projection($1,$2,$3,$4)",
				"SELECT adtech_config.confirm_projection($1,$2,$3,$4,1)",
			} {
				if _,err := controller.ExecContext(ctx,q,tenant,tc.generation,s.Version(),m.Version()); err!=nil { t.Fatal(err) }
			}
			tx,err := ackDB.BeginTx(ctx,nil)
			if err!=nil { t.Fatal(err) }
			defer tx.Rollback()
			var holder,waiter int
			if err := tx.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&holder); err!=nil { t.Fatal(err) }
			var receipt int64
			if err := tx.QueryRowContext(ctx,"SELECT adtech_config.record_runtime_preparation_ack($1,$2,$3,$4,$5)",tenant,tc.generation,tc.worker,s.Version(),m.Version()).Scan(&receipt); err!=nil || receipt!=tc.generation { t.Fatalf("tentative ACK %d %v",receipt,err) }
			conn,err := pubDB.Conn(ctx)
			if err!=nil { t.Fatal(err) }
			defer func(){ tx.Rollback(); conn.Close() }()
			if err := conn.QueryRowContext(ctx,"SELECT pg_backend_pid()").Scan(&waiter); err!=nil { t.Fatal(err) }
			done := make(chan error,1)
			go func(){
				var g int64
				err:=conn.QueryRowContext(ctx,"SELECT adtech_config.request_publication($1,$2,$3,$4)",tenant,tc.operation,tc.generation,s.Version()).Scan(&g)
				if err==nil && g!=tc.generation+1 { err=errors.New("unexpected successor generation") }
				done<-err
			}()
			deadline:=time.Now().Add(5*time.Second)
			for {
				var blocked bool
				if err := admin.QueryRowContext(ctx,"SELECT $1::int=ANY(pg_blocking_pids($2::int))",holder,waiter).Scan(&blocked); err!=nil { t.Fatal(err) }
				if blocked { break }
				select { case err:=<-done: t.Fatalf("publication escaped ACK lock: %v",err); default: }
				if time.Now().After(deadline) { t.Fatal("no observed publisher wait on ACK transaction") }
				time.Sleep(10*time.Millisecond)
			}
			absent(tc.worker)
			count(tc.generation,0)
			// A different tenant can advance while the targeted head is locked.
			if tc.generation==1 {
				independentCtx,stop:=context.WithTimeout(ctx,2*time.Second)
				defer stop()
				if g,err := pub.Request(independentCtx,"independent",0,other); err!=nil || g!=1 { t.Fatalf("unrelated tenant blocked %d %v",g,err) }
			}
			if tc.commit { err=tx.Commit() } else { err=tx.Rollback() }
			if err!=nil { t.Fatal(err) }
			if err:=<-done; err!=nil { t.Fatal(err) }
			if tc.commit { count(tc.generation,1) } else { count(tc.generation,0) }
			absent(tc.worker)
			var pgErr *pq.Error
			err=acker.Record(ctx,tenant,tc.generation,tc.worker,s.Version(),m.Version())
			if !errors.As(err,&pgErr) || string(pgErr.Code)!="40001" { t.Fatalf("old ACK retry not stale: %v",err) }
		}()
	}
	fresh,_:=NewRegistryReader(open("ADTECH_CONFIG_READER_DSN"))
	g,p,found,err:=fresh.Desired(ctx,tenant)
	if err!=nil || !found || g!=3 || p.Version()!=s.Version() { t.Fatalf("successor read %d %v %v",g,found,err) }
	count(1,1);count(2,0);count(3,0)
	// worker_id is an opaque per-incarnation identity, not a stable node name.
	// A new process must not inherit the old process's current receipt.
	for _,q:=range []string{
		"SELECT adtech_config.bind_registered_projection($1,$2,$3,$4)",
		"SELECT adtech_config.confirm_projection($1,$2,$3,$4,1)",
	}{
		if _,err:=controller.ExecContext(ctx,q,tenant,3,s.Version(),m.Version());err!=nil{t.Fatal(err)}
	}
	const oldWorker="worker-a.boot-1"
	const newWorker="worker-a.boot-2"
	if err:=acker.Record(ctx,tenant,3,oldWorker,s.Version(),m.Version());err!=nil{t.Fatal(err)}
	absent(newWorker)
	receiptTime:=func(worker string)time.Time{
		t.Helper()
		var at time.Time
		if err:=admin.QueryRowContext(ctx,"SELECT acknowledged_at FROM adtech_config.runtime_preparation_ack WHERE tenant_id=$1 AND generation=3 AND worker_id=$2",tenant,worker).Scan(&at);err!=nil||at.IsZero(){t.Fatalf("receipt timestamp %v %v",at,err)}
		return at
	}
	firstTime:=receiptTime(oldWorker)
	if err:=acker.Record(ctx,tenant,3,oldWorker,s.Version(),m.Version());err!=nil{t.Fatal(err)}
	if !receiptTime(oldWorker).Equal(firstTime){t.Fatal("exact retry changed original receipt timestamp")}
	count(3,1)
	if err:=acker.Record(ctx,tenant,3,newWorker,s.Version(),m.Version());err!=nil{t.Fatal(err)}
	for _,worker:=range []string{oldWorker,newWorker}{
		a,found,err:=rr.CurrentPreparationACK(ctx,tenant,worker)
		if err!=nil||!found||a.Generation!=3||a.WorkerID!=worker||a.SnapshotVersion!=s.Version()||a.RuntimeVersion!=m.Version(){t.Fatalf("instance receipt %+v %v %v",a,found,err)}
	}
	count(3,2)
	if g,err:=pub.Request(ctx,"fourth",3,s);err!=nil||g!=4{t.Fatalf("successor %d %v",g,err)}
	absent(oldWorker);absent(newWorker)
	count(3,2);count(4,0)
	t.Log("PASS: actual publisher waits for ACK commit/rollback, uncommitted ACK invisible, stale retry refused, independent tenant progresses, same-digest successor observed")
}
