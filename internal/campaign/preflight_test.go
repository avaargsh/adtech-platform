package campaign

import (
	"context"
	"reflect"
	"testing"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

func preflightFixture(t *testing.T, tenant string, campaigns ...string) *configsnapshot.Snapshot {
	t.Helper()
	routes := make([]configsnapshot.Route, 0, len(campaigns))
	for i, id := range campaigns {
		routes = append(routes, configsnapshot.Route{
			BidderID: string(rune('a' + i)), CampaignID: id, Currency: "USD",
			ContractVersion: "v1", PublisherID: "pub", CreativeID: "creative",
			FeeBPS: 0, TTLSeconds: 60,
		})
	}
	s, err := configsnapshot.Compile(configsnapshot.Draft{TenantID: tenant, Routes: routes})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPreflightRequiredAccounts(t *testing.T) {
	s := preflightFixture(t, "tenant", "z", "a", "z")
	want := []AccountCheck{{CampaignID: "a", Currency: "USD"}, {CampaignID: "z", Currency: "USD"}}
	if got := requiredAccounts(s); !reflect.DeepEqual(got, want) {
		t.Fatalf("checks = %#v; want %#v", got, want)
	}
}

func TestPreflightMissingDependency(t *testing.T) {
	r, err := Preflight(context.Background(), nil, nil, "tenant", "version")
	if err == nil || !reflect.DeepEqual(r, PreflightReport{}) {
		t.Fatal("missing dependency did not fail closed")
	}
}
