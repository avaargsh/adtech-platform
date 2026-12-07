package main

import (
	"bytes"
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
	s, err := configsnapshot.Compile(configsnapshot.Draft{
		TenantID: "tenant-a",
		Routes: []configsnapshot.Route{{
			BidderID: "mock", CampaignID: "campaign-a", Currency: "USD",
			ContractVersion: "v1", PublisherID: "publisher-a", CreativeID: "creative-a",
			FeeBPS: 1500, TTLSeconds: 60,
		}},
	})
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

func TestRunEmitsAcknowledgementOnlyAfterRegistration(t *testing.T) {
	input := compiledArtifact(t)
	calls := 0
	writer := snapshotWriterFunc(func(_ context.Context, _ *configsnapshot.Snapshot) error {
		calls++
		return nil
	})
	var output bytes.Buffer
	if err := run(context.Background(), strings.NewReader(input), &output, writer); err != nil {
		t.Fatal(err)
	}
	var result struct {
		TenantID string `json:"tenant_id"`
		Version  string `json:"snapshot_version"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || result.TenantID != "tenant-a" || result.Status != "registered" || !strings.HasPrefix(result.Version, "sha256:") {
		t.Fatalf("unexpected registration result: calls=%d result=%+v", calls, result)
	}
}

func TestRunDoesNotEmitSuccessForInvalidArtifactOrStoreFailure(t *testing.T) {
	for name, writer := range map[string]snapshotWriterFunc{
		"store failure": func(context.Context, *configsnapshot.Snapshot) error {
			return errors.New("secret-dsn-must-not-leak")
		},
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			err := run(context.Background(), strings.NewReader(compiledArtifact(t)), &output, writer)
			if err == nil || strings.Contains(err.Error(), "secret-dsn") || output.Len() != 0 {
				t.Fatalf("unsafe failure result: err=%v output=%q", err, output.String())
			}
		})
	}
	t.Run("invalid artifact", func(t *testing.T) {
		var output bytes.Buffer
		writer := snapshotWriterFunc(func(context.Context, *configsnapshot.Snapshot) error {
			t.Fatal("invalid artifact reached writer")
			return nil
		})
		if err := run(context.Background(), strings.NewReader(`{}`), &output, writer); err == nil || output.Len() != 0 {
			t.Fatalf("invalid artifact reported success: err=%v output=%q", err, output.String())
		}
	})
}
