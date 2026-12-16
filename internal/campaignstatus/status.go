// Package campaignstatus provides read-only canonical configuration observations.
package campaignstatus

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

type Observation struct {
	TenantID        string   `json:"tenant_id"`
	View            string   `json:"view"`
	Found           bool     `json:"found"`
	Generation      int64    `json:"generation,omitempty"`
	SnapshotVersion string   `json:"snapshot_version,omitempty"`
	RuntimeVersion  string   `json:"runtime_version,omitempty"`
	WorkerIDs       []string `json:"worker_ids,omitempty"`
	ServingVerified bool     `json:"serving_verified"`
	RequestedRuntimeVersion string `json:"requested_runtime_version,omitempty"`
	Routes []configsnapshot.Route `json:"routes,omitempty"`
}

// Historical lookups name an immutable runtime manifest, not a snapshot or
// generation. Reject invalid syntax before opening a database connection.
func ValidHistoricalVersion(version string) bool {
	const prefix = "runtime-sha256:"
	if !strings.HasPrefix(version, prefix) || len(version) != len(prefix)+64 {
		return false
	}
	for _, c := range version[len(prefix):] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidQuery validates the exact requested view before any database read.
func ValidQuery(view, runtimeVersion string) bool {
	switch view {
	case "desired", "effective":
		return runtimeVersion == ""
	case "historical":
		return ValidHistoricalVersion(runtimeVersion)
	default:
		return false
	}
}

// Read uses the caller's selected restricted database capability. It does not
// own the connection or assert worker liveness. Desired and effective are
// independent observations, never an atomic cross-view read.
func Read(ctx context.Context, db *sql.DB, tenant, view, runtimeVersion string) (Observation, error) {
	if db == nil || tenant == "" || !ValidQuery(view, runtimeVersion) {
		return Observation{}, fmt.Errorf("invalid configuration observation request")
	}
	if err := ctx.Err(); err != nil {
		return Observation{}, err
	}
	o, err := readCanonical(ctx, db, tenant, view, runtimeVersion)
	if err != nil {
		return Observation{}, err
	}
	if err := ctx.Err(); err != nil {
		return Observation{}, err
	}
	o.TenantID, o.View, o.ServingVerified = tenant, view, false
	if view == "historical" {
		o.RequestedRuntimeVersion = runtimeVersion
	}
	return o, nil
}

func readCanonical(ctx context.Context, db *sql.DB, tenant, view, runtimeVersion string) (Observation, error) {
	switch view {
	case "desired":
		reader, err := configsnapshot.NewRegistryReader(db)
		if err != nil {
			return Observation{}, err
		}
		generation, snapshot, found, err := reader.Desired(ctx, tenant)
		if err != nil || !found {
			return Observation{}, err
		}
		return Observation{Found: true, Generation: generation, SnapshotVersion: snapshot.Version()}, nil
	case "effective":
		reader, err := configsnapshot.NewRuntimeRegistryReader(db)
		if err != nil {
			return Observation{}, err
		}
		a, _, _, found, err := reader.EffectiveRuntime(ctx, tenant)
		if err != nil || !found {
			return Observation{}, err
		}
		return Observation{Found: true, Generation: a.Generation, SnapshotVersion: a.SnapshotVersion, RuntimeVersion: a.RuntimeVersion, WorkerIDs: a.WorkerIDs}, nil
	case "historical":
		reader, err := configsnapshot.NewRuntimeRegistryReader(db)
		if err != nil {
			return Observation{}, err
		}
		manifest, snapshot, found, err := reader.Get(ctx, tenant, runtimeVersion)
		if err != nil || !found {
			return Observation{}, err
		}
		if manifest == nil || snapshot == nil || manifest.TenantID() != tenant || snapshot.TenantID() != tenant || manifest.Version() != runtimeVersion {
			return Observation{}, fmt.Errorf("historical configuration identity mismatch")
		}
		return Observation{Found: true, RuntimeVersion: manifest.Version(), SnapshotVersion: snapshot.Version(), Routes: snapshot.Routes()}, nil
	default:
		return Observation{}, fmt.Errorf("invalid status view")
	}
}

