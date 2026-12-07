package campaign

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

func TestPostgresCampaignRegistration(t *testing.T) {
	writerDSN := os.Getenv("ADTECH_CONFIG_WRITER_DSN")
	readerDSN := os.Getenv("ADTECH_CONFIG_READER_DSN")
	if writerDSN == "" && readerDSN == "" {
		t.Skip("disposable restricted configuration registry required")
	}
	if writerDSN == "" || readerDSN == "" {
		t.Fatal("both restricted configuration registry DSNs are required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	open := func(dsn string) *sql.DB {
		t.Helper()
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := db.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		return db
	}
	writer, err := configsnapshot.NewRegistryWriter(open(writerDSN))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := configsnapshot.NewRegistryReader(open(readerDSN))
	if err != nil {
		t.Fatal(err)
	}

	compiled, err := CompileJSON(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := configsnapshot.Compile(configsnapshot.Draft{
		TenantID: "campaign-registry-integration",
		Routes:   compiled.Routes(),
	})
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := json.Marshal(struct {
		TenantID string          `json:"tenant_id"`
		Version  string          `json:"snapshot_version"`
		Snapshot json.RawMessage `json:"snapshot"`
	}{snapshot.TenantID(), snapshot.Version(), snapshot.Canonical()})
	if err != nil {
		t.Fatal(err)
	}

	// An uncertain client outcome is recovered by replaying the exact artifact.
	for attempt := 0; attempt < 2; attempt++ {
		got, err := RegisterJSON(ctx, bytes.NewReader(artifact), writer)
		if err != nil {
			t.Fatal(err)
		}
		if got.Version() != snapshot.Version() || !bytes.Equal(got.Canonical(), snapshot.Canonical()) {
			t.Fatal("registration changed the canonical snapshot")
		}
	}
	persisted, found, err := reader.Get(ctx, snapshot.TenantID(), snapshot.Version())
	if err != nil || !found || persisted == nil || !bytes.Equal(persisted.Canonical(), snapshot.Canonical()) {
		t.Fatalf("restricted reader could not restore registered snapshot: found=%v err=%v", found, err)
	}

	// A digest mismatch is rejected before the restricted writer is called.
	var envelope struct {
		Version string `json:"snapshot_version"`
	}
	if err := json.Unmarshal(artifact, &envelope); err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(artifact, []byte(envelope.Version), []byte("sha256:"+strings.Repeat("0", 64)), 1)
	if _, err := RegisterJSON(ctx, bytes.NewReader(tampered), writer); err == nil {
		t.Fatal("tampered artifact was registered")
	}
	after, found, err := reader.Get(ctx, snapshot.TenantID(), snapshot.Version())
	if err != nil || !found || after == nil || !bytes.Equal(after.Canonical(), snapshot.Canonical()) {
		t.Fatalf("invalid retry changed the persisted snapshot: found=%v err=%v", found, err)
	}
	t.Log("PASS: actual PG registry writer/reader, exact retry, canonical restore and tamper rejection")
}
