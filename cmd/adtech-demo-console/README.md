# Local read-only synthetic evidence HTTP API

This executable is for a trusted local operator only, not a public or multi-tenant API. By default it binds to IPv4 loopback `127.0.0.1:8787`. Do not publish it through a proxy, shared tunnel, or container port. Host/origin checks are not user authentication. No database credentials are returned.

With an existing trusted source database reachable from the host, supply the existing restricted preview_auditor DSN via `ADTECH_DEMO_EVIDENCE_DSN` and run:

```sh
go run ./cmd/adtech-demo-console
curl --fail http://127.0.0.1:8787/api/v1/budget
curl --fail 'http://127.0.0.1:8787/api/v1/trade?auction_id=paid&impression_id=i'
```

The default Compose preview remains portless. For an explicit local console opt-in, use the same Compose project name and both files from startup:

```sh
sh ops/preview/init-env.sh
docker compose -f compose.yaml -f compose.console.yaml build dsp
docker compose -f compose.yaml -f compose.console.yaml up -d --wait --no-build db config dsp policy reclaimer console
docker compose -f compose.yaml -f compose.console.yaml run --rm -T --no-deps configure
```

Open http://127.0.0.1:8787/ and use actual identifiers from the trusted CLI client. Only the console port is published to host loopback; database and trading ports remain private. The console listens on its dedicated container bridge and shares that network only with db. Docker administrators, local host users and bridge peers are trusted. Do not use this overlay on shared/untrusted hosts, expose it through a tunnel, or set the container listener flag on a host process. This is not authentication. The existing Evidence CLI remains available. Real browser acceptance is still required.

Both GET routes directly reuse the existing read-only PostgreSQL projections. Unknown trade keys return a successful observation with found=false; missing data is not an inferred zero. Currency and exact monetary strings follow demoview. Error responses use a stable error code, without database diagnostics. Non-GET methods, unexpected query parameters, cross-origin and cross-site requests are rejected. HTTP 503 means evidence is unavailable, not an empty successful result.

Unit tests exercise the HTTP boundary using test callbacks; the real database, server wiring and browser integration remain separate validation gates.


## Optional Campaign configuration observation API (local operator)

The default Compose console has no Campaign database capability. For a trusted local
operator running the executable with existing restricted control database
access, explicitly set both `ADTECH_CONFIG_READER_DSN` and
`ADTECH_RUNTIME_READER_DSN` in addition to `ADTECH_DEMO_EVIDENCE_DSN`.
Use separate existing restricted roles, never an administrator or publisher
credential. Do not expose these DSNs to the browser or publish control DB ports.
The default Compose network and environment remain unchanged.

GET `/api/v1/campaign/status?view=desired` or `?view=effective`.
For historical use `?view=historical&runtime_version=runtime-sha256:...`
with the exact recorded digest. The tenant is fixed to preview. Unknown or
duplicate parameters and invalid versions return 400; absent data is
200 with found:false; errors return 503 without driver details. The route
is absent (404) unless both capabilities are configured. A successful read
does not verify serving, lease or liveness and the views are not atomic.
No publish, pause, resume, rollback, or commercial financial authorization.
For a disposable, already configured preview, explicitly opt in using
`docker compose -f compose.yaml -f compose.console.yaml -f compose.campaign.yaml up -d --no-build console`
after building the current preview image and initializing the same project
with the three files. The optional overlay joins config to the existing
console_private network (no published database port) and passes only the
two restricted reader credentials to the console. The browser panel queries
one exact view on demand, clears stale evidence on errors and rejects
generations outside JavaScript's safe integer range instead of rounding.
The default overlay remains unchanged. Do not switch overlays on live data.

Browser CI exercises the three-file disposable Compose stack, compares
responses to restricted PostgreSQL queries, advances desired only after
trade completion, tests historical absence, database stop/recovery and
unchanged financial evidence. These are intended acceptance checks;
consult exact-head CI logs for actual results.
