# OpenRTB synthetic auction demo

Run one offline, non-billable auction with three mock DSPs, no network,
database, creative serving or financial authorization.

```sh
go run ./cmd/openrtb-demo -sample
go test -v ./internal/openrtbdemo ./cmd/openrtb-demo
go test -race ./internal/openrtbdemo ./cmd/openrtb-demo
```

Expected sample output (not a captured test result):

```json
{"status":"CANDIDATE","non_billable":true,"auction_id":"auction-1","impression_id":"imp-1","currency":"USD","timed_out":false,"winner":{"adapter_id":"dsp-b","bid_id":"bid-b","price_micro_cpm":2300000}}
```

Without -sample the command reads one request from stdin with a 16 KiB
input limit and exits nonzero on an invalid request. The configured
currency is USD, banner 300x250; DSP A quotes 1.50 CPM, B 2.30 CPM and C
returns 204. Only the negotiated non-billable OpenRTB profile is accepted.
Every normal mock response passes through the real encoder and decoder;
explicit wire overrides are available only through fixture configuration
for protocol rejection tests. The winning adapter identity is configured,
not taken from untrusted wire data.

Each Fixture snapshots configuration and owns one shared demand.Engine.
Concurrent invocation admission is bounded and fails fast; bid concurrency
is separately bounded by that engine. The request deadline is calculated
from invocation start and checked before returning a result. A parent or
request deadline error produces no candidate. A shorter engine timeout may
return observed bids with timed_out=true; no deterministic outcome is
promised for scheduling-dependent timeouts. Fixed dimensions are negotiated
before Query; the mock uses its configured bid window for response shape
validation, not a reconstructed request deadline.

This is an in-process integration fixture, not a second trading gateway.
Do not forward results to delivery or billing paths. No real traffic,
financial writes, or performance claims. The CLI reads stdin before
starting the auction deadline; external stream timeouts are out of scope.

### Model-backed fixture scenario (synthetic only)

The Go fixture also accepts a `Scenario.Model` configured with a value-copy of an existing `predict.RTBCalibratedArtifact`, a trusted synthetic `Device`, a bid ID and bounded conversion-value, bid-cap, budget-snapshot and shading inputs. It is mutually exclusive with a fixed quote or wire override. USD and the existing banner-only profile are required. The request floor is taken from the normalized auction, while device is explicit fixture configuration, not inferred from an unrecognized wire field. The same Platt-calibrated RTB scoring and integer bid policy are reused; no training happens inside the bidder. Non-eligible proposals become no-bid, and eligible proposals pass through the existing response codec and demand engine. Model fingerprints check consistency, not authenticity. This is not the calibration-selection gate, an artifact-loading CLI, or financial authorization. The sample CLI remains fixed-price. Run `go test -v ./algorithms/addecision ./internal/openrtbdemo` to exercise the model scenario.


### Observed auction trace (opt-in)

Run the same fixture once with `go run ./cmd/openrtb-demo -sample -trace`.
The versionless legacy result remains the default. The trace includes the
normalized floor, eligible quotes observed by the existing demand engine in
adapter-ID order, the actual clearing result, and elapsed in-process
nanoseconds. Prices remain integer micro-CPM, not billable amounts.

Reasons are FIRST_PRICE_WINNER, NO_ELIGIBLE_BID_OBSERVED,
PARTIAL_TIMEOUT_WINNER or PARTIAL_TIMEOUT_NO_ELIGIBLE_BID. An omitted quote
does not prove an explicit no-bid, below-floor response, or bidder error;
per-adapter rejection details are not retained by the demand engine.
Request/parent cancellation yields an error rather than trace evidence.
The trace is synthetic, non-billable, and must never be joined to a ledger
as proof of an actual financial trade. No persistent history is added.
