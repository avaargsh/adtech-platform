package configsnapshot

import (
	"context"
	"database/sql"
	"errors"
)

// RuntimeActivation is a committed control selection for one worker and one
// desired generation. It does not attest process liveness, bind a process
// identity, authorize money movements or grant permission to serve traffic.
type RuntimeActivation struct {
	Generation int64
	WorkerID, SnapshotVersion, RuntimeVersion string
}

// RuntimeActivator uses a distinct trusted control capability, NOT the ACK
// writer, publisher, source trader or runtime reader role.
type RuntimeActivator struct { db *sql.DB }

func NewRuntimeActivator(db *sql.DB) (*RuntimeActivator, error) {
	if db == nil { return nil, errors.New("missing runtime activation database") }
	return &RuntimeActivator{db:db}, nil
}

// Activate requests exactly the supplied identity, not whatever worker or
// generation happens to be current. Canonically restore its ACK first. The
// subsequent SQL fence independently checks the same identity under the
// publication lock, so the advisory read does not authorize a stale write.
// Reader and writer pools must address the same trusted control authority.
// Retry an ambiguous commit with this identical identity, never a new one.
func (a *RuntimeActivator) Activate(ctx context.Context, reader *RuntimeRegistryReader, tenant string, expected RuntimePreparationACK) error {
	if a == nil || a.db == nil || reader == nil || !validID(tenant) ||
		expected.Generation <= 0 || !validID(expected.WorkerID) ||
		!validVersion(expected.SnapshotVersion) || !validRuntimeTarget(expected.RuntimeVersion) {
		return errors.New("invalid runtime activation identity")
	}
	ack, found, err := reader.CurrentPreparationACK(ctx, tenant, expected.WorkerID)
	if err != nil { return err }
	if !found || ack != expected { return errors.New("current exact preparation ACK missing") }
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err != nil { return err }
	defer tx.Rollback()
	var stored int64
	if err := tx.QueryRowContext(ctx, "SELECT adtech_config.activate_runtime($1,$2,$3,$4,$5)",
		tenant, expected.Generation, expected.WorkerID, expected.SnapshotVersion, expected.RuntimeVersion).Scan(&stored); err != nil {
		return err
	}
	if stored != expected.Generation { return errors.New("unexpected runtime activation generation") }
	if err := tx.Commit(); err != nil { return err }
	return ctx.Err()
}

// CurrentRuntimeActivation is an observational selection in one MVCC
// snapshot, never a lease or traffic guard. Restoring both exact documents
// rejects digest-consistent malformed content asserted by trusted SQL.
func (r *RuntimeRegistryReader) CurrentRuntimeActivation(ctx context.Context, tenant string) (RuntimeActivation, bool, error) {
	if r == nil || r.db == nil || !validID(tenant) { return RuntimeActivation{}, false, errors.New("invalid runtime activation lookup") }
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation:sql.LevelRepeatableRead,ReadOnly:true})
	if err != nil { return RuntimeActivation{}, false, err }
	defer tx.Rollback()
	var selected RuntimeActivation
	var manifestBytes, snapshotBytes []byte
	err = tx.QueryRowContext(ctx, "SELECT generation,worker_id,snapshot_version,runtime_version,manifest_bytes,snapshot_bytes FROM adtech_config.read_current_runtime_activation($1)", tenant).
		Scan(&selected.Generation, &selected.WorkerID, &selected.SnapshotVersion, &selected.RuntimeVersion, &manifestBytes, &snapshotBytes)
	if err == sql.ErrNoRows {
		if err := tx.Commit(); err != nil { return RuntimeActivation{}, false, err }
		if err := ctx.Err(); err != nil { return RuntimeActivation{}, false, err }
		return RuntimeActivation{}, false, nil
	}
	if err != nil { return RuntimeActivation{}, false, err }
	if selected.Generation <= 0 || !validID(selected.WorkerID) || !validVersion(selected.SnapshotVersion) || !validRuntimeTarget(selected.RuntimeVersion) {
		return RuntimeActivation{}, false, errors.New("invalid persisted runtime activation")
	}
	s, err := Restore(tenant, selected.SnapshotVersion, snapshotBytes)
	if err != nil { return RuntimeActivation{}, false, err }
	if _, err := RestoreRuntime(s, tenant, selected.RuntimeVersion, manifestBytes); err != nil { return RuntimeActivation{}, false, err }
	if err := tx.Commit(); err != nil { return RuntimeActivation{}, false, err }
	if err := ctx.Err(); err != nil { return RuntimeActivation{}, false, err }
	return selected, true, nil
}
