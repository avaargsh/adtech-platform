package decision

import (
	"context"
	"errors"
	"testing"
)

func TestSourceRoleRejectsUnknownAndCanceled(t *testing.T) {
	if err := requireSourceRole(context.Background(), nil, sourceRole("unknown")); err == nil {
		t.Fatal("unknown source capability accepted")
	}
	if err := requireSourceRole(context.Background(), nil, sourceFencedTrader); err == nil {
		t.Fatal("missing queryer accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, role := range []sourceRole{sourceFencedTrader, sourceAdmissionObserver, sourceAdmissionResolver} {
		if err := requireSourceRole(ctx, nil, role); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled source capability %s: %v", role, err)
		}
	}
}
