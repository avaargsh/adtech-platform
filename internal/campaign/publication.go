package campaign

import (
	"context"
	"errors"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

// PublicationRequest has no default operation or generation. The caller
// supplies the exact registered snapshot and compare-and-set base generation.
type PublicationRequest struct {
	TenantID           string
	SnapshotVersion    string
	OperationID        string
	ExpectedGeneration int64
}

// PublicationIntent acknowledges one immutable operation, including historical
// replays. It is not a statement of the current desired or effective head.
type PublicationIntent struct {
	TenantID            string `json:"tenant_id"`
	SnapshotVersion     string `json:"snapshot_version"`
	OperationID         string `json:"operation_id"`
	ExpectedGeneration  int64  `json:"expected_generation"`
	RequestedGeneration int64  `json:"requested_generation"`
}

// RequestPublication restores a registered snapshot through the existing
// reader and delegates CAS, idempotency and durable intent to Publisher.
// It does not consume a preflight report as authority, access the source DB,
// reconcile a runtime manifest or activate a generation.
func RequestPublication(parent context.Context, reader *configsnapshot.RegistryReader, publisher *configsnapshot.Publisher, request PublicationRequest) (PublicationIntent, error) {
	if parent == nil || reader == nil || publisher == nil {
		return PublicationIntent{}, errors.New("missing publication capability")
	}
	if request.TenantID == "" || request.SnapshotVersion == "" || request.OperationID == "" || request.ExpectedGeneration < 0 {
		return PublicationIntent{}, errors.New("incomplete publication request")
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	snapshot, found, err := reader.Get(ctx, request.TenantID, request.SnapshotVersion)
	if err != nil {
		return PublicationIntent{}, errors.New("registered snapshot lookup failed")
	}
	if !found || snapshot == nil {
		return PublicationIntent{}, errors.New("registered snapshot not found")
	}
	generation, err := publisher.Request(ctx, request.OperationID, request.ExpectedGeneration, snapshot)
	if err != nil {
		// An uncertain outcome is retried only with the original operation,
		// expected generation and snapshot; never silently advance the fence.
		return PublicationIntent{}, errors.New("publication request failed")
	}
	if err := ctx.Err(); err != nil {
		return PublicationIntent{}, err
	}
	return PublicationIntent{
		TenantID:            snapshot.TenantID(),
		SnapshotVersion:     snapshot.Version(),
		OperationID:         request.OperationID,
		ExpectedGeneration:  request.ExpectedGeneration,
		RequestedGeneration: generation,
	}, nil
}
