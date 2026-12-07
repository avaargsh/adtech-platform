package configsnapshot

import (
	"context"
	"database/sql"
	"errors"
)

// SourceDecisionFence bridges an exact observed effective receipt to a
// separate source authority. Its source CAS is monotonic, not a distributed
// transaction: the independently authoritative source head can lag control.
type SourceDecisionFence struct {
	db *sql.DB
	registry *RuntimeRegistryReader
}

func NewSourceDecisionFence(db *sql.DB, registry *RuntimeRegistryReader) (*SourceDecisionFence,error) {
	if db==nil || registry==nil || registry.db==nil { return nil,errors.New("missing source cutover authority") }
	return &SourceDecisionFence{db:db,registry:registry},nil
}

// Advance requires the explicitly expected effective generation, restores
// canonical control bytes, and independently verifies the exact installed
// source projection under a monotonic source CAS. No implicit latest target.
func (f *SourceDecisionFence) Advance(ctx context.Context,tenant string,generation,expectedSource int64) error {
	if f==nil || f.db==nil || f.registry==nil || !validID(tenant) || generation<=0 || expectedSource<0 || expectedSource>=generation {
		return errors.New("invalid source decision fence identity")
	}
	a,m,s,found,err:=f.registry.EffectiveRuntime(ctx,tenant)
	if err!=nil { return err }
	if !found || a.Generation!=generation || m==nil || s==nil { return errors.New("expected effective runtime absent or superseded") }
	tx,err:=f.db.BeginTx(ctx,&sql.TxOptions{Isolation:sql.LevelReadCommitted})
	if err!=nil { return err }
	defer tx.Rollback()
	var installed int64
	if err:=tx.QueryRowContext(ctx,"SELECT adtech_budget.advance_decision_fence($1,$2,$3,$4,$5,$6,$7)",
		tenant,generation,expectedSource,a.OperationID,s.Version(),m.Version(),s.Canonical()).Scan(&installed);err!=nil { return err }
	if installed!=generation { return errors.New("unexpected source decision fence generation") }
	if err:=tx.Commit();err!=nil { return err }
	return ctx.Err()
}
