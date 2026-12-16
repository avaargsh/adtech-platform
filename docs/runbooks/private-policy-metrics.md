# Private policy runtime metrics

The synthetic policy service exposes GET /metrics on its existing loopback-only listener. No new listening address or published port. Scrape from a trusted process in the same namespace. The endpoint uses Prometheus text exposition 0.0.4 and does not query or mutate financial tables.

| Metric | Type | Fixed labels |
|---|---|---|
| adtech_http_requests_total | counter | route, outcome |
| adtech_http_in_flight | gauge | route |
| adtech_http_request_duration_seconds | histogram | route |
| adtech_db_open_connections | gauge | pool |
| adtech_db_in_use_connections | gauge | pool |
| adtech_db_idle_connections | gauge | pool |
| adtech_db_connection_waits_total | counter | pool |
| adtech_db_connection_wait_seconds_total | counter | pool |

Routes: auction, impression. Outcomes: 2xx, 4xx, 5xx, other, aborted. Pools: trader, delivery, billing. No request IDs, tenant IDs, credentials, raw paths, signatures, or payloads as labels. Unknown paths and metrics scrapes are not counted.

Latency measures handler elapsed time, including rejected and aborted calls, not client round-trip time. The histogram has cumulative buckets 5/10/25/50/100/250/1000/5000 ms and +Inf. In-flight includes requests before application admission; it is not the admitted-request count. HTTP 2xx does not prove an impression was physically displayed, distinguish NO_FILL from a grant, or measure unique charges. All counters are process-local and reset on restart. Pool gauges are instantaneous samples; use the database ledger and reconciliation queries for financial truth.

Example PromQL for a future trusted scraper:

```promql
sum by (route) (rate(adtech_http_requests_total[5m]))
sum by (route) (rate(adtech_http_requests_total{outcome="5xx"}[5m]))
histogram_quantile(0.99, sum by (route, le) (rate(adtech_http_request_duration_seconds_bucket[5m])))
```

Compose smoke checks metrics after restarting the policy container, including successful exact replay, unsigned request rejection, billing response counts and all three pool series. The optional preview monitoring profile now provides Prometheus scraping both private endpoints; Grafana and the financial balance exporter remain outside this change. Do not expose the synthetic runtime to external traffic.

## Reclaimer and optional Prometheus

The worker supports `-metrics-listen 127.0.0.1:9091` (disabled by default). The preview shares the DSP network namespace to allow loopback scraping, so all processes joining that namespace must remain trusted.

- `adtech_reclaim_sweeps_total{outcome="success|incomplete"}`: completed sweep attempts, including empty successful sweeps.
- `adtech_reclaim_candidates_total{outcome="listed|released|skipped|failed"}`: observed candidate counts, not unique fund transitions.
- `adtech_reclaim_sweep_duration_seconds`: elapsed sweep histogram.
- `adtech_reclaim_last_success_timestamp_seconds`: last fully successful sweep, zero before the first.
- `adtech_reclaim_last_completed_timestamp_seconds`: last completed attempt.

Start optional collector after the preview is initialized:

```sh
docker compose --profile monitoring up -d prometheus
docker compose run --rm -T --no-deps client prometheus
```

Prometheus listens only on loopback port 9090 in the shared namespace, scrapes every two seconds, and keeps one day of data in the container storage. It is a disposable preview collector, not a durable monitoring service. No host port is published. Compose smoke checks both targets up and the worker's observed release counts after database-confirmed reclamation.

Useful diagnostics:

```promql
up{job=~"policy|reclaimer"}
rate(adtech_reclaim_sweeps_total{outcome="incomplete"}[5m])
time() - adtech_reclaim_last_success_timestamp_seconds
rate(adtech_reclaim_candidates_total{outcome="released"}[5m])
```

A successful empty sweep is not evidence that all outstanding reservations are healthy. A failed sweep may have committed some releases. Treat zero last-success time and absent metrics as separate cases; use the database backlog audit for actual financial exposure. These process-local counters reset on restart. Image tags are preview baselines, not digest-pinned deployment inputs.

## Executive Showcase operator metrics report

Use the existing trusted client in the same private network namespace after the monitoring profile is started:

```sh
docker compose run --rm -T --no-deps client showcase-metrics
```

Eight fixed read-only instant queries report the two scrape targets, five-minute HTTP request and 5xx rates, estimated aggregate p99 handler latency (seconds), aggregate Policy DB connections in use, five-minute incomplete reclaim sweep rate, and last successful reclaim timestamp. No arbitrary query or URL arguments, no new ports, no browser access. The JSON records independent evaluation timestamps, not source scrape timestamps. Each metric reports `observed` with its value (including zero), `no_sample` for an empty vector, or `unavailable` for invalid or failed responses. Rates and p99 may be absent during warmup; target reachability is not overall service health. Zero last-success is the exporter sentinel before a successful sweep, not an event at Unix epoch. Non-target queries exclude targets whose scrape is down; these are operational observations, not financial evidence. The Compose smoke exercises both actual target status queries. The other series require separate live value verification before any GUI integration or release claim.
