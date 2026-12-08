package campaign

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

// Requires disposable source (schema 20) and control (schema 9) databases.
func TestPostgresCampaignProjection(t *testing.T) {
	if os.Getenv("ADTECH_CAMPAIGN_PROJECTION_TEST") != "1" {
		t.Skip("disposable source and config databases required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(env string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(env)
		if dsn == "" {
			t.Fatalf("missing %s", env)
		}
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatalf("open %s failed", env)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatalf("ping %s failed", env)
		}
		return db
	}
	configAdmin, sourceAdmin := open("ADTECH_PROJECTION_CONFIG_ADMIN_DSN"), open("ADTECH_POLICY_INSTALL_ADMIN_DSN")
	readerDB, controllerDB := open("ADTECH_PROJECTION_READER_DSN"), open("ADTECH_PROJECTION_CONTROLLER_DSN")
	installerDB, verifierDB := open("ADTECH_POLICY_INSTALLER_DSN"), open("ADTECH_POLICY_VERIFIER_DSN")
	writer, err := configsnapshot.NewRegistryWriter(open("ADTECH_PROJECTION_WRITER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := configsnapshot.NewRegistryReader(readerDB)
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := configsnapshot.NewPublisher(open("ADTECH_PROJECTION_PUBLISHER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	runtimeWriter, err := configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	installer, err := configsnapshot.NewPolicyInstaller(installerDB)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := configsnapshot.NewPolicyVerifier(verifierDB)
	if err != nil {
		t.Fatal(err)
	}
	reconciler, err := configsnapshot.NewProjectionReconciler(controllerDB, reader, installer, verifier)
	if err != nil {
		t.Fatal(err)
	}
	wrongVerifier, err := configsnapshot.NewPolicyVerifier(installerDB)
	if err != nil {
		t.Fatal(err)
	}
	denied, err := configsnapshot.NewProjectionReconciler(controllerDB, reader, installer, wrongVerifier)
	if err != nil {
		t.Fatal(err)
	}
	wrongRegistry, err := configsnapshot.NewRuntimeRegistryReader(readerDB)
	if err != nil {
		t.Fatal(err)
	}

	tenant := fmt.Sprintf("campaign-projection-%d", time.Now().UnixNano())
	snapshot := func(campaign string) *configsnapshot.Snapshot {
		t.Helper()
		s, err := configsnapshot.Compile(configsnapshot.Draft{TenantID: tenant, Routes: []configsnapshot.Route{{
			BidderID: "mock", CampaignID: campaign, Currency: "USD", ContractVersion: "v1", PublisherID: "pub", CreativeID: "creative", TTLSeconds: 60,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.Put(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	manifest := func(s *configsnapshot.Snapshot, revision string) *configsnapshot.RuntimeManifest {
		t.Helper()
		m, err := configsnapshot.CompileRuntime(s, configsnapshot.RuntimeDraft{
			Endpoint: "http://127.0.0.1:8081/bid", KeyID: "producer", CredentialRevision: revision, Admission: 64, Fanout: 16, DemandTimeout: time.Second, DBTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b := snapshot("campaign-a"), snapshot("campaign-b")
	m, alternative, other := manifest(a, "v1"), manifest(a, "v2"), manifest(b, "v1")
	generation, err := publisher.Request(ctx, "initial", 0, a)
	if err != nil || generation != 1 {
		t.Fatalf("initial generation %d: %v", generation, err)
	}
	request := ProjectionRequest{TenantID: tenant, Generation: 1, SnapshotVersion: a.Version(), RuntimeVersion: m.Version()}
	fail := func(r *configsnapshot.ProjectionReconciler, rr *configsnapshot.RuntimeRegistryReader, q ProjectionRequest) {
		t.Helper()
		got, err := ReconcileProjection(ctx, r, rr, q)
		if err == nil || got != (ProjectionRequest{}) {
			t.Fatalf("failed attempt returned receipt: %+v, %v", got, err)
		}
	}
	counts := func(db *sql.DB, schema string, wanted map[string]int) {
		t.Helper()
		for table, expected := range wanted {
			var n int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+schema+"."+table+" WHERE tenant_id=$1", tenant).Scan(&n); err != nil || n != expected {
				t.Fatalf("%s.%s: got %d want %d, err=%v", schema, table, n, expected, err)
			}
		}
	}
	control := func(binding, confirmation int) {
		t.Helper()
		counts(configAdmin, "adtech_config", map[string]int{"projection_binding": binding, "registered_projection_binding": binding, "projection_confirmation": confirmation,
			"runtime_preparation_ack": 0, "runtime_activation": 0, "runtime_activation_worker": 0, "effective_runtime_head": 0, "worker_incarnation_lease": 0})
	}
	source := func(staged int) {
		t.Helper()
		counts(sourceAdmin, "adtech_budget", map[string]int{"policy_projection_installation": staged, "delivery_policy": staged, "auction_admission_epoch": 0,
			"source_worker_lease": 0, "source_worker_lease_receipt": 0, "source_lease_enforcement": 0, "auction_admission_claim": 0, "auction_decision": 0, "auction_admission_resolution": 0, "reservation": 0, "reservation_lease": 0, "delivery_authorization": 0, "journal": 0, "billing_outbox": 0})
	}
	fail(reconciler, registry, request) // manifest absent, not even a binding
	control(0, 0)
	source(0)
	for _, pair := range []struct {
		m *configsnapshot.RuntimeManifest
		s *configsnapshot.Snapshot
	}{{m, a}, {alternative, a}, {other, b}} {
		if err := runtimeWriter.Put(ctx, pair.m, pair.s); err != nil {
			t.Fatal(err)
		}
	}
	wrong := request
	wrong.TenantID += "-other"
	fail(reconciler, registry, wrong)
	wrong = request
	wrong.Generation = 2
	fail(reconciler, registry, wrong)
	wrong = request
	wrong.RuntimeVersion = other.Version()
	fail(reconciler, registry, wrong)
	wrong = request
	wrong.SnapshotVersion = b.Version()
	fail(reconciler, registry, wrong)
	fail(reconciler, wrongRegistry, request)
	control(0, 0)
	source(0)
	// A registered binding survives missing source account, but no source rows
	// or confirmation can appear. Exact identity must not be silently replaced.
	fail(reconciler, registry, request)
	control(1, 0)
	source(0)
	wrong = request
	wrong.RuntimeVersion = alternative.Version()
	fail(reconciler, registry, wrong)
	if _, err := sourceAdmin.ExecContext(ctx, "INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES($1,'campaign-a','USD',100)", tenant); err != nil {
		t.Fatal(err)
	}
	// A denied read-back leaves staged source rows, not a control confirmation.
	fail(denied, registry, request)
	control(1, 0)
	source(1)
	for i := 0; i < 2; i++ {
		got, err := ReconcileProjection(ctx, reconciler, registry, request)
		if err != nil || got != request {
			t.Fatalf("exact retry: %+v, %v", got, err)
		}
	}
	control(1, 1)
	source(1)
	confirmation, found, err := reader.CurrentProjectionConfirmation(ctx, tenant)
	if err != nil || !found || confirmation.Generation != 1 || confirmation.SnapshotVersion != a.Version() || confirmation.RuntimeVersion != m.Version() || confirmation.RouteCount != 1 {
		t.Fatalf("unexpected confirmation %v %v %v", confirmation, found, err)
	}
	if gen, err := publisher.Request(ctx, "next", 1, b); err != nil || gen != 2 {
		t.Fatalf("supersede: %d %v", gen, err)
	}
	fail(reconciler, registry, request)
	control(1, 1)
	source(1)
	if _, found, err := reader.CurrentProjectionConfirmation(ctx, tenant); err != nil || found {
		t.Fatalf("stale confirmation exposed as current: %v %v", found, err)
	}
	counts(configAdmin, "adtech_config", map[string]int{"publication_intent": 2, "runtime_manifest": 3, "snapshot": 2})
	var limit, reserved, consumed int64
	if err := sourceAdmin.QueryRowContext(ctx, "SELECT limit_nano,reserved_nano,consumed_nano FROM adtech_budget.account WHERE tenant_id=$1 AND campaign_id='campaign-a'", tenant).Scan(&limit, &reserved, &consumed); err != nil || limit != 100 || reserved != 0 || consumed != 0 {
		t.Fatalf("unexpected account mutation %d %d %d %v", limit, reserved, consumed, err)
	}
	t.Log("PASS: exact manifest and desired fence, binding recovery, staged unconfirmed rows, exact replay, stale denial, no lease, lease enforcement, activation or financial mutation")
}
