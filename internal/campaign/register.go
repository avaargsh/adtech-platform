package campaign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
)

const MaxArtifactBytes = MaxDraftBytes + 1024

type SnapshotWriter interface {
	Put(context.Context, *configsnapshot.Snapshot) error
}

type compiledEnvelope struct {
	TenantID string          `json:"tenant_id"`
	Version  string          `json:"snapshot_version"`
	Snapshot json.RawMessage `json:"snapshot"`
}

// RestoreArtifactJSON accepts only the exact compiler envelope and restores
// the embedded canonical snapshot. The envelope is untrusted input: its
// tenant/version pair proves internal consistency, not tenant authorization.
func RestoreArtifactJSON(r io.Reader) (*configsnapshot.Snapshot, error) {
	if r == nil {
		return nil, errors.New("missing compiled campaign artifact")
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxArtifactBytes+1))
	if err != nil {
		return nil, errors.New("cannot read compiled campaign artifact")
	}
	if len(raw) == 0 || len(raw) > MaxArtifactBytes {
		return nil, errors.New("invalid compiled campaign artifact size")
	}

	check := json.NewDecoder(bytes.NewReader(raw))
	if err := inspectJSON(check, 0); err != nil {
		return nil, fmt.Errorf("invalid compiled campaign artifact: %w", err)
	}
	if _, err := check.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after compiled campaign artifact")
	}

	var input compiledEnvelope
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("invalid compiled campaign artifact: %w", err)
	}
	if input.TenantID == "" || input.Version == "" || len(input.Snapshot) == 0 {
		return nil, errors.New("compiled campaign artifact is incomplete")
	}
	snapshot, err := configsnapshot.Restore(input.TenantID, input.Version, input.Snapshot)
	if err != nil {
		return nil, fmt.Errorf("invalid compiled campaign snapshot: %w", err)
	}
	return snapshot, nil
}

// RegisterJSON stores only an immutable route-policy snapshot in the existing
// control registry. It does not publish, install, activate or change budgets.
func RegisterJSON(ctx context.Context, r io.Reader, writer SnapshotWriter) (*configsnapshot.Snapshot, error) {
	if ctx == nil {
		return nil, errors.New("missing campaign registration context")
	}
	if writer == nil {
		return nil, errors.New("missing campaign snapshot writer")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot, err := RestoreArtifactJSON(r)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := writer.Put(ctx, snapshot); err != nil {
		return nil, fmt.Errorf("register campaign snapshot: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return snapshot, nil
}
