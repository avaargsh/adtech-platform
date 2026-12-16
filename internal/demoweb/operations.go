package demoweb

import (
	"context"
	"time"
)

// OperationsObservation reports point-in-time connectivity through the existing
// restricted readers. Reachability does not prove readiness or serving health.
type OperationsObservation struct {
	ObservedAt time.Time `json:"observed_at"`
	SourceDatabase string `json:"source_database"`
	ConfigReader string `json:"config_reader"`
	RuntimeReader string `json:"runtime_reader"`
}

type Probe func(context.Context) error
type OperationsReader func(context.Context) OperationsObservation

func probeStatus(parent context.Context, probe Probe) string {
	if probe == nil {
		return "not_enabled"
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	if probe(ctx) != nil || ctx.Err() != nil {
		return "unavailable"
	}
	return "reachable"
}

// ObserveOperations does not run SQL mutations, fetch container state or
// disclose driver errors. The three readings are separate, not atomic.
func ObserveOperations(ctx context.Context, source, config, runtime Probe) OperationsObservation {
	o := OperationsObservation{
		SourceDatabase: probeStatus(ctx, source),
		ConfigReader: probeStatus(ctx, config),
		RuntimeReader: probeStatus(ctx, runtime),
	}
	o.ObservedAt = time.Now().UTC()
	return o
}
