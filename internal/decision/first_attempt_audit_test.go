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
		{TenantID:"tenant", Limit:1, MinAgeSeconds:-1},
		{TenantID:"tenant", Limit:1, State:"RETRY_ALLOWED"},
		{TenantID:"tenant", Limit:1, MinAgeSeconds:315360001},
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

func TestPostgresFirstAttemptAudit(t *testing.T) {
	if os.Getenv("ADTECH_FIRST_ATTEMPT_AUDIT_TEST")!="1"{t.Skip("explicit disposable schema18 source audit required")}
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
	admin,db,claimDB:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN"),open("ADTECH_FIRST_ATTEMPT_AUDIT_DSN"),open("ADTECH_FIRST_ATTEMPT_DSN")
	audit,err:=NewFirstAttemptAuditReader(db);if err!=nil{t.Fatal(err)}
	claimer,err:=NewFirstAttemptClaimer(claimDB);if err!=nil{t.Fatal(err)}
	const tenant="claim-audit-go"
	digest:="runtime-sha256:"+strings.Repeat("a",64)
	// Aged/future timestamps are controlled disposable fixtures, not
	// changes to existing immutable or live rows. No clock sleep needed.
	for _,k:=range []FirstAttemptAuditKey{{"a","1"},{"a","2"},{"b","i"},{"c","i"},{"d","i"},{"e","i"}}{
		if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.auction_first_attempt(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,claimed_at) VALUES($1,$2,$3,'USD',1,clock_timestamp()-interval '2 hours')",tenant,k.AuctionID,k.ImpressionID);err!=nil{t.Fatal(err)}
	}
	for _,x:=range []struct{tenant,auction,impression,expression string}{{tenant,"future","i","+ interval '1 day'"},{tenant+"-other","a","1","- interval '2 hours'"}}{
		// expression is a fixed fixture constant, never external input.
		if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.auction_first_attempt(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,claimed_at) VALUES($1,$2,$3,'USD',1,clock_timestamp() "+x.expression+")",x.tenant,x.auction,x.impression);err!=nil{t.Fatal(err)}
	}
	noFill:=func(id,currency string,floor int64,version string){
		t.Helper()
		if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.auction_decision(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version) VALUES($1,$2,'i',$3,$4,$5)",tenant,id,currency,floor,version);err!=nil{t.Fatal(err)}
	}
	noFill("b","USD",1,digest)
	noFill("d","EUR",2,digest)
	noFill("e","USD",1,"cfg-legacy")
	noFill("unclaimed","USD",1,digest)
	if _,err:=admin.ExecContext(ctx,"INSERT INTO adtech_budget.auction_decision(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version,bidder_id,bid_id,campaign_id,contract_version,price_micro_cpm) VALUES($1,'c','i','USD',1,$2,'dsp','bid','campaign','contract',101)",tenant,digest);err!=nil{t.Fatal(err)}
	for _,id:=range []string{"late","recent"}{
		req:=HistoricalRequest{TenantID:tenant,AuctionID:id,ImpressionID:"i",Auction:auction.Request{Currency:"USD",Floor:1}}
		if ok,err:=claimer.Claim(ctx,req);err!=nil||!ok{t.Fatalf("claim %s: %v %v",id,ok,err)}
	}
	q:=FirstAttemptAuditQuery{TenantID:tenant,MinAgeSeconds:3600,Limit:2}
	want:=[]struct{key FirstAttemptAuditKey; state FirstAttemptAuditState}{
		{FirstAttemptAuditKey{"a","1"},FirstAttemptUnresolved},
		{FirstAttemptAuditKey{"a","2"},FirstAttemptUnresolved},
		{FirstAttemptAuditKey{"b","i"},FirstAttemptCommittedNoFill},
		{FirstAttemptAuditKey{"c","i"},FirstAttemptCommittedWinner},
		{FirstAttemptAuditKey{"d","i"},FirstAttemptIdentityConflict},
		{FirstAttemptAuditKey{"e","i"},FirstAttemptUnsupportedRuntime},
	}
	pos:=0
	for i:=0;i<3;i++{
		p,err:=audit.List(ctx,q)
		if err!=nil||p.TenantID!=tenant||p.MinAgeSeconds!=3600||p.ObservedAt.IsZero()||len(p.Entries)!=2{t.Fatalf("invalid page %+v %v",p,err)}
		for _,entry:=range p.Entries{
			if entry.Key!=want[pos].key||entry.State!=want[pos].state||entry.ClaimGeneration!=nil||entry.SourceGeneration!=nil||entry.ClaimedAt.After(p.ObservedAt.Add(-time.Hour)){t.Fatalf("wrong row %+v want %+v",entry,want[pos])}
			pos++
		}
		if i<2{
			if p.Next==nil||*p.Next!=p.Entries[1].Key{t.Fatal("missing keyset continuation")}
			q.After=p.Next
		}else if p.Next!=nil{t.Fatal("unexpected final continuation")}
	}
	filtered,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant,MinAgeSeconds:3600,Limit:2,State:FirstAttemptUnresolved})
	if err!=nil||len(filtered.Entries)!=2||filtered.Next!=nil||filtered.State!=FirstAttemptUnresolved||filtered.Entries[0].Key!=want[0].key||filtered.Entries[1].Key!=want[1].key{t.Fatalf("wrong filtered page %+v %v",filtered,err)}
	q=FirstAttemptAuditQuery{TenantID:tenant,Limit:100}
	stateOf:=func(id string,want FirstAttemptAuditState){
		t.Helper()
		p,err:=audit.List(ctx,q);if err!=nil{t.Fatal(err)}
		if len(p.Entries)!=8||p.Next!=nil{t.Fatalf("wrong snapshot coverage %d %+v",len(p.Entries),p.Next)}
		for _,e:=range p.Entries{
			if e.Key.AuctionID=="future"||e.Key.AuctionID=="unclaimed"{t.Fatal("future/unclaimed decision leaked")}
			if e.Key.AuctionID==id{
				if e.State!=want{t.Fatalf("state %s want %s",e.State,want)}
				return
			}
		}
		t.Fatal("missing requested row")
	}
	// Same-key tentative decision in a different transaction must not
	// be seen as committed. A later snapshot can observe its commit.
	tx,err:=admin.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)}
	defer tx.Rollback()
	if _,err:=tx.ExecContext(ctx,"INSERT INTO adtech_budget.auction_decision(tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version) VALUES($1,'late','i','USD',1,$2)",tenant,digest);err!=nil{t.Fatal(err)}
	stateOf("late",FirstAttemptUnresolved)
	if err:=tx.Commit();err!=nil{t.Fatal(err)}
	stateOf("late",FirstAttemptCommittedNoFill)
	if p,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant+"-other",Limit:100});err!=nil||len(p.Entries)!=1||p.Entries[0].Key.AuctionID!="a"||p.Entries[0].State!=FirstAttemptUnresolved{t.Fatalf("cross tenant page %+v %v",p,err)}
	if p,err:=audit.List(ctx,FirstAttemptAuditQuery{TenantID:tenant+"-missing",Limit:1});err!=nil||p.ObservedAt.IsZero()||p.Entries==nil||len(p.Entries)!=0||p.Next!=nil{t.Fatalf("empty snapshot must be explicit %+v %v",p,err)}
	// Actual restricted login is non-mutating; audit output is not
	// an authority to reset, reserve, write a decision or bill.
	denied:=func(query string){
		t.Helper()
		_,err:=db.ExecContext(ctx,query)
		var pqErr *pq.Error
		if !errors.As(err,&pqErr)||string(pqErr.Code)!="42501"{t.Fatalf("expected permission denial: %v",err)}
	}
	denied("DELETE FROM adtech_budget.auction_first_attempt")
	denied("UPDATE adtech_budget.auction_first_attempt SET floor_micro_cpm=2")
	denied("SELECT adtech_budget.claim_first_attempt('claim-audit-go','new','i','USD',1)")
	denied("SELECT adtech_budget.record_auction_decision('claim-audit-go','new','i','USD',1,'legacy',NULL,NULL,NULL,NULL,NULL)")
	// Explicitly deny a non-auditor and an admin; no fallback to
	// a privileged connection or false successful empty report.
	mixed:=open("ADTECH_FIRST_ATTEMPT_MIXED_AUDIT_DSN")
	for _,wrong:=range []*sql.DB{admin,claimDB,mixed}{
		reader,err:=NewFirstAttemptAuditReader(wrong);if err!=nil{t.Fatal(err)}
		if p,err:=reader.List(ctx,q);err==nil||!p.ObservedAt.IsZero()||len(p.Entries)!=0{t.Fatalf("wrong audit role accepted %+v %v",p,err)}
	}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	if p,err:=audit.List(ctx,q);err==nil||!p.ObservedAt.IsZero()||len(p.Entries)!=0{t.Fatalf("closed DB returned report %+v %v",p,err)}
	var claims,decisions,reservations,journal,drift int64
	if err:=admin.QueryRowContext(ctx,`SELECT
	 (SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.reconciliation_violations)`,tenant).Scan(&claims,&decisions,&reservations,&journal,&drift);err!=nil||claims!=9||decisions!=6||reservations!=0||journal!=0||drift!=0{t.Fatalf("audit changed authority %d %d %d %d %d %v",claims,decisions,reservations,journal,drift,err)}
	t.Log("PASS: actual restricted PostgreSQL claim audit, bounded pages and cutoff, committed MVCC transition, conflicts/no-fill/winner/legacy/unresolved, no financial writes or drift")
}

func TestPostgresBoundFirstAttemptAudit(t *testing.T){
	if os.Getenv("ADTECH_FIRST_ATTEMPT_AUDIT_TEST")!="1"{t.Skip("explicit disposable schema18 source audit required")}
	// This gate runs AFTER actual TestPostgresClaimBoundFirstAttemptRouter
	// in the same disposable PG job; do not manufacture its two grants.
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
	admin,db:=open("ADTECH_POLICY_INSTALL_ADMIN_DSN"),open("ADTECH_FIRST_ATTEMPT_AUDIT_DSN")
	r,err:=NewFirstAttemptAuditReader(db);if err!=nil{t.Fatal(err)}
	const tenant="claim-bound-first-attempt-router-go"
	q:=FirstAttemptAuditQuery{TenantID:tenant,Limit:100}
	p,err:=r.List(ctx,q)
	if err!=nil||len(p.Entries)!=3||p.Next!=nil{t.Fatalf("missing actual claim-bound router fixture %+v %v",p,err)}
	for i,want:=range []struct{id string; state FirstAttemptAuditState; gen int64}{
		{"a",FirstAttemptCommittedWinner,1},
		{"new",FirstAttemptCommittedWinner,2},
		{"stranded",FirstAttemptUnresolved,1},
	}{
		got:=p.Entries[i]
		if got.Key!=(FirstAttemptAuditKey{want.id,"i"})||got.State!=want.state||got.ClaimGeneration==nil||*got.ClaimGeneration!=want.gen||got.SourceGeneration==nil||*got.SourceGeneration!=2{
			t.Fatalf("wrong claim-bound observation %+v want %+v",got,want)
		}
	}
	// Inject an inconsistent runtime lineage in a NEW synthetic key using
	// the existing fixture receipt. This is admin-only negative evidence,
	// not a recoverable claim, a production write, or the normal writer.
	if n,err:=admin.ExecContext(ctx,`INSERT INTO adtech_budget.auction_first_attempt
	 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,generation,runtime_version,token_digest)
	 SELECT tenant_id,'audit-runtime-conflict','i','USD',1,generation,runtime_version,sha256(convert_to('test-only-audit-token','UTF8'))
	 FROM adtech_budget.decision_fence_receipt WHERE tenant_id=$1 AND generation=1`,tenant);err!=nil{t.Fatal(err)}else if count,err:=n.RowsAffected();err!=nil||count!=1{t.Fatalf("fixture rows %d %v",count,err)}
	if _,err:=admin.ExecContext(ctx,`INSERT INTO adtech_budget.auction_decision
	 (tenant_id,auction_id,impression_id,currency,floor_micro_cpm,config_version)
	 SELECT tenant_id,auction_id,impression_id,currency,floor_micro_cpm,
	  CASE WHEN runtime_version=$2 THEN $3 ELSE $2 END
	 FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1 AND auction_id='audit-runtime-conflict'`,tenant,"runtime-sha256:"+strings.Repeat("f",64),"runtime-sha256:"+strings.Repeat("e",64));err!=nil{t.Fatal(err)}
	q.State=FirstAttemptIdentityConflict
	p,err=r.List(ctx,q)
	if err!=nil||len(p.Entries)!=1||p.Entries[0].Key.AuctionID!="audit-runtime-conflict"||p.Entries[0].State!=FirstAttemptIdentityConflict{t.Fatalf("bound runtime mismatch not detected %+v %v",p,err)}
	var claims,decisions,grants,reserved,journal,drift int64
	if err:=admin.QueryRowContext(ctx,`SELECT
	 (SELECT count(*) FROM adtech_budget.auction_first_attempt WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.auction_decision WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.delivery_authorization WHERE tenant_id=$1),
	 reserved_nano,(SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1),
	 (SELECT count(*) FROM adtech_budget.reconciliation_violations)
	 FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign'`,tenant).Scan(&claims,&decisions,&grants,&reserved,&journal,&drift);err!=nil||claims!=4||decisions!=3||grants!=2||reserved!=202||journal!=0||drift!=0{t.Fatalf("bound audit affected finance %d %d %d %d %d %d %v",claims,decisions,grants,reserved,journal,drift,err)}
	t.Log("PASS: actual source-bound router claim generations and stale unresolved observation; injected mismatched runtime classified as conflict, no financial mutation")
}
