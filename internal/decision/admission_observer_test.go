package decision

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/avaargsh/adtech-platform/internal/auction"
)

func TestAdmissionObservationShape(t *testing.T) {
	runtime := "runtime-sha256:" + strings.Repeat("a", 64)
	claimAt := time.Unix(123, 0).UTC()
	for _, tc := range []struct {
		name string
		got  AdmissionObservation
		want bool
	}{
		{"zero is unknown", AdmissionObservation{}, false},
		{"absent epoch", AdmissionObservation{State: AdmissionAbsent}, true},
		{"absent key", AdmissionObservation{State: AdmissionAbsent, SourceGeneration: 4}, true},
		{"legacy committed", AdmissionObservation{State: AdmissionCommittedNoFill, DecisionRuntime: "legacy-v1"}, true},
		{"current", AdmissionObservation{State: AdmissionUnresolvedCurrent, SourceGeneration: 4, ClaimGeneration: 4, ClaimedAt: claimAt, ClaimRuntime: runtime}, true},
		{"stale", AdmissionObservation{State: AdmissionUnresolvedStale, SourceGeneration: 4, ClaimGeneration: 3, ClaimedAt: claimAt, ClaimRuntime: runtime}, true},
		{"committed old", AdmissionObservation{State: AdmissionCommittedWinner, SourceGeneration: 4, ClaimGeneration: 3, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, true},
		{"sealed pinned generation", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 1, ClosedGeneration: 2, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, true},
		{"seal without claim", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClosedGeneration: 2, DecisionRuntime: runtime}, false},
		{"sealed without closed generation", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 1, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, false},
		{"seal future generation", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 1, ClosedGeneration: 5, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, false},
		{"seal same generation", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 1, ClosedGeneration: 1, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, false},
		{"normal no-fill cannot carry seal", AdmissionObservation{State: AdmissionCommittedNoFill, SourceGeneration: 4, ClaimGeneration: 1, ClosedGeneration: 2, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, false},
		{"seal mismatched runtime", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 1, ClosedGeneration: 2, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: "wrong"}, false},
		{"legacy current unknown timestamp", AdmissionObservation{State: AdmissionUnresolvedCurrent, SourceGeneration: 4, ClaimGeneration: 4, ClaimRuntime: runtime}, true},
		{"legacy stale unknown timestamp", AdmissionObservation{State: AdmissionUnresolvedStale, SourceGeneration: 4, ClaimGeneration: 3, ClaimRuntime: runtime}, true},
		{"legacy seal unknown timestamp", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 1, ClosedGeneration: 2, ClaimRuntime: runtime, DecisionRuntime: runtime}, true},
		{"wrong generation", AdmissionObservation{State: AdmissionUnresolvedStale, SourceGeneration: 4, ClaimGeneration: 4, ClaimedAt: claimAt, ClaimRuntime: runtime}, false},
		{"future claim", AdmissionObservation{State: AdmissionUnresolvedCurrent, SourceGeneration: 4, ClaimGeneration: 5, ClaimedAt: claimAt, ClaimRuntime: runtime}, false},
		{"absent with claim", AdmissionObservation{State: AdmissionAbsent, SourceGeneration: 4, ClaimGeneration: 3, ClaimedAt: claimAt, ClaimRuntime: runtime}, false},
		{"committed without runtime", AdmissionObservation{State: AdmissionCommittedWinner}, false},
		{"mismatched runtime", AdmissionObservation{State: AdmissionCommittedNoFill, SourceGeneration: 4, ClaimGeneration: 3, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: "different"}, false},
		{"unresolved with decision", AdmissionObservation{State: AdmissionUnresolvedCurrent, SourceGeneration: 4, ClaimGeneration: 4, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got.valid() != tc.want {
				t.Fatalf("valid=%v want %v: %+v", tc.got.valid(), tc.want, tc.got)
			}
		})
	}
}

func TestAdmissionObserverNilAndRequestValidation(t *testing.T) {
	ctx := context.Background()
	if got, err := NewAdmissionObserver(ctx, nil, "tenant"); err == nil || got != nil {
		t.Fatal("nil observer pool accepted")
	}
	var observer *AdmissionObserver
	if got, err := observer.Lookup(ctx, "a", "i", auction.Request{Currency: "USD"}); err == nil || got.State != "" {
		t.Fatal("nil observer produced authoritative result")
	}
	if got, err := observer.OldestUnresolved(ctx, time.Now(), 1); err == nil || got != nil {
		t.Fatal("nil observer produced backlog")
	}
	if validObservationRequest("a", "i", auction.Request{Currency: "usd"}) ||
		validObservationRequest("a", "i", auction.Request{Currency: "USD", Floor: -1}) ||
		validObservationRequest(" a", "i", auction.Request{Currency: "USD"}) ||
		!validObservationRequest("a", "i", auction.Request{Currency: "USD"}) {
		t.Fatal("invalid normalized request contract")
	}
}
