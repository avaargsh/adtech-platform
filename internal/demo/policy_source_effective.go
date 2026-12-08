package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/avaargsh/adtech-platform/internal/adapters/httpdsp"
	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
	"github.com/avaargsh/adtech-platform/internal/demand"
	"github.com/avaargsh/adtech-platform/internal/gateway"
	"github.com/avaargsh/adtech-platform/internal/policyservice"
	"github.com/avaargsh/adtech-platform/internal/reservation"
)

// ProjectEffectiveSourceEpoch copies the exact independently read effective
// receipt to the source-local CAS. The operator supplies the expected target
// and predecessor, never the runtime digest or selected worker set.
// No activation, implicit retry, or distributed transaction is performed.
// Control may advance after the read; the source fences only its own epoch.
func ProjectEffectiveSourceEpoch(ctx context.Context, tenant string, target, previous int64, registry *configsnapshot.RuntimeRegistryReader, projector *decision.EpochProjector) error {
	if tenant == "" || target <= previous || previous < 0 || registry == nil || projector == nil {
		return errors.New("invalid effective source projection authority")
	}
	a, m, s, found, err := registry.EffectiveRuntime(ctx, tenant)
	if err != nil {
		return err
	}
	if !found || m == nil || s == nil || a.Generation != target || a.RuntimeVersion != m.Version() || a.SnapshotVersion != s.Version() {
		return errors.New("effective source projection receipt mismatch")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return projector.Project(ctx, decision.SourceEpoch{
		Tenant: tenant, Runtime: a.RuntimeVersion, Snapshot: a.SnapshotVersion,
		Generation: a.Generation, Expected: previous, OperationID: a.OperationID, Canonical: s.Canonical(), Workers: append([]string(nil), a.WorkerIDs...),
	})
}

// BuildAndStageClaimedWorkerRuntime constructs an auction-only handler
// from the exact confirmed manifest. It ACKs only after successful build;
// it never invokes legacy PolicyTrading, projects an epoch or activates.
// Worker identity and correctly provisioned independent pools are trusted
// synthetic deployment inputs, not authentication or a worker lease.
func (p *PreparedPolicyRuntime) BuildAndStageClaimedWorkerRuntime(ctx context.Context, worker string, acker *configsnapshot.RuntimePreparationAcker, trader, delivery *sql.DB) (*StagedWorkerRuntime, error) {
	return p.buildAndStageSourceWorkerRuntime(ctx, worker, nil, acker, trader, delivery)
}

// BuildAndStageLeasedWorkerRuntime is the explicit source20 path. Its ACK
// means prepared, not live: the operator still enables the tenant and
// projects the lease. Both source writes check the bound login and lease.
func (p *PreparedPolicyRuntime) BuildAndStageLeasedWorkerRuntime(ctx context.Context, key configsnapshot.WorkerLeaseKey, acker *configsnapshot.RuntimePreparationAcker, trader, delivery *sql.DB) (*StagedWorkerRuntime, error) {
	return p.buildAndStageSourceWorkerRuntime(ctx, key.WorkerID, &key, acker, trader, delivery)
}
func (p *PreparedPolicyRuntime) buildAndStageSourceWorkerRuntime(ctx context.Context, worker string, key *configsnapshot.WorkerLeaseKey, acker *configsnapshot.RuntimePreparationAcker, trader, delivery *sql.DB) (*StagedWorkerRuntime, error) {

	if p == nil || p.confirmed == nil || acker == nil || trader == nil || delivery == nil || trader == delivery {
		return nil, errors.New("missing claimed runtime authority")
	}
	c, identity := p.config, *p.confirmed
	if err := c.validate(); err != nil {
		return nil, err
	}
	if c.Tenant != identity.tenant || c.Version != identity.runtimeVersion || (key != nil && (key.TenantID != identity.tenant || key.Generation != identity.generation || key.WorkerID != worker)) {
		return nil, errors.New("claimed runtime confirmation mismatch")
	}
	for _, db := range []*sql.DB{trader, delivery} {
		ping, cancel := context.WithTimeout(ctx, c.DBTimeout)
		err := db.PingContext(ping)
		cancel()
		if err != nil {
			return nil, errors.New("claimed runtime database unavailable")
		}
	}
	bounded, cancel := context.WithTimeout(ctx, c.DBTimeout)
	var roleErr error
	if key == nil {
		roleErr = decision.RequireFencedTrader(bounded, trader)
	} else {
		roleErr = decision.RequireLeasedTrader(bounded, trader)
	}
	cancel()
	if roleErr != nil {
		return nil, roleErr
	}
	var first *decision.FencedStore
	var err error
	var leaseID string
	if key == nil {
		first, err = decision.NewFencedStore(trader, c.Tenant, identity.generation, c.Version, worker)
	} else {
		first, err = decision.NewLeasedFencedStore(trader, *key, c.Version)
		leaseID = key.LeaseID
	}
	if err != nil {
		return nil, err
	}
	funds, err := reservation.NewCanonical(trader)
	if err != nil {
		return nil, err
	}
	auth, err := policyservice.NewDelivery(delivery)
	if err != nil {
		return nil, err
	}
	dsp, err := httpdsp.New(c.Endpoint, c.DemandTimeout)
	if err != nil {
		return nil, err
	}
	engine, err := demand.New(c.Fanout, c.DemandTimeout, []demand.Adapter{{ID: "mock", Bidder: dsp}})
	if err != nil {
		return nil, err
	}
	h, err := gateway.NewFencedPolicyDelivery(engine, c.Admission, funds, first, auth, map[string]gateway.Route{
		"mock": {TenantID: c.Tenant, CampaignID: c.Campaign, ContractVersion: c.Contract, Currency: c.Currency},
	}, c.Tenant, c.Version, c.DBTimeout)
	if err != nil {
		return nil, err
	}
	if err := acker.Record(ctx, identity.tenant, identity.generation, worker, identity.snapshotVersion, identity.runtimeVersion); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &StagedWorkerRuntime{identity: identity, worker: worker, handler: h, sourceFenced: true, leaseID: leaseID}, nil
}

// NewSourceFencedEffectiveAuctionGate accepts only stages constructed with
// the source claim/commit path. No legacy stage can be adopted by this gate.
func NewSourceFencedEffectiveAuctionGate(tenant, worker string, registry *configsnapshot.RuntimeRegistryReader, timeout time.Duration) (*EffectiveAuctionGate, error) {
	g, err := NewEffectiveAuctionGate(tenant, worker, registry, timeout)
	if err != nil {
		return nil, err
	}
	g.sourceFenced = true
	return g, nil
}

// NewSourceFencedEffectivePolicyAuctionRouter keeps committed history first,
// even during control/source cutover. Only clean absence reaches the
// claimed effective worker. No alternate first selector or legacy fallback.
func NewSourceFencedEffectivePolicyAuctionRouter(limit int, history *decision.HistoricalReader, registry *configsnapshot.RuntimeRegistryReader, trader, delivery *sql.DB, gate *EffectiveAuctionGate) (http.Handler, error) {
	if gate == nil || !gate.sourceFenced || gate.read == nil || gate.tenant == "" || gate.worker == "" || gate.timeout <= 0 {
		return nil, errors.New("source-fenced effective gate required")
	}
	return newSyntheticPolicyAuctionRouter(limit, gate.tenant, history, registry, trader, delivery, func(ctx context.Context, _ demand.Request) (http.Handler, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return gate, nil
	}, true)
}
