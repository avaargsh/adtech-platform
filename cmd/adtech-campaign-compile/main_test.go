package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func TestRunProducesRestorableSnapshot(t *testing.T) {
	const input = `{"format":"adtech.campaign-draft/v1","tenant_id":"tenant","campaigns":[{"campaign_id":"campaign","currency":"USD","routes":[{"bidder_id":"mock","contract_version":"v1","publisher_id":"pub","creative_id":"creative","fee_bps":0,"ttl_seconds":60}]}]}`
	var out bytes.Buffer
	if err := run(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		TenantID string          `json:"tenant_id"`
		Version  string          `json:"snapshot_version"`
		Snapshot json.RawMessage `json:"snapshot"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	s, err := configsnapshot.Restore(result.TenantID, result.Version, result.Snapshot)
	if err != nil || len(s.Routes()) != 1 || s.Routes()[0].CampaignID != "campaign" {
		t.Fatalf("invalid compiled snapshot: %v", err)
	}
	out.Reset()
	if err := run(strings.NewReader("{}"), &out); err == nil || out.Len() != 0 {
		t.Fatal("invalid input produced an artifact")
	}
	alias := strings.Replace(input, `"ttl_seconds":60`, `"ttl_ſeconds":1,"ttl_seconds":60`, 1)
	if err := run(strings.NewReader(alias), &out); err == nil || out.Len() != 0 {
		t.Fatal("ambiguous Unicode field produced an artifact")
	}
}
