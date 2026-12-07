package decision

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
	"github.com/lib/pq"
)

func TestFirstAttemptAuditValidation(t *testing.T) {
	if r, err := NewFirstAttemptAuditReader(nil); r != nil || err == nil {
		t.Fatal("nil database accepted")
	}
	db, err := sql.Open("postgres", "host=127.0.0.1 port=1 sslmode=disable")
	if err != nil { t.Fatal(err) }
	defer db.Close()
	reader, err := NewFirstAttemptAuditReader(db)
	if err != nil { t.Fatal(err) }
	for _, q := range []FirstAttemptAuditQuery{
		{}, {TenantID:"tenant", Limit:0}, {TenantID:"tenant", Limit:201},
		{TenantID:" tenant", Limit:1}, {TenantID:"a\x00b", Limit:1},
		{TenantID:"tenant", Limit:1, State:"RETRY_ALLOWED"},
		{TenantID:"tenant", Limit:1, After:&FirstAttemptAuditKey{AuctionID:"a"}},
	} {
		if q.valid(){t.Fatalf("invalid query validated: %+v",q)}
		p, err := reader.List(context.Background(), q)
		if err == nil || len(p.Entries)!=0 || !p.ObservedAt.IsZero() { t.Fatalf("invalid request accepted: %+v %v",p,err) }
	}
	ctx,cancel:=context.WithCancel(context.Background())
	cancel()
	p,err:=reader.List(ctx,FirstAttemptAuditQuery{TenantID:"tenant",Limit:1})
	if !errors.Is(err,context.Canceled)||len(p.Entries)!=0||!p.ObservedAt.IsZero(){t.Fatalf("canceled read %v %v",p,err)}
}

func TestPostgresFirstAttemptAudit(t *testing.T){
	if os.Getenv("ADTECH_FIRST_ATTEMPT_AUDIT_TEST")!="1"{t.Skip("explicit disposable schema18 source audit required")}
	// The gate runs after the actual source and converged router fixtures.
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
	defer cancel()
	open:=func(key string)*sql.DB{
		t.Helper()
		dsn:=os.Getenv(key);if dsn==""{t.Fatalf("missing %s",key)}
		db,err:=sql.Open("postgres",dsn);if err!=nil{t.Fatal(err)}
		t.Cleanup(func(){db.Close()})
		if err:=db.PingContext(ctx);err!=nil{t.Fatal(err)}
		return db
	}
	admin,db,trader:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN"),open("ADTECH_FIRST_ATTEMPT_AUDIT_DSN"),open("ADTECH_SOURCE_FENCED_TRADER_DSN")
	audit,err:=NewFirstAttemptAuditReader(db);if err!=nil{t.Fatal(err)}
	const tenant="source-auction-admission-go"
	observerDB:=open("ADTECH_ADMISSION_OBSERVER_DSN")
	observer,err:=NewAdmissionObserver(ctx,observerDB,tenant)
	if err!=nil{t.Fatal(err)}
	narrowAudit,err:=NewFirstAttemptAuditReader(observerDB);if err!=nil{t.Fatal(err)}
	if p,err:=narrowAudit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant,Limit:1});err==nil||!p.ObservedAt.IsZero()||len(p.Entries)!=0{t.Fatal("observer granted broad audit")}
	if _,err:=NewAdmissionObserver(ctx,db,tenant);err==nil{t.Fatal("auditor accepted as narrow observer")}
	observe:=func(id,impression string,want AdmissionState){
		t.Helper()
		r,err:=observer.Lookup(ctx,id,impression,auction.Request{Currency:"USD",Floor:1})
		if err!=nil||r.State!=want{t.Fatalf("exact observation %+v %v want %s",r,err,want)}
	}
	q:=FirstAttemptAuditQuery{TenantID:tenant,Limit:2}
	want:=[]struct{id string;state FirstAttemptAuditState;generation int64}{
		{"claim-race",FirstAttemptCommittedNoFill,1},
		{"cutover-commit",FirstAttemptUnresolved,2},
		{"cutover-rollback",FirstAttemptCommittedNoFill,2},
		{"fresh",FirstAttemptCommittedWinner,2},
		{"same",FirstAttemptCommittedWinner,1},
		{"stale",FirstAttemptUnresolved,1},
	}
	pos:=0
	for i:=0;i<3;i++{
		p,err:=audit.List(ctx,q)
		if err!=nil||p.TenantID!=tenant||p.ObservedAt.IsZero()||len(p.Entries)!=2{t.Fatalf("invalid page %+v %v",p,err)}
		for _,e:=range p.Entries{
			if e.Key!=(FirstAttemptAuditKey{want[pos].id,"i"})||e.State!=want[pos].state||e.ClaimGeneration!=want[pos].generation||e.SourceGeneration!=3{t.Fatalf("wrong row %+v want %+v",e,want[pos])}
			pos++
		}
		if i<2{if p.Next==nil||*p.Next!=p.Entries[1].Key{t.Fatal("missing cursor")};q.After=p.Next}else if p.Next!=nil{t.Fatal("unexpected final cursor")}
	}
	filtered,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant,Limit:2,State:FirstAttemptUnresolved})
	if err!=nil||filtered.State!=FirstAttemptUnresolved||len(filtered.Entries)!=2||filtered.Next!=nil||filtered.Entries[0].Key.AuctionID!="cutover-commit"||filtered.Entries[1].Key.AuctionID!="stale"{t.Fatalf("wrong unresolved observations %+v %v",filtered,err)}
	other,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:"converged-auction-admission-go",Limit:100})
	if err!=nil||len(other.Entries)!=2||other.Entries[0].Key.AuctionID!="first"||other.Entries[1].Key.AuctionID!="second"||other.Entries[0].State!=FirstAttemptCommittedWinner||other.Entries[1].State!=FirstAttemptCommittedWinner{t.Fatalf("cross-tenant observation %+v %v",other,err)}
	empty,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:"source-unfenced-go",Limit:1})
	if err!=nil||empty.ObservedAt.IsZero()||empty.Entries==nil||len(empty.Entries)!=0||empty.Next!=nil{t.Fatalf("unclaimed decision must not become claim %+v %v",empty,err)}

	// Create five NEW disposable claims through the actual restricted
	// source generation 3 capability. Existing claims remain immutable.
	var version string
	if err:=admin.QueryRowContext(ctx,"SELECT runtime_version FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1 AND generation=3",tenant).Scan(&version);err!=nil{t.Fatal(err)}
	token:=strings.Repeat("a",64)
	for _,k:=range []FirstAttemptAuditKey{{"audit-key","1"},{"audit-key","2"},{"audit-identity","i"},{"audit-runtime","i"},{"audit-unsupported","i"}}{
		var ok bool
		if err:=trader.QueryRowContext(ctx,"SELECT adtech_budget.claim_first_auction($1,$2,$3,'USD',1,$4,3,'worker-b',$5)",tenant,k.AuctionID,k.ImpressionID,version,token).Scan(&ok);err!=nil||!ok{t.Fatalf("fixture claim %+v %v %v",k,ok,err)}
	}
	// Deliberately inject three inconsistent canonical rows as disposable
	// admin-only negative evidence. The normal restricted writer rejects them.
	wrongVersion:="runtime-sha256:"+strings.Repeat("f",64)
	if wrongVersion==version{wrongVersion="runtime-sha256:"+strings.Repeat("e",64)}
	for _,x:=range []struct{id,currency,version string;floor int64}{
		{"audit-identity","EUR",version,2},
		{"audit-runtime","USD",wrongVersion,1},
		{"audit-unsupported","USD","cfg-legacy",1},
	}{
		if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.auction_decision(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version) VALUES($1,$2,'i',$3,$4,$5)",tenant,x.id,x.currency,x.floor,x.version);err!=nil{t.Fatal(err)}
	}
	q=FirstAttemptAuditQuery{TenantID:tenant,Limit:100}
	stateOf:=func(k FirstAttemptAuditKey,want FirstAttemptAuditState){
		t.Helper()
		p,err:=audit.List(ctx,q)
		if err!=nil||len(p.Entries)!=11||p.Next!=nil{t.Fatalf("snapshot coverage %+v %v",p,err)}
		for _,e:=range p.Entries{if e.Key==k{if e.State!=want||e.SourceGeneration!=3{t.Fatalf("wrong state %+v want %s",e,want)};return}}
		t.Fatalf("missing key %+v",k)
	}
	stateOf(FirstAttemptAuditKey{"audit-identity","i"},FirstAttemptIdentityConflict)
	stateOf(FirstAttemptAuditKey{"audit-runtime","i"},FirstAttemptIdentityConflict)
	stateOf(FirstAttemptAuditKey{"audit-unsupported","i"},FirstAttemptUnsupportedRuntime)
	for _,x:=range []struct{id,code string}{
		{"audit-identity","23505"},{"audit-runtime","23514"},{"audit-unsupported","23514"},
	}{
		got,err:=observer.Lookup(ctx,x.id,"i",auction.Request{Currency:"USD",Floor:1})
		var e *pq.Error
		if got.State!=""||!errors.As(err,&e)||string(e.Code)!=x.code{t.Fatalf("inconsistent evidence classified: %+v %v",got,err)}
	}
	// Hold the normal restricted commit transaction open while the
	// independent read-only auditor observes a consistent prior snapshot.
	tx,err:=trader.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted});if err!=nil{t.Fatal(err)}
	defer tx.Rollback()
	var n int
	if err:=tx.QueryRowContext(ctx,"SELECT count(*) FROM adtech_budget.record_claimed_auction($1,'audit-key','1','USD',1,$2,3,'worker-b',$3,NULL,NULL,NULL,NULL,NULL)",tenant,version,token).Scan(&n);err!=nil||n!=1{t.Fatalf("tentative canonical row %d %v",n,err)}
	stateOf(FirstAttemptAuditKey{"audit-key","1"},FirstAttemptUnresolved)
	observe("audit-key","1",AdmissionUnresolvedCurrent)
	if err:=tx.Commit();err!=nil{t.Fatal(err)}
	stateOf(FirstAttemptAuditKey{"audit-key","1"},FirstAttemptCommittedNoFill)
	stateOf(FirstAttemptAuditKey{"audit-key","2"},FirstAttemptUnresolved)
	observe("audit-key","1",AdmissionCommittedNoFill)
	observe("audit-key","2",AdmissionUnresolvedCurrent)
	observe("stale","i",AdmissionUnresolvedStale)
	var cutoff time.Time
	if err:=admin.QueryRowContext(ctx,"SELECT clock_timestamp()").Scan(&cutoff);err!=nil{t.Fatal(err)}
	unresolved,err:=observer.OldestUnresolved(ctx,cutoff,100)
	if err!=nil||len(unresolved)!=3{t.Fatalf("narrow backlog %+v %v",unresolved,err)}
	// Stable compound key cursor must not skip another impression of the
	// same auction or include the cursor row itself.
	cursor:=FirstAttemptAuditKey{"audit-identity","i"}
	page,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant,Limit:1,After:&cursor})
	if err!=nil||len(page.Entries)!=1||page.Entries[0].Key!=(FirstAttemptAuditKey{"audit-key","1"})||page.Next==nil{t.Fatalf("compound cursor first %+v %v",page,err)}
	page,err=audit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant,Limit:1,After:page.Next})
	if err!=nil||len(page.Entries)!=1||page.Entries[0].Key!=(FirstAttemptAuditKey{"audit-key","2"})||page.Next==nil{t.Fatalf("compound cursor second %+v %v",page,err)}

	denied:=func(query string,args ...any){
		t.Helper()
		_,err:=db.ExecContext(ctx,query,args...)
		var pqErr *pq.Error
		if !errors.As(err,&pqErr)||string(pqErr.Code)!="42501"{t.Fatalf("expected permission denial: %v",err)}
	}
	denied("DELETE FROM adtech_budget.auction_admission_claim")
	denied("UPDATE adtech_budget.auction_admission_claim SET floor_micro_cpm=2")
	denied("SELECT adtech_budget.claim_first_auction($1,'unauthorized','i','USD',1,$2,3,'worker-b',$3)",tenant,version,token)
	denied("SELECT adtech_budget.record_auction_decision($1,'unauthorized','i','USD',1,$2,NULL,NULL,NULL,NULL,NULL)",tenant,version)
	mixed:=open("ADTECH_FIRST_ATTEMPT_MIXED_AUDIT_DSN")
	for _,wrong:=range []*sql.DB{admin,trader,mixed}{
		r,err:=NewFirstAttemptAuditReader(wrong);if err!=nil{t.Fatal(err)}
		if p,err:=r.List(ctx,q);err==nil||!p.ObservedAt.IsZero()||len(p.Entries)!=0{t.Fatalf("wrong audit role accepted %+v %v",p,err)}
	}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	if p,err:=audit.List(ctx,q);err==nil||!p.ObservedAt.IsZero()||len(p.Entries)!=0{t.Fatalf("closed DB returned report %+v %v",p,err)}
	var claims,decisions,grants,reserved,consumed,journal,drift int64
	if err:=admin.QueryRowContext(ctx,`SELECT
	 (SELECT count(*) FROM adtech_budget.auction_admission_claim WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
	 reserved_nano,consumed_nano,(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.reconciliation_violations)
	 FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&claims,&decisions,&grants,&reserved,&consumed,&journal,&drift);err!=nil||claims!=11||decisions!=9||grants!=2||reserved!=202||consumed!=0||journal!=0||drift!=0{t.Fatalf("audit changed authorities %d %d %d %d %d %d %d %v",claims,decisions,grants,reserved,consumed,journal,drift,err)}
	t.Log("PASS: actual source and worker fixtures across schema17 -> 18, five states, stale unresolved generations, compound pagination, committed MVCC transition, role denial and unchanged financial outcome")
}
