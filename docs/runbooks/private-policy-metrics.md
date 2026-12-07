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

Compose smoke checks metrics after restarting the policy container, including successful exact replay, unsigned request rejection, billing response counts and all three pool series. No persistent monitoring server, scrape configuration, Grafana deployment, worker metrics endpoint or financial balance exporter is included yet. Do not expose the synthetic runtime to external traffic.
