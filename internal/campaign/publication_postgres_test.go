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

// Only the disposable configuration matrix should set this test switch.
// The adapter receives no source database DSN or financial capability.
func TestPostgresCampaignPublicationIntent(t *testing.T) {
	if os.Getenv("ADTECH_CAMPAIGN_PUBLICATION_TEST") != "1" {
		t.Skip("disposable config database required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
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
	writerDB := open("ADTECH_CONFIG_WRITER_DSN")
	readerDB := open("ADTECH_CONFIG_READER_DSN")
	publisherDB := open("ADTECH_CONFIG_PUBLISHER_DSN")
	admin := open("ADTECH_CONFIG_ADMIN_DSN")

	writer, err := configsnapshot.NewRegistryWriter(writerDB)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := configsnapshot.NewRegistryReader(readerDB)
	if err != nil {
		t.Fatal(err)
	}
	publisher, err := configsnapshot.NewPublisher(publisherDB)
	if err != nil {
		t.Fatal(err)
	}
	readerAsPublisher, err := configsnapshot.NewPublisher(readerDB)
	if err != nil {
		t.Fatal(err)
	}
	writerAsPublisher, err := configsnapshot.NewPublisher(writerDB)
	if err != nil {
		t.Fatal(err)
	}
	publisherAsReader, err := configsnapshot.NewRegistryReader(publisherDB)
	if err != nil {
		t.Fatal(err)
	}

	tenant := fmt.Sprintf("campaign-publication-%d", time.Now().UnixNano())
	a := preflightFixture(t, tenant, "campaign-a")
	b := preflightFixture(t, tenant, "campaign-b")
	first := PublicationRequest{TenantID: tenant, SnapshotVersion: a.Version(), OperationID: "first", ExpectedGeneration: 0}
	second := PublicationRequest{TenantID: tenant, SnapshotVersion: b.Version(), OperationID: "second", ExpectedGeneration: 1}

	fail := func(r *configsnapshot.RegistryReader, p *configsnapshot.Publisher, q PublicationRequest) {
		t.Helper()
		got, err := RequestPublication(ctx, r, p, q)
		if err == nil || !reflect.DeepEqual(got, PublicationIntent{}) {
			t.Fatalf("failed request returned receipt: %+v, err=%v", got, err)
		}
	}
	want := func(q PublicationRequest, generation int64) {
		t.Helper()
		got, err := RequestPublication(ctx, reader, publisher, q)
		expected := PublicationIntent{
			TenantID: q.TenantID, SnapshotVersion: q.SnapshotVersion, OperationID: q.OperationID,
			ExpectedGeneration: q.ExpectedGeneration, RequestedGeneration: generation,
		}
		if err != nil || got != expected {
			t.Fatalf("request %+v: got %+v err=%v", q, got, err)
		}
	}
	desired := func(generation int64, snapshot *configsnapshot.Snapshot) {
		t.Helper()
		g, s, found, err := reader.Desired(ctx, tenant)
		if snapshot == nil {
			if err != nil || found || s != nil || g != 0 {
				t.Fatalf("unexpected desired publication: %d %v %v", g, found, err)
			}
			return
		}
		if err != nil || !found || s == nil || g != generation || s.Version() != snapshot.Version() {
			t.Fatalf("unexpected desired publication: %d %v %v", g, found, err)
		}
	}

	fail(reader, publisher, first) // unregistered
	desired(0, nil)
	for _, snapshot := range []*configsnapshot.Snapshot{a, b} {
		if err := writer.Put(ctx, snapshot); err != nil {
			t.Fatal(err)
		}
	}
	wrongTenant := first
	wrongTenant.TenantID += "-other"
	fail(reader, publisher, wrongTenant)
	fail(publisherAsReader, publisher, first)
	fail(reader, readerAsPublisher, first)
	fail(reader, writerAsPublisher, first)
	malformed := first
	malformed.OperationID = "bad op"
	fail(reader, publisher, malformed)
	desired(0, nil)

	want(first, 1)
	want(first, 1) // exact retry
	conflict := first
	conflict.SnapshotVersion = b.Version()
	fail(reader, publisher, conflict)
	conflict = first
	conflict.ExpectedGeneration = 1
	fail(reader, publisher, conflict)
	stale := second
	stale.ExpectedGeneration = 0
	fail(reader, publisher, stale)
	desired(1, a)
	want(second, 2)
	want(first, 1) // historical operation acknowledgement, not current head
	desired(2, b)

	// Two independent operations contend for the same expected generation.
	// Exactly one can advance the existing CAS head; neither gets retried.
	type result struct {
		intent PublicationIntent
		err    error
	}
	results := make(chan result, 2)
	for _, op := range []string{"contender-a", "contender-b"} {
		go func(operation string) {
			intent, err := RequestPublication(ctx, reader, publisher, PublicationRequest{
				TenantID: tenant, SnapshotVersion: b.Version(), OperationID: operation, ExpectedGeneration: 2,
			})
			results <- result{intent: intent, err: err}
		}(op)
	}
	success := 0
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err == nil {
			if r.intent.RequestedGeneration != 3 {
				t.Fatal("unexpected generation")
			}
			success++
		} else if r.intent != (PublicationIntent{}) {
			t.Fatal("failed contender produced a receipt")
		}
	}
	if success != 1 {
		t.Fatalf("CAS winners = %d, want one", success)
	}
	desired(3, b)

	var count int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM adtech_config.publication_intent WHERE tenant_id=$1`, tenant).Scan(&count); err != nil || count != 3 {
		t.Fatalf("intent count = %d err=%v", count, err)
	}
	// Intent and desired head only: no runtime manifest, policy confirmation,
	// activation, worker ACK or worker incarnation lease is created by this operation.
	for _, table := range []string{"projection_binding", "projection_confirmation", "runtime_manifest", "registered_projection_binding", "runtime_preparation_ack", "runtime_activation", "effective_runtime_head", "worker_incarnation_lease"} {
		if err := admin.QueryRowContext(ctx, "SELECT count(*) FROM adtech_config."+table+" WHERE tenant_id=$1", tenant).Scan(&count); err != nil || count != 0 {
			t.Fatalf("unexpected %s mutation: count=%d err=%v", table, count, err)
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if got, err := RequestPublication(cancelled, reader, publisher, first); err == nil || got != (PublicationIntent{}) {
		t.Fatal("cancelled request produced a receipt")
	}
	t.Log("PASS: exact registration, restricted publication, CAS contention, historical replay, role denial and no downstream control mutation")
}
