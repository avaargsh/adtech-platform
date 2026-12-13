package campaign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

type runtimeRegistrationStore struct {
	snapshot *configsnapshot.Snapshot
	manifest *configsnapshot.RuntimeManifest
	reads, writes int
	err error
}

func (s *runtimeRegistrationStore) Get(_ context.Context, _, _ string) (*configsnapshot.Snapshot, bool, error) {
	s.reads++
	return s.snapshot, s.snapshot != nil, nil
}

func (s *runtimeRegistrationStore) Put(_ context.Context, m *configsnapshot.RuntimeManifest, _ *configsnapshot.Snapshot) error {
	s.writes++
	s.manifest = m
	return s.err
}

func runtimeRegistrationFixture(t *testing.T) (*configsnapshot.Snapshot, *configsnapshot.RuntimeManifest, []byte) {
	t.Helper()
	s, err := configsnapshot.Compile(configsnapshot.Draft{
		TenantID: "campaign-runtime-registration",
		Routes: []configsnapshot.Route{{BidderID: "mock", CampaignID: "campaign",
			ContractVersion: "v1", Currency: "USD", PublisherID: "pub",
			CreativeID: "creative", FeeBPS: 0, TTLSeconds: 60}},
	})
	if err != nil { t.Fatal(err) }
	m, err := configsnapshot.CompileRuntime(s, configsnapshot.RuntimeDraft{
		Endpoint: "http://127.0.0.1:8080/bid", KeyID: "producer", CredentialRevision: "rev1",
		Admission: 8, Fanout: 2, DemandTimeout: 100*time.Millisecond, DBTimeout: time.Second,
	})
	if err != nil { t.Fatal(err) }
	raw, err := json.Marshal(map[string]any{"tenant_id": s.TenantID(),
		"snapshot_version": s.Version(), "runtime_version": m.Version(),
		"runtime_manifest": json.RawMessage(m.Canonical())})
	if err != nil { t.Fatal(err) }
	return s, m, raw
}

func TestRegisterRuntimeExactIdentity(t *testing.T) {
	s, m, raw := runtimeRegistrationFixture(t)
	store := &runtimeRegistrationStore{snapshot: s}
	for i := 0; i < 2; i++ {
		got, err := RegisterRuntimeJSON(context.Background(), bytes.NewReader(raw),
			s.TenantID(), s.Version(), m.Version(), store, store)
		if err != nil || got == nil || !bytes.Equal(got.Canonical(), m.Canonical()) {
			t.Fatalf("exact registration failed: %v", err)
		}
	}
	if store.reads != 2 || store.writes != 2 || store.manifest.Version() != m.Version() {
		t.Fatal("unexpected registry interactions")
	}
}

func TestRegisterRuntimeRejectsBeforeWrite(t *testing.T) {
	s, m, raw := runtimeRegistrationFixture(t)
	for _, tc := range []struct {
		name, tenant, version, runtime string
		raw []byte
		snapshot *configsnapshot.Snapshot
	}{
		{"wrong tenant", "other", s.Version(), m.Version(), raw, s},
		{"wrong snapshot", s.TenantID(), "sha256:"+strings.Repeat("0",64), m.Version(), raw, s},
		{"wrong runtime", s.TenantID(), s.Version(), "runtime-sha256:"+strings.Repeat("0",64), raw, s},
		{"missing registered snapshot", s.TenantID(), s.Version(), m.Version(), raw, nil},
		{"duplicate key", s.TenantID(), s.Version(), m.Version(), append([]byte(`{"tenant_id":"other",`),raw[1:]...), s},
		{"unknown field", s.TenantID(), s.Version(), m.Version(), append([]byte(`{"unknown":true,`),raw[1:]...), s},
		{"tampered runtime", s.TenantID(), s.Version(), m.Version(), bytes.Replace(raw, []byte(`"admission":8`), []byte(`"admission":9`),1), s},
		{"trailing data", s.TenantID(), s.Version(), m.Version(), append(append([]byte(nil),raw...),[]byte("{}")...), s},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &runtimeRegistrationStore{snapshot: tc.snapshot}
			got, err := RegisterRuntimeJSON(context.Background(), bytes.NewReader(tc.raw),
				tc.tenant, tc.version, tc.runtime, store, store)
			if err == nil || got != nil || store.writes != 0 { t.Fatal("invalid artifact reached writer") }
		})
	}
}

func TestRegisterRuntimeUncertainWriteAndCancellation(t *testing.T) {
	s, m, raw := runtimeRegistrationFixture(t)
	store := &runtimeRegistrationStore{snapshot:s, err:errors.New("uncertain write")}
	if got, err := RegisterRuntimeJSON(context.Background(),bytes.NewReader(raw),s.TenantID(),s.Version(),m.Version(),store,store); err == nil || got != nil { t.Fatal("uncertain write acknowledged") }
	ctx, cancel := context.WithCancel(context.Background()); cancel()
	if got, err := RegisterRuntimeJSON(ctx,bytes.NewReader(raw),s.TenantID(),s.Version(),m.Version(),store,store); err == nil || got != nil || store.writes != 1 { t.Fatal("canceled registration reached writer") }
}
