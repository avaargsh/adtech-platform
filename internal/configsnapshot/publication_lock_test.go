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

// This test uses actual restricted publisher sessions and an independent
// observer. A contender must be observed waiting on the exact blocker PID
// before we release it; merely starting two goroutines is not evidence.
func TestPostgresPublicationObservedLock(t *testing.T) {
 wd, rd, pd, ad := os.Getenv("ADTECH_CONFIG_WRITER_DSN"), os.Getenv("ADTECH_CONFIG_READER_DSN"), os.Getenv("ADTECH_CONFIG_PUBLISHER_DSN"), os.Getenv("ADTECH_CONFIG_ADMIN_DSN")
 if wd == "" && rd == "" && pd == "" && ad == "" { t.Skip("disposable configuration database required") }
 // The existing registry-only invocation includes admin but no publisher.
 if pd == "" && wd != "" && rd != "" && ad != "" { t.Fatal("publisher DSN required for publication lock gate") }
 if wd == "" || rd == "" || pd == "" || ad == "" { t.Fatal("all four DSNs required") }
 ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
 defer cancel()
 open := func(dsn string) *sql.DB {
  t.Helper()
  db, err := sql.Open("postgres", dsn)
  if err != nil { t.Fatal(err) }
  t.Cleanup(func(){ db.Close() })
  if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
  return db
 }
 wdb, rdb, pdb, admin := open(wd), open(rd), open(pd), open(ad)
 w, err := NewRegistryWriter(wdb); if err != nil { t.Fatal(err) }
 reader, err := NewRegistryReader(rdb); if err != nil { t.Fatal(err) }
 pub, err := NewPublisher(pdb); if err != nil { t.Fatal(err) }
 compile := func(tenant string, fee int) *Snapshot {
  t.Helper()
  d := fixture(); d.TenantID = tenant; d.Routes[0].FeeBPS = fee
  s, err := Compile(d); if err != nil { t.Fatal(err) }
  if err := w.Put(ctx, s); err != nil { t.Fatal(err) }
  return s
 }
 a := compile("pub-lock-proof", 1500)
 b := compile("pub-lock-proof", 1501)
 c := compile("pub-lock-proof", 1502)
 other := compile("pub-lock-independent", 1500)
 if g, err := pub.Request(ctx, "seed", 0, a); err != nil || g != 1 { t.Fatalf("seed: %d %v", g, err) }
 assertDesired := func(tenant string, want int64, s *Snapshot) {
  t.Helper()
  g, got, found, err := reader.Desired(ctx, tenant)
  if err != nil || !found || g != want || got == nil || got.Version() != s.Version() {
   t.Fatalf("desired %s: generation=%d found=%t err=%v", tenant, g, found, err)
  }
 }
 type result struct { g int64; err error }
 const request = "SELECT adtech_config.request_publication($1,$2,$3,$4)"
 // One transaction obtains a new generation but has not committed it.
 // The other session attempts a different operation at the same fence.
 race := func(expected int64, heldOp, waitingOp string, held, waiting *Snapshot, commit bool) {
  t.Helper()
  blocker, err := pdb.Conn(ctx); if err != nil { t.Fatal(err) }; defer blocker.Close()
  contender, err := pdb.Conn(ctx); if err != nil { t.Fatal(err) }; defer contender.Close()
  var blockerPID, contenderPID int
  if err := blocker.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&blockerPID); err != nil { t.Fatal(err) }
  if err := contender.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&contenderPID); err != nil { t.Fatal(err) }
  if blockerPID == contenderPID { t.Fatal("expected two independent sessions") }
  tx, err := blocker.BeginTx(ctx, &sql.TxOptions{Isolation:sql.LevelReadCommitted})
  if err != nil { t.Fatal(err) }; defer tx.Rollback()
  var g int64
  if err := tx.QueryRowContext(ctx, request, held.TenantID(), heldOp, expected, held.Version()).Scan(&g); err != nil || g != expected+1 { t.Fatalf("held request: %d %v", g, err) }
  // Cancel before closing the connection on failure to avoid a blocked
  // goroutine or dangling transaction. The channel is buffered.
  waitCtx, stop := context.WithCancel(ctx)
  done := make(chan result,1)
  go func(){
   var out result
   out.err = contender.QueryRowContext(waitCtx, request, waiting.TenantID(), waitingOp, expected, waiting.Version()).Scan(&out.g)
   done <- out
  }()
  defer stop()
  observed := false
  deadline := time.Now().Add(5*time.Second)
  for time.Now().Before(deadline) {
   select {
   case out := <-done: t.Fatalf("contender completed before observed lock: %d %v",out.g,out.err)
   default:
   }
   if err := admin.QueryRowContext(ctx, "SELECT $1::integer = ANY(pg_blocking_pids($2::integer))", blockerPID, contenderPID).Scan(&observed); err != nil { t.Fatal(err) }
   if observed { break }
   select { case <-ctx.Done(): t.Fatal(ctx.Err()); case <-time.After(20*time.Millisecond): }
  }
  if !observed { t.Fatal("no observed publication lock overlap") }
  if expected == 1 { assertDesired(held.TenantID(),1,a) } else { assertDesired(held.TenantID(),2,b) }
  if commit {
   // A different tenant must progress while the exact same-tenant lock is held.
   independentCtx, cancelIndependent := context.WithTimeout(ctx,3*time.Second)
   g, err := pub.Request(independentCtx,"independent",0,other)
   cancelIndependent()
   if err != nil || g != 1 { t.Fatalf("independent tenant blocked: %d %v",g,err) }
   assertDesired(other.TenantID(),1,other)
   if err := tx.Commit(); err != nil { t.Fatal(err) }
  } else if err := tx.Rollback(); err != nil { t.Fatal(err) }
  select {
  case out := <-done:
   if commit {
    var pe *pq.Error
    if !errors.As(out.err,&pe) || pe.Code != "40001" { t.Fatalf("stale contender: %d %v",out.g,out.err) }
   } else if out.err != nil || out.g != expected+1 { t.Fatalf("rollback successor: %d %v",out.g,out.err) }
  case <-ctx.Done(): t.Fatal(ctx.Err())
  }
 }
 race(1,"commit-winner","commit-loser",b,c,true)
 assertDesired(a.TenantID(),2,b)
 race(2,"rolled-back","rollback-successor",a,c,false)
 assertDesired(a.TenantID(),3,c)
 if g,err := pub.Request(ctx,"commit-winner",1,b); err != nil || g != 2 { t.Fatalf("historical replay: %d %v",g,err) }
 if g,err := pub.Request(ctx,"rollback-successor",2,c); err != nil || g != 3 { t.Fatalf("successor replay: %d %v",g,err) }
 var count, absent int
 if err := admin.QueryRowContext(ctx,"SELECT count(*),count(*) FILTER (WHERE operation_id IN ('commit-loser','rolled-back')) FROM adtech_config.publication_intent WHERE tenant_id=$1",a.TenantID()).Scan(&count,&absent); err != nil || count != 3 || absent != 0 { t.Fatalf("journal state: %d %d %v",count,absent,err) }
 assertDesired(a.TenantID(),3,c)
 t.Log("PASS: observed publication lock overlap, committed visibility, independent tenant, stale rejection, rollback successor and exact historical replay")
}
