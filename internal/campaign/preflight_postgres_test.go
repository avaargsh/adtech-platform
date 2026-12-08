package campaign

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

// Uses only disposable source and configuration databases configured by the
// PostgreSQL matrix. Never use these fixture-writing tests on live data.
func TestPostgresCampaignPreflight(t *testing.T) {
	if os.Getenv("ADTECH_CAMPAIGN_PREFLIGHT_TEST") != "1" {
		t.Skip("disposable source and config databases required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" {
			t.Fatalf("missing %s", key)
		}
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal("open test database failed")
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatalf("ping %s failed", key)
		}
		return db
	}
	admin := open("ADTECH_CAMPAIGN_SOURCE_ADMIN_DSN")
	audit := open("ADTECH_CAMPAIGN_AUDITOR_DSN")
	mixed := open("ADTECH_CAMPAIGN_MIXED_AUDITOR_DSN")
	trader := open("ADTECH_CAMPAIGN_TRADER_DSN")
	configWriter := open("ADTECH_CONFIG_WRITER_DSN")
	configReader := open("ADTECH_CONFIG_READER_DSN")
	writer, err := configsnapshot.NewRegistryWriter(configWriter)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := configsnapshot.NewRegistryReader(configReader)
	if err != nil {
		t.Fatal(err)
	}
	tenant := fmt.Sprintf("campaign-preflight-%d", time.Now().UnixNano())
	s := preflightFixture(t, tenant, "z-missing", "b-match", "a-mismatch", "b-match")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := admin.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
		VALUES ($1,'b-match','USD',0), ($1,'a-mismatch','EUR',100), ($2,'z-missing','USD',100)`, tenant, tenant+"-other")

	fail := func(r *configsnapshot.RegistryReader, source *sql.DB, scope, version string) {
		t.Helper()
		out, err := Preflight(ctx, r, source, scope, version)
		if err == nil || !reflect.DeepEqual(out, PreflightReport{}) {
			t.Fatal("failed observation returned a report")
		}
	}
	fail(reader, audit, tenant, s.Version()) // source accounts alone are insufficient
	if err := writer.Put(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := Preflight(ctx, reader, audit, tenant, s.Version())
	want := []AccountCheck{
		{CampaignID: "a-mismatch", Currency: "USD", Status: AccountCurrencyMismatch},
		{CampaignID: "b-match", Currency: "USD", Status: AccountMatched},
		{CampaignID: "z-missing", Currency: "USD", Status: AccountMissing},
	}
	if err != nil || got.TenantID != tenant || got.SnapshotVersion != s.Version() || got.ObservedAt.IsZero() ||
		got.AllMatched || !reflect.DeepEqual(got.Accounts, want) {
		t.Fatalf("unexpected observation: %+v, err=%v", got, err)
	}

	fail(reader, audit, tenant+"-other", s.Version()) // exact registered tenant identity
	fail(reader, audit, tenant, "bad-version")
	fail(reader, admin, tenant, s.Version())        // unrestricted login not accepted
	fail(reader, mixed, tenant, s.Version())        // mixed trader + auditor denied
	fail(reader, trader, tenant, s.Version())       // no auditor role
	fail(reader, configReader, tenant, s.Version()) // wrong database/capability
	wrongReader, err := configsnapshot.NewRegistryReader(configWriter)
	if err != nil {
		t.Fatal(err)
	}
	fail(wrongReader, audit, tenant, s.Version())

	// A new observation sees new accounts; neither the first report nor its
	// retry installs policy rows. A zero limit still matches account identity.
	exec(`UPDATE adtech_budget.account SET currency='USD' WHERE tenant_id=$1 AND campaign_id='a-mismatch'`, tenant)
	exec(`INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano)
		VALUES ($1,'z-missing','USD',0)`, tenant)
	got, err = Preflight(ctx, reader, audit, tenant, s.Version())
	if err != nil || !got.AllMatched || len(got.Accounts) != 3 {
		t.Fatalf("fresh observation did not match: %+v, err=%v", got, err)
	}
	for _, check := range got.Accounts {
		if check.Status != AccountMatched {
			t.Fatal("unexpected account status")
		}
	}
	var count int
	for _, query := range []string{
		`SELECT count(*) FROM adtech_budget.account WHERE tenant_id=$1 AND (reserved_nano<>0 OR consumed_nano<>0)`,
		`SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id=$1`,
		`SELECT count(*) FROM adtech_budget.journal WHERE tenant_id=$1`,
		`SELECT count(*) FROM adtech_budget.policy_projection_installation WHERE tenant_id=$1`,
		`SELECT count(*) FROM adtech_budget.delivery_policy WHERE tenant_id=$1`,
		`SELECT count(*) FROM adtech_budget.auction_admission_epoch WHERE tenant_id=$1`,
	} {
		if err := admin.QueryRowContext(ctx, query, tenant).Scan(&count); err != nil || count != 0 {
			t.Fatalf("unexpected source mutation for %q: count=%d err=%v", query, count, err)
		}
	}
	if _, err := audit.ExecContext(ctx, `UPDATE adtech_budget.account SET limit_nano=100 WHERE tenant_id=$1`, tenant); err == nil {
		t.Fatal("auditor could mutate accounts")
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if out, err := Preflight(cancelled, reader, audit, tenant, s.Version()); err == nil || !reflect.DeepEqual(out, PreflightReport{}) {
		t.Fatal("cancelled observation returned a report")
	}
	t.Log("PASS: exact registry lookup, deduplication, currency/missing/zero-limit observation, tenant scope, role denial, fresh snapshot and no source mutation")
}
