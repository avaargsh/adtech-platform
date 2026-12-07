package campaign

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

const fixture = `{"format":"adtech.campaign-draft/v1","tenant_id":"tenant-a","campaigns":[{"campaign_id":"c1","currency":"USD","routes":[{"bidder_id":"b2","contract_version":"v1","publisher_id":"p","creative_id":"x","fee_bps":0,"ttl_seconds":60}]},{"campaign_id":"c2","currency":"EUR","routes":[{"bidder_id":"b1","contract_version":"v1","publisher_id":"p","creative_id":"x","fee_bps":1500,"ttl_seconds":30}]}]}`

func TestCompileMatchesExistingSnapshot(t *testing.T) {
	s, err := CompileJSON(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	want, err := configsnapshot.Compile(configsnapshot.Draft{TenantID: "tenant-a", Routes: []configsnapshot.Route{
		{BidderID: "b1", CampaignID: "c2", Currency: "EUR", ContractVersion: "v1", PublisherID: "p", CreativeID: "x", FeeBPS: 1500, TTLSeconds: 30},
		{BidderID: "b2", CampaignID: "c1", Currency: "USD", ContractVersion: "v1", PublisherID: "p", CreativeID: "x", FeeBPS: 0, TTLSeconds: 60},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.Canonical(), want.Canonical()) || s.Version() != want.Version() {
		t.Fatalf("campaign draft changed snapshot identity: %s != %s", s.Version(), want.Version())
	}
	if _, err := configsnapshot.Restore(s.TenantID(), s.Version(), s.Canonical()); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Campaigns []json.RawMessage `json:"campaigns"`
	}
	if err := json.Unmarshal([]byte(fixture), &d); err != nil {
		t.Fatal(err)
	}
	input := `{"format":"adtech.campaign-draft/v1","tenant_id":"tenant-a","campaigns":[` + string(d.Campaigns[1]) + "," + string(d.Campaigns[0]) + "]}"
	reordered, err := CompileJSON(strings.NewReader(input))
	if err != nil || reordered.Version() != s.Version() {
		t.Fatalf("reordered input changed identity: %v", err)
	}
}

func TestRejectAmbiguousAndInvalidCampaigns(t *testing.T) {
	cases := map[string]string{
		"wrong format":                      strings.Replace(fixture, "campaign-draft/v1", "campaign-draft/v2", 1),
		"duplicate campaign id":             strings.Replace(fixture, "\"c2\"", "\"c1\"", 1),
		"duplicate bidder across campaigns": strings.Replace(fixture, "\"b1\"", "\"b2\"", 1),
		"empty campaign list":               `{"format":"adtech.campaign-draft/v1","tenant_id":"t","campaigns":[]}`,
		"empty routes":                      strings.Replace(fixture, `"routes":[{"bidder_id":"b2","contract_version":"v1","publisher_id":"p","creative_id":"x","fee_bps":0,"ttl_seconds":60}]`, `"routes":[]`, 1),
		"unknown budget field":              strings.Replace(fixture, `"campaign_id":"c1"`, `"campaign_id":"c1","budget_nano":100`, 1),
		"unknown route field":               strings.Replace(fixture, `"bidder_id":"b2"`, `"bidder_id":"b2","campaign_id":"other"`, 1),
		"duplicate tenant":                  strings.Replace(fixture, `"tenant_id":"tenant-a"`, `"tenant_id":"tenant-b","tenant_id":"tenant-a"`, 1),
		"unicode fee alias":                 strings.Replace(fixture, `"fee_bps":0`, `"fee_bpſ":100,"fee_bps":0`, 1),
		"escaped Unicode ttl alias":         strings.Replace(fixture, `"ttl_seconds":60`, `"ttl_\u017feconds":1,"ttl_seconds":60`, 1),
		"single Unicode routes alias":       strings.Replace(fixture, `"routes"`, `"routeſ"`, 1),
		"duplicate fee alias":               strings.Replace(fixture, `"fee_bps":0`, `"FEE_BPS":100,"fee_bps":0`, 1),
		"duplicate campaign field":          strings.Replace(fixture, `"campaign_id":"c1"`, `"campaign_id":"other","campaign_id":"c1"`, 1),
		"missing fee":                       strings.Replace(fixture, `"fee_bps":0,`, "", 1),
		"null fee":                          strings.Replace(fixture, `"fee_bps":0`, `"fee_bps":null`, 1),
		"missing ttl":                       strings.Replace(fixture, `,"ttl_seconds":60`, "", 1),
		"invalid fee":                       strings.Replace(fixture, `"fee_bps":0`, `"fee_bps":10001`, 1),
		"invalid currency":                  strings.Replace(fixture, `"USD"`, `"usd"`, 1),
		"invalid identity":                  strings.Replace(fixture, `"c1"`, `"c 1"`, 1),
		"trailing input":                    fixture + " {}",
		"too large":                         strings.Repeat(" ", MaxDraftBytes+1) + fixture,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if s, err := CompileJSON(strings.NewReader(input)); err == nil || s != nil {
				t.Fatalf("accepted invalid draft")
			}
		})
	}
}

func TestRouteCountBound(t *testing.T) {
	routes := make([]map[string]any, configsnapshot.MaxRoutes+1)
	for i := range routes {
		routes[i] = map[string]any{"bidder_id": "b" + strings.Repeat("x", i), "contract_version": "v1", "publisher_id": "p", "creative_id": "x", "fee_bps": 0, "ttl_seconds": 60}
	}
	input, err := json.Marshal(map[string]any{"format": "adtech.campaign-draft/v1", "tenant_id": "t", "campaigns": []any{map[string]any{"campaign_id": "c", "currency": "USD", "routes": routes}}})
	if err != nil {
		t.Fatal(err)
	}
	if s, err := CompileJSON(bytes.NewReader(input)); err == nil || s != nil {
		t.Fatal("accepted too many routes")
	}
}

func TestCompileAcceptsEscapedCanonicalField(t *testing.T) {
	want, err := CompileJSON(strings.NewReader(fixture))
	if err != nil {
		t.Fatal(err)
	}
	got, err := CompileJSON(strings.NewReader(strings.Replace(fixture, `"ttl_seconds"`, `"\u0074tl_seconds"`, 1)))
	if err != nil || got.Version() != want.Version() {
		t.Fatalf("escaped canonical field changed snapshot: %v", err)
	}
}
