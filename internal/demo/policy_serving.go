package demo

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/avaargsh/adtech-platform/internal/configsnapshot"
	"github.com/avaargsh/adtech-platform/internal/decision"
)

// BuildFencedServingHandler is the single product-preview serving assembly.
// It builds billing independently, ACKs the actual local auction handler,
// then waits for its exact effective generation. Nothing is published or
// activated here. Source admission remains the authority on every new
// decision, including in the interval before an operator projects the epoch.
func (p *PreparedPolicyRuntime) BuildFencedServingHandler(ctx context.Context, worker string, registry *configsnapshot.RuntimeRegistryReader, acker *configsnapshot.RuntimePreparationAcker, history *decision.HistoricalReader, trader, delivery, billing *sql.DB) (http.Handler, error) {
	if p == nil || p.confirmed == nil || registry == nil || acker == nil || history == nil ||
		trader == nil || delivery == nil || billing == nil || trader == delivery || trader == billing || delivery == billing {
		return nil, errors.New("missing independent serving authorities")
	}
	c := p.config
	bounded, cancel := context.WithTimeout(ctx, c.DBTimeout)
	err := billing.PingContext(bounded)
	cancel()
	if err != nil {
		return nil, errors.New("billing database unavailable")
	}
	bill, err := policyBilling(c, billing)
	if err != nil {
		return nil, err
	}
	gate, err := NewSourceFencedEffectiveAuctionGate(c.Tenant, worker, registry, c.DBTimeout)
	if err != nil {
		return nil, err
	}
	router, err := NewSourceFencedEffectivePolicyAuctionRouter(c.Admission, history, registry, trader, delivery, gate)
	if err != nil {
		return nil, err
	}
	staged, err := p.BuildAndStageClaimedWorkerRuntime(ctx, worker, acker, trader, delivery)
	if err != nil {
		return nil, err
	}

	// Wait only for an absent/older effective receipt; authority errors,
	// conflicting or superseding generations are not silently retried.
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, c.DBTimeout)
		a, _, _, found, err := registry.EffectiveRuntime(bounded, c.Tenant)
		cancel()
		if err != nil {
			return nil, errors.New("effective configuration unavailable")
		}
		if found && a.Generation >= p.confirmed.generation {
			if !gate.matches(a, staged) {
				return nil, errors.New("effective configuration does not select this staged worker")
			}
			if err := gate.Adopt(ctx, staged); err != nil {
				return nil, err
			}
			return policyHTTP(router, bill, trader, delivery, billing), nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
