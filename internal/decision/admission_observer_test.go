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
		{"sealed stale", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 3, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, true},
		{"current seal", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 4, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: runtime}, false},
		{"seal without claim", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, DecisionRuntime: runtime}, false},
		{"seal wrong runtime", AdmissionObservation{State: AdmissionSealedNoDelivery, SourceGeneration: 4, ClaimGeneration: 3, ClaimedAt: claimAt, ClaimRuntime: runtime, DecisionRuntime: "legacy-v1"}, false},
		{"no timestamp", AdmissionObservation{State: AdmissionUnresolvedCurrent, SourceGeneration: 4, ClaimGeneration: 4, ClaimRuntime: runtime}, false},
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
