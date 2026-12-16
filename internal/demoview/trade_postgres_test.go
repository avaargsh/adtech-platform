//go:build demoview_postgres

package demoview

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

// This is a disposable read-projection integration fixture, not a second
// serving path: an administrator seeds historical decisions through existing
// SQL primitives; the actual audit reader uses its own restricted login.
// The canonical claim/runtime and signed HTTP path remain Compose gates.
func TestPostgresPreviewTrade(t *testing.T) {
	if os.Getenv("ADTECH_DEMOVIEW_TEST") != "1" {
		t.Fatal("explicit disposable database opt-in required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" { t.Fatalf("missing %s", key) }
		db, err := sql.Open("postgres", dsn)
		if err != nil { t.Fatal("open database failed") }
		t.Cleanup(func(){ db.Close() })
		db.SetMaxOpenConns(1)
		if err := db.PingContext(ctx); err != nil { t.Fatal("connect database failed") }
		return db
	}
	admin, audit := open("ADTECH_DEMOVIEW_ADMIN_DSN"), open("ADTECH_DEMOVIEW_AUDIT_DSN")
	var safe bool
	if err := admin.QueryRowContext(ctx, `SELECT current_database()='adtech_test' AND current_user='adtech'
 AND NOT EXISTS(SELECT 1 FROM adtech_budget.account WHERE tenant_id='preview')
 AND NOT EXISTS(SELECT 1 FROM adtech_budget.auction_decision WHERE tenant_id='preview')
 AND NOT EXISTS(SELECT 1 FROM adtech_budget.auction_admission_claim WHERE tenant_id='preview')`).Scan(&safe); err != nil || !safe {
		t.Fatal("fresh disposable preview fixture required")
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := admin.ExecContext(ctx, q, args...); err != nil { t.Fatal(err) }
	}
	read := func(id string) TradeSnapshot {
		t.Helper()
		got, err := ReadPreviewTrade(ctx, audit, id, "i")
		if err != nil || got.TenantID != "preview" || got.Scope != "synthetic-preview" ||
			got.AuctionID != id || got.ImpressionID != "i" || got.ObservedAt.IsZero() {
			t.Fatalf("trade read %q: %+v %v", id, got, err)
		}
		return got
	}
	reject := func(db *sql.DB) {
		t.Helper()
		got, err := ReadPreviewTrade(ctx, db, "demo-paid", "i")
		if err == nil || got.Found || !got.ObservedAt.IsZero() || got.Decision != nil {
			t.Fatal("denied identity returned trade evidence")
		}
	}
	reject(admin)
	if got := read("demo-paid"); got.Found || got.hasEvidence() { t.Fatal("unexpected initial trade") }

	exec(`INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
 VALUES ('preview','demo-c','USD',1000)`)
	exec(`INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds)
 VALUES ('preview','demo-cfg','dsp','demo-c','v1','demo-pub','creative',1500,300)`)
	for _, id := range []string{"demo-paid","demo-reserved","demo-released"} {
		exec(`SELECT adtech_budget.record_auction_decision('preview',$1,'i','USD',1,'demo-cfg','dsp','bid','demo-c','v1',101)`,id)
		var state string
		if err := admin.QueryRowContext(ctx,`SELECT adtech_budget.reserve_candidate('preview','demo-c',$1,'i','USD',101,'v1','dsp','bid')`,id).Scan(&state); err != nil || state != "reserved" {
			t.Fatalf("fixture reservation: %q %v", state, err)
		}
	}
	exec(`SELECT adtech_budget.record_auction_decision('preview','demo-no-fill','i','USD',1,'demo-cfg',NULL,NULL,NULL,NULL,NULL)`)
	exec(`SELECT adtech_budget.record_auction_decision('demoview-other','demo-other','i','USD',1,'demo-cfg',NULL,NULL,NULL,NULL,NULL)`)
	if got := read("demo-other"); got.Found { t.Fatal("cross-tenant evidence leaked") }
	if got := read("demo-no-fill"); !got.Found || got.Decision == nil || got.Decision.BidderID != nil || got.Decision.PriceMicroCPM != nil || got.Reservation != nil {
		t.Fatalf("no-fill misclassified: %+v", got)
	}
	if got := read("demo-reserved"); !got.Found || got.Reservation == nil || got.Reservation.State != "reserved" || got.Authorization != nil || got.Journal != nil {
		t.Fatalf("unissued reservation misclassified: %+v", got)
	}
	exec(`SELECT adtech_budget.authorize_policy_delivery('preview','demo-paid','i')`)
	if got := read("demo-paid"); got.Authorization == nil || got.Authorization.IssuedAt.IsZero() || got.Impression != nil || got.Journal != nil {
		t.Fatalf("authorization confused with billing: %+v", got)
	}
	exec(`SELECT adtech_budget.authorize_policy_delivery('preview','demo-released','i')`)
	exec(`SELECT adtech_budget.release('preview','demo-c','demo-released','i')`)
	if got := read("demo-released"); got.Reservation == nil || got.Reservation.State != "released" || got.Authorization == nil || got.Journal != nil {
		t.Fatalf("released reservation misclassified: %+v", got)
	}
	for i:=0; i<2; i++ {
		var state string
		err := admin.QueryRowContext(ctx,`SELECT adtech_budget.accept_policy_impression('preview','demo-paid','i',authorization_id,'demo-event','creative',issued_at,repeat('c',64))
 FROM adtech_budget.delivery_authorization WHERE tenant_id='preview' AND auction_id='demo-paid' AND impression_id='i'`).Scan(&state)
		if err != nil || state != "posted" { t.Fatalf("fixture billing/replay: %q %v", state, err) }
		got := read("demo-paid")
		if got.Reservation == nil || got.Reservation.State != "consumed" ||
			got.Impression == nil || got.Impression.EventID != "demo-event" ||
			got.Journal == nil || got.Journal.EventID != "demo-event" ||
			got.Journal.AmountNano != "101" || got.Journal.FeeNano != "15" || got.Journal.PublisherNano != "86" {
			t.Fatalf("posted evidence mismatch: %+v", got)
		}
		raw, err := json.Marshal(got)
		if err != nil { t.Fatal(err) }
		for _, forbidden := range []string{"authorization_id","token_digest","payload_sha256"} {
			if strings.Contains(string(raw), forbidden) { t.Fatalf("unexpected evidence field %s", forbidden) }
		}
	}
	var clean bool
	if err := admin.QueryRowContext(ctx,`SELECT
 (SELECT consumed_nano FROM adtech_budget.account WHERE tenant_id='preview' AND campaign_id='demo-c')=101
 AND (SELECT reserved_nano FROM adtech_budget.account WHERE tenant_id='preview' AND campaign_id='demo-c')=101
 AND (SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='preview')=1
 AND NOT EXISTS(SELECT 1 FROM adtech_budget.reconciliation_violations WHERE tenant_id='preview')`).Scan(&clean); err != nil || !clean {
		t.Fatal("fixture ledger replay or reconciliation mismatch")
	}
	exec("GRANT adtech_budget_trader TO preview_auditor")
	reject(audit)
	exec("REVOKE adtech_budget_trader FROM preview_auditor")
	if got := read("demo-paid"); got.Journal == nil { t.Fatal("audit identity did not recover") }
	// Immutable fixture rows deliberately remain in the disposable CI database.
}
