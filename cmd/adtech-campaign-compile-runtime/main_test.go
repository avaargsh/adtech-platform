package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func fixture(t *testing.T) (*configsnapshot.Snapshot, []byte) {
	t.Helper()
	s, err := configsnapshot.Compile(configsnapshot.Draft{
		TenantID: "tenant",
		Routes: []configsnapshot.Route{{BidderID: "mock", CampaignID: "campaign",
			ContractVersion: "v1", Currency: "USD", PublisherID: "pub",
			CreativeID: "creative", FeeBPS: 0, TTLSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"tenant_id": s.TenantID(), "snapshot_version": s.Version(),
		"snapshot": json.RawMessage(s.Canonical()),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, raw
}

func flags() []string {
	return []string{"-endpoint", "http://127.0.0.1:8080/bid", "-key-id", "producer",
		"-credential-revision", "rev1", "-admission", "8", "-fanout", "2",
		"-demand-timeout", "100ms", "-db-timeout", "1s"}
}

func TestCompileRuntimeEnvelope(t *testing.T) {
	s, input := fixture(t)
	var out bytes.Buffer
	if err := run(flags(), bytes.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		TenantID string `json:"tenant_id"`
		SnapshotVersion string `json:"snapshot_version"`
		RuntimeVersion string `json:"runtime_version"`
		RuntimeManifest json.RawMessage `json:"runtime_manifest"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want, err := configsnapshot.CompileRuntime(s, configsnapshot.RuntimeDraft{
		Endpoint: "http://127.0.0.1:8080/bid", KeyID: "producer", CredentialRevision: "rev1",
		Admission: 8, Fanout: 2, DemandTimeout: 100*time.Millisecond, DBTimeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TenantID != s.TenantID() || got.SnapshotVersion != s.Version() ||
		got.RuntimeVersion != want.Version() || !bytes.Equal(got.RuntimeManifest, want.Canonical()) {
		t.Fatal("runtime envelope differs from canonical compiler")
	}
	if _, err := configsnapshot.RestoreRuntime(s, got.TenantID, got.RuntimeVersion, got.RuntimeManifest); err != nil {
		t.Fatal(err)
	}
	var repeated bytes.Buffer
	if err := run(flags(), bytes.NewReader(input), &repeated); err != nil || !bytes.Equal(out.Bytes(), repeated.Bytes()) {
		t.Fatal("runtime compilation not deterministic")
	}
}

func TestRejectsInvalidInputWithoutArtifact(t *testing.T) {
	_, input := fixture(t)
	for _, tc := range []struct {
		name string
		args []string
		input []byte
	}{
		{"missing", flags()[:len(flags())-2], input},
		{"duplicate", append(flags(), "-admission", "9"), input},
		{"positional", append(flags(), "unexpected"), input},
		{"unknown", append(flags(), "-credential", "not-a-secret"), input},
		{"endpoint", append([]string{"-endpoint", "http://example.com:8080/bid"}, flags()[2:]...), input},
		{"missing-snapshot", flags(), []byte("{}")},
		{"wrong-digest", flags(), []byte(strings.Replace(string(input), "sha256:", "sha256:0", 1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(tc.args, bytes.NewReader(tc.input), &out); err == nil || out.Len() != 0 {
				t.Fatal("invalid runtime input produced artifact")
			}
		})
	}
}
