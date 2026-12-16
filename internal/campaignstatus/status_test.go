package campaignstatus

import (
	"context"
	"strings"
	"testing"
)

func TestQueryContract(t *testing.T) {
	version := "runtime-sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		view, version string
		want bool
	}{
		{"desired", "", true}, {"effective", "", true}, {"historical", version, true},
		{"", "", false}, {"serving", "", false}, {"historical", "", false},
		{"desired", version, false}, {"effective", version, false},
		{"historical", "runtime-sha256:" + strings.Repeat("A", 64), false},
		{"historical", version + "\n", false},
	} {
		if got := ValidQuery(tc.view, tc.version); got != tc.want {
			t.Errorf("view=%q version=%q: got %v want %v", tc.view, tc.version, got, tc.want)
		}
	}
}

func TestReadRejectsInvalidQueryOrMissingCapability(t *testing.T) {
	for _, view := range []string{"desired", "effective", "historical", "serving"} {
		got, err := Read(context.Background(), nil, "preview", view, "")
		if err == nil || got.Found || got.ServingVerified {
			t.Fatalf("view=%q: returned evidence without capability: %+v err=%v", view, got, err)
		}
	}
}
