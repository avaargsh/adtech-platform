# Synthetic auction benchmark

This benchmark measures the accepted in-process non-billable fixture. It
does not measure HTTP, databases, real ad traffic, or commercial throughput.
No network destination or external service is configurable.

```sh
go run ./cmd/openrtb-bench -requests 10000 -warmup 100 -workers 1 -admission 1 -dsps 3 -slots 3
go run ./cmd/openrtb-bench -requests 10000 -warmup 100 -workers 8 -admission 8 -dsps 3 -slots 24
go run ./cmd/openrtb-bench -requests 1000 -warmup 0 -workers 8 -admission 1 -slots 1 -delay-ms 20
go run ./cmd/openrtb-bench -requests 100 -warmup 0 -workers 1 -admission 1 -slots 3 -no-bid
go run ./cmd/openrtb-bench -requests 10 -warmup 0 -workers 1 -admission 1 -slots 3 -delay-ms 50 -bid-timeout-ms 10
```

Fixed worker pool, closed-loop attempts (not a controlled arrival-rate load
generator), one shared fixture and engine, distinct generated request IDs,
a warmup phase excluded from timing, and a start barrier. Wall-clock measured
time includes request construction, per-result validation and worker completion.
Per-outcome latency measures Fixture.Run, including admission and clearing.
Reports include config, Go version, OS/architecture, GOMAXPROCS, nanosecond
latencies and elapsed time. Each terminal outcome has count and nearest-rank
p50/p95/p99 (null for empty groups). Timed-out is a subset of accepted results.
A request deadline error is a separate context_error; an overall deadline
aborts the entire benchmark without publishing a partial report.

Offered QPS = attempts / elapsed seconds. Accepted QPS = (candidate +
no_fill) / elapsed seconds; this includes results marked timed_out, not
just winners. Busy and all errors are excluded. All successful results
must match the synthetic identity, scope and expected winner or no-fill
semantics; a timed-out candidate may be a lower observed valid bid.
The result distribution of concurrent timeout/overload experiments can vary.
At most 100,000 measured samples, 1,000 warmup attempts, 64 workers,
64 DSPs, 64 admission slots and 64 shared demand slots. Overall deadline
at most 120 seconds. No performance thresholds are promised.

The Go validation workflow executes five bounded scenarios, prints the
machine-readable results to its logs and checks accounting, latency order,
scope and deterministic scenario outcomes. Actual numerical measurements
are not yet captured here; use the exact accepted run logs after CI passes.

## Paired fixed versus model-backed benchmark

```sh
go run ./cmd/openrtb-model-demo export > model.json
go run ./cmd/openrtb-bench -artifact model.json -pairs 2 -requests 10000 -warmup 100 -workers 1 -admission 1 -dsps 3 -slots 3
go run ./cmd/openrtb-bench -artifact model.json -pairs 2 -requests 10000 -warmup 100 -workers 8 -admission 8 -dsps 3 -slots 24
```

Paired mode loads a canonical, bounded RTB calibrated artifact before
measurement and validates exact quote parity for every DSP against the
fixed benchmark (1,000,000 + adapter index micro-CPM). The model uses
trusted mobile/banner context, the same request floor of 1,000,000,
conversion value 100,000,000,000 nano-currency, 10000 shading BPS, and
per-DSP cap and synthetic remaining snapshot equal to the fixed quote.
If the model cannot produce the matching eligible quote, fail without
benchmarking. All DSPs use the same frozen artifact. This measures the
incremental cost of model-backed fixture execution, including per-bid
artifact consistency checks and policy evaluation, not isolated LR
arithmetic, training, model loading, or decision evidence serialization.

The same worker pool, request bytes, validation, warmup, outcome accounting
and measurement implementation are used for both modes. Each measured run
creates a separate fixture with one shared engine; repeat 1–4 pairs with
alternating order (fixed/model, model/fixed). The overall deadline covers
all pairs; total measured attempts across both modes are limited to
100,000. No-bid mode is incompatible. Each pair records both actual reports,
execution order, model and calibration digests and expected winner. Mark
comparable only when every attempt in both runs returns the validated
candidate without timeout; otherwise keep measured results but do not
infer equal-work speedup or overhead. No hard latency or QPS threshold.
The original fixed-only command is unchanged if -artifact is absent.

CI runs small serial and concurrent pairs and rejects tampered and legacy
artifacts. Actual numeric measurements are available only after CI executes.
No production or commercial performance claim.
