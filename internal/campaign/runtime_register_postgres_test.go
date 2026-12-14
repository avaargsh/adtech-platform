package campaign

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	_ "github.com/lib/pq"
)

func TestPostgresCampaignRuntimeRegistration(t *testing.T) {
	if os.Getenv("ADTECH_RUNTIME_REGISTRY_TEST") != "1" {
		t.Skip("disposable restricted runtime registry required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open := func(key string) *sql.DB {
		t.Helper()
		dsn := os.Getenv(key)
		if dsn == "" { t.Fatalf("missing %s", key) }
		db, err := sql.Open("postgres", dsn)
		if err != nil { t.Fatal(err) }
		t.Cleanup(func(){ _ = db.Close() })
		if err := db.PingContext(ctx); err != nil { t.Fatal(err) }
		return db
	}
	sw, err := configsnapshot.NewRegistryWriter(open("ADTECH_CONFIG_WRITER_DSN"))
	if err != nil { t.Fatal(err) }
	sr, err := configsnapshot.NewRegistryReader(open("ADTECH_CONFIG_READER_DSN"))
	if err != nil { t.Fatal(err) }
	rw, err := configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_WRITER_DSN"))
	if err != nil { t.Fatal(err) }
	rr, err := configsnapshot.NewRuntimeRegistryReader(open("ADTECH_RUNTIME_READER_DSN"))
	if err != nil { t.Fatal(err) }
	s, m, raw := runtimeRegistrationFixture(t)
	register := func(data []byte, writer RuntimeManifestWriter) (*configsnapshot.RuntimeManifest, error) {
		return RegisterRuntimeJSON(ctx, bytes.NewReader(data), s.TenantID(), s.Version(), m.Version(), sr, writer)
	}
	if got, err := register(raw, rw); err == nil || got != nil {
		t.Fatal("unregistered snapshot accepted")
	}
	if err := sw.Put(ctx, s); err != nil { t.Fatal(err) }
	for i:=0; i<2; i++ {
		got, err := register(raw, rw)
		if err != nil || got == nil || got.Version() != m.Version() { t.Fatalf("registration: %v", err) }
	}
	denied, err := configsnapshot.NewRuntimeRegistryWriter(open("ADTECH_RUNTIME_READER_DSN"))
	if err != nil { t.Fatal(err) }
	if got, err := register(raw, denied); err == nil || got != nil {
		t.Fatal("reader was accepted as runtime writer")
	}
	tampered := bytes.Replace(raw, []byte(`"admission":8`), []byte(`"admission":9`), 1)
	if got, err := register(tampered, rw); err == nil || got != nil {
		t.Fatal("tampered manifest accepted")
	}
	got, projection, found, err := rr.Get(ctx, s.TenantID(), m.Version())
	if err != nil || !found || got == nil || projection == nil ||
		!bytes.Equal(got.Canonical(), m.Canonical()) || !bytes.Equal(projection.Canonical(), s.Canonical()) {
		t.Fatalf("exact immutable runtime readback failed: %v", err)
	}
	t.Log("PASS: Campaign runtime registration via restricted PG registry, missing snapshot, exact retry, reader denial, tamper rejection and canonical readback")
}
