package campaign

import (
	"context"
	"testing"
)

func TestProjectionRequiresCapabilities(t *testing.T) {
	got, err := ReconcileProjection(context.Background(), nil, nil, ProjectionRequest{TenantID: "tenant", Generation: 1, SnapshotVersion: "snapshot", RuntimeVersion: "runtime"})
	if err == nil || got != (ProjectionRequest{}) {
		t.Fatal("missing capabilities produced receipt")
	}
}
