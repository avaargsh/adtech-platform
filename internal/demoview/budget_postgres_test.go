//go:build demoview_postgres

package demoview

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

// Run only in a disposable PostgreSQL test database after the source migrations.
func TestPostgresPreviewBudget(t *testing.T) {
	if os.Getenv("ADTECH_DEMOVIEW_TEST") != "1" {
		t.Fatal("explicit disposable database opt-in required")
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
			t.Fatal("open database failed")
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		if err := db.PingContext(ctx); err != nil {
			t.Fatal("connect database failed")
		}
		return db
	}
	admin := open("ADTECH_DEMOVIEW_ADMIN_DSN")
	auditor := open("ADTECH_DEMOVIEW_AUDIT_DSN")
	var disposable, empty bool
	if err := admin.QueryRowContext(ctx, "SELECT current_database()='adtech_test' AND current_user='adtech', NOT EXISTS(SELECT 1 FROM adtech_budget.account WHERE tenant_id='preview')").Scan(&disposable, &empty); err != nil || !disposable || !empty {
		t.Fatal("fresh disposable preview fixture required")
	}
	exec := func(q string) {
		t.Helper()
		if _, err := admin.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	read := func() BudgetSnapshot {
		t.Helper()
		p, err := ReadPreviewBudget(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		if p.Scope != "synthetic-preview" || p.TenantID != "preview" || p.ObservedAt.IsZero() || p.Accounts == nil {
			t.Fatalf("invalid snapshot: %+v", p)
		}
		return p
	}
	reject := func(db *sql.DB) {
		t.Helper()
		p, err := ReadPreviewBudget(ctx, db)
		if err == nil || !p.ObservedAt.IsZero() || p.Accounts != nil {
			t.Fatalf("expected failure without partial data: %+v", p)
		}
	}
	if p := read(); len(p.Accounts) != 0 || p.Truncated || p.HasReconciliationViolations {
		t.Fatalf("unexpected empty snapshot: %+v", p)
	}
	reject(admin)
	trade, err := ReadPreviewTrade(ctx, auditor, "demoview-missing", "i")
	if err != nil || trade.Found || trade.ObservedAt.IsZero() {
		t.Fatalf("missing trade misclassified: %+v %v", trade, err)
	}
	exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('preview','a','USD',9223372036854775807)")
	if p := read(); len(p.Accounts) != 1 || p.Accounts[0].AvailableNano != "9223372036854775807" || p.HasReconciliationViolations {
		t.Fatalf("unexpected account: %+v", p)
	}
	// Deliberately injected imbalance, not a real charge.
	exec("UPDATE adtech_budget.account SET reserved_nano=101, consumed_nano=202 WHERE tenant_id='preview' AND campaign_id='a'")
	if p := read(); len(p.Accounts) != 1 || p.Accounts[0].AvailableNano != "9223372036854775504" || !p.HasReconciliationViolations {
		t.Fatalf("expected drift and exact amount: %+v", p)
	}
	exec("UPDATE adtech_budget.account SET reserved_nano=0, consumed_nano=0 WHERE tenant_id='preview' AND campaign_id='a'")
	if p := read(); p.HasReconciliationViolations {
		t.Fatal("unexpected drift after fixture restoration")
	}
	if _, err := auditor.ExecContext(ctx, "UPDATE adtech_budget.account SET reserved_nano=0 WHERE tenant_id='preview'"); err == nil {
		t.Fatal("auditor unexpectedly has write access")
	}
	exec("INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) SELECT 'preview','b'||lpad(i::text,3,'0'),'USD',0 FROM generate_series(1,100) AS i")
	if p := read(); len(p.Accounts) != 100 || !p.Truncated || p.Accounts[0].CampaignID != "a" || p.Accounts[99].CampaignID != "b099" {
		t.Fatalf("unexpected bounded result: %+v", p)
	}
	exec("GRANT adtech_budget_trader TO preview_auditor")
	reject(auditor)
	exec("REVOKE adtech_budget_trader FROM preview_auditor")
	if p := read(); len(p.Accounts) != 100 || !p.Truncated {
		t.Fatal("auditor did not recover after restoring membership")
	}
	exec("DELETE FROM adtech_budget.account WHERE tenant_id='preview'")
	if p := read(); len(p.Accounts) != 0 || p.HasReconciliationViolations {
		t.Fatalf("unexpected final empty snapshot: %+v", p)
	}
}
