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
