# Local read-only synthetic evidence HTTP API

This executable is for a trusted local operator only, not a public or multi-tenant API. It binds exclusively to IPv4 loopback `127.0.0.1:8787`. Do not publish it through a proxy, shared tunnel, or container port. Host/origin checks are not user authentication. No database credentials are returned.

With an existing trusted source database reachable from the host, supply the existing restricted preview_auditor DSN via `ADTECH_DEMO_EVIDENCE_DSN` and run:

```sh
go run ./cmd/adtech-demo-console
curl --fail http://127.0.0.1:8787/api/v1/budget
curl --fail 'http://127.0.0.1:8787/api/v1/trade?auction_id=paid&impression_id=i'
```

The default Compose preview does not publish PostgreSQL; this host entry point is not yet connected to that default topology. The existing Evidence CLI remains the Compose tool. No new database port, web console, or browser acceptance is included in this slice.

Both GET routes directly reuse the existing read-only PostgreSQL projections. Unknown trade keys return a successful observation with found=false; missing data is not an inferred zero. Currency and exact monetary strings follow demoview. Error responses use a stable error code, without database diagnostics. Non-GET methods, unexpected query parameters, cross-origin and cross-site requests are rejected. HTTP 503 means evidence is unavailable, not an empty successful result.

Unit tests exercise the HTTP boundary using test callbacks; the real database, server wiring and browser integration remain separate validation gates.
