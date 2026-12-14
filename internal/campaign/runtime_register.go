package campaign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

const MaxRuntimeArtifactBytes = configsnapshot.MaxRuntimeBytes + 1024

type RuntimeSnapshotReader interface {
	Get(context.Context, string, string) (*configsnapshot.Snapshot, bool, error)
}

type RuntimeManifestWriter interface {
	Put(context.Context, *configsnapshot.RuntimeManifest, *configsnapshot.Snapshot) error
}

type runtimeEnvelope struct {
	TenantID string `json:"tenant_id"`
	SnapshotVersion string `json:"snapshot_version"`
	RuntimeVersion string `json:"runtime_version"`
	RuntimeManifest json.RawMessage `json:"runtime_manifest"`
}

// RegisterRuntimeJSON restores the exact artifact against a registered immutable
// snapshot and externally supplied identities. The trusted registry capabilities
// must address the same control database. No publication or activation occurs.
func RegisterRuntimeJSON(ctx context.Context, in io.Reader, tenant, snapshotVersion, runtimeVersion string, reader RuntimeSnapshotReader, writer RuntimeManifestWriter) (*configsnapshot.RuntimeManifest, error) {
	if ctx == nil || in == nil || reader == nil || writer == nil ||
		tenant == "" || snapshotVersion == "" || runtimeVersion == "" {
		return nil, errors.New("missing runtime registration input")
	}
	if err := ctx.Err(); err != nil { return nil, err }
	raw, err := io.ReadAll(io.LimitReader(in, MaxRuntimeArtifactBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > MaxRuntimeArtifactBytes {
		return nil, errors.New("invalid runtime artifact size or read")
	}
	check := json.NewDecoder(bytes.NewReader(raw))
	check.UseNumber()
	if err := inspectJSON(check, 0); err != nil {
		return nil, errors.New("invalid runtime artifact fields")
	}
	if _, err := check.Token(); err != io.EOF {
		return nil, errors.New("unexpected runtime artifact data")
	}
	var e runtimeEnvelope
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&e); err != nil ||
		e.TenantID != tenant || e.SnapshotVersion != snapshotVersion ||
		e.RuntimeVersion != runtimeVersion || len(e.RuntimeManifest) == 0 {
		return nil, errors.New("runtime artifact identity mismatch")
	}
	s, found, err := reader.Get(ctx, tenant, snapshotVersion)
	if err != nil { return nil, errors.New("registered snapshot lookup failed") }
	if !found || s == nil || s.TenantID() != tenant || s.Version() != snapshotVersion {
		return nil, errors.New("exact registered snapshot unavailable")
	}
	m, err := configsnapshot.RestoreRuntime(s, tenant, runtimeVersion, e.RuntimeManifest)
	if err != nil { return nil, errors.New("runtime manifest restore failed") }
	if err := ctx.Err(); err != nil { return nil, err }
	if err := writer.Put(ctx, m, s); err != nil {
		return nil, errors.New("runtime registration failed or outcome uncertain")
	}
	if err := ctx.Err(); err != nil { return nil, err }
	return m, nil
}
