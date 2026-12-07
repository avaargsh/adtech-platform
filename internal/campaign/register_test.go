package campaign

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

type snapshotWriterFunc func(context.Context, *configsnapshot.Snapshot) error

func (f snapshotWriterFunc) Put(ctx context.Context, s *configsnapshot.Snapshot) error {
	return f(ctx, s)
}

func compiledArtifact(t *testing.T) string {
	t.Helper()
	s, err := CompileJSON(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(struct {
		TenantID string          `json:"tenant_id"`
		Version  string          `json:"snapshot_version"`
		Snapshot json.RawMessage `json:"snapshot"`
	}{s.TenantID(), s.Version(), s.Canonical()})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRegisterJSONStoresExactRestoredSnapshot(t *testing.T) {
	input := compiledArtifact(t)
	var stored *configsnapshot.Snapshot
	calls := 0
	writer := snapshotWriterFunc(func(_ context.Context, s *configsnapshot.Snapshot) error {
		calls++
		stored = s
		return nil
	})

	got, err := RegisterJSON(context.Background(), strings.NewReader(input), writer)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || stored == nil {
		t.Fatalf("writer calls=%d stored=%v", calls, stored)
	}
	if got.TenantID() != stored.TenantID() || got.Version() != stored.Version() ||
		string(got.Canonical()) != string(stored.Canonical()) {
		t.Fatal("registered snapshot differs from restored artifact")
	}
}

func TestRegisterJSONRejectsInvalidArtifactsBeforeWriting(t *testing.T) {
	valid := compiledArtifact(t)
	var envelope struct {
		Version string `json:"snapshot_version"`
	}
	if err := json.Unmarshal([]byte(valid), &envelope); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"duplicate envelope key": strings.Replace(valid, `"tenant_id":"tenant-a"`, `"tenant_id":"other","tenant_id":"tenant-a"`, 1),
		"case alias": strings.Replace(valid, `"tenant_id":"tenant-a"`, `"TENANT_ID":"tenant-a"`, 1),
		"unknown envelope field": strings.Replace(valid, `"tenant_id":"tenant-a"`, `"tenant_id":"tenant-a","active":true`, 1),
		"wrong version": strings.Replace(valid, envelope.Version, "sha256:"+strings.Repeat("0", 64), 1),
		"noncanonical snapshot bytes": strings.Replace(valid, `"snapshot":{"format"`, `"snapshot":{ "format"`, 1),
		"duplicate nested key": strings.Replace(valid, `"format":"adtech.route-policy/v1"`, `"format":"adtech.route-policy/v1","format":"adtech.route-policy/v1"`, 1),
		"trailing document": valid + `{}`,
		"missing snapshot": strings.Replace(valid, `,"snapshot":`, `,"discarded_snapshot":`, 1),
		"oversized artifact": strings.Repeat(" ", MaxArtifactBytes+1) + valid,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			writer := snapshotWriterFunc(func(context.Context, *configsnapshot.Snapshot) error {
				calls++
				return nil
			})
			if got, err := RegisterJSON(context.Background(), strings.NewReader(input), writer); err == nil || got != nil {
				t.Fatalf("accepted invalid artifact: got=%v err=%v", got, err)
			}
			if calls != 0 {
				t.Fatalf("invalid artifact reached writer %d times", calls)
			}
		})
	}
}

func TestRegisterJSONRequiresReaderWriterAndLiveContext(t *testing.T) {
	writer := snapshotWriterFunc(func(context.Context, *configsnapshot.Snapshot) error { return nil })
	if got, err := RegisterJSON(context.Background(), nil, writer); err == nil || got != nil {
		t.Fatal("nil reader accepted")
	}
	if got, err := RegisterJSON(context.Background(), strings.NewReader(compiledArtifact(t)), nil); err == nil || got != nil {
		t.Fatal("nil writer accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	cancelWriter := snapshotWriterFunc(func(context.Context, *configsnapshot.Snapshot) error {
		calls++
		return nil
	})
	if got, err := RegisterJSON(ctx, strings.NewReader(compiledArtifact(t)), cancelWriter); err == nil || got != nil {
		t.Fatal("canceled context accepted")
	}
	if calls != 0 {
		t.Fatal("canceled registration reached writer")
	}
}

func TestRegisterJSONPropagatesStoreFailure(t *testing.T) {
	want := errors.New("store unavailable")
	writer := snapshotWriterFunc(func(context.Context, *configsnapshot.Snapshot) error { return want })
	if got, err := RegisterJSON(context.Background(), strings.NewReader(compiledArtifact(t)), writer); !errors.Is(err, want) || got != nil {
		t.Fatalf("store error not preserved: got=%v err=%v", got, err)
	}
}
