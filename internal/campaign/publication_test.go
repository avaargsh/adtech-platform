package campaign

import (
	"context"
	"reflect"
	"testing"
)

func TestPublicationIntentRequiresDependencies(t *testing.T) {
	got, err := RequestPublication(context.Background(), nil, nil, PublicationRequest{
		TenantID: "tenant", SnapshotVersion: "version", OperationID: "operation", ExpectedGeneration: 0,
	})
	if err == nil || !reflect.DeepEqual(got, PublicationIntent{}) {
		t.Fatal("missing capabilities did not fail closed")
	}
}
