# Executive Showcase / Operations Center — first slice

Local synthetic preview only. The existing console exposes an explicit manual GET /api/v1/operations. It probes the source auditor and optional separate config/runtime reader pools using PingContext, one second per probe. Results are independent point-in-time observations, timestamped after collection. HTTP 200 may contain unavailable; it means the observation request completed, not that the platform is healthy. Not enabled means no configured capability. No error detail or credentials are returned. All existing host/origin, GET-only, no-store and timeout guards remain in effect.

| Observation | Authority | Limitation |
|---|---|---|
| Source database reachable | Console's existing restricted source audit connection | Not schema readiness or financial consistency |
| Config/runtime reader reachable | Existing optional restricted configuration pools | Not proof of active serving or worker liveness |
| Budget reconciliation | Existing /api/v1/budget on explicit refresh | Separate observation; not atomic with connectivity |
| Policy / reclaimer metrics | Existing private metrics runbook | Not connected to console; no additional network access |
| Container CPU/memory, logs, deployment | No console source | Not reported |

The UI clears previous observations before a manual refresh and on API errors. It shows an observation timestamp, not continuous monitoring. Reliability paths describe checks, not current incidents or successful results. Use the existing trusted CLI and separate disposable Compose evidence script for actual exact replay, expiry and outage/recovery. Never use valuable volumes or production data. Do not expose the Docker socket or private Prometheus listener.

Acceptance: existing Go HTTP contract tests plus real console_browser.py observations for initial/reserved/consumed/released, stopped source DB, recovered DB, stopped configuration DB, and recovered configuration DB. In the last two states the financial source must stay reachable, the same committed journal must remain readable, and both optional configuration reader connections must change from unavailable to reachable. The combined screenshot manifest requires all 13 states: eight console observations and five Campaign observations, each captured only after the associated assertions. The existing isolated lifecycle owns all stop/start actions; the browser performs reads only. Run exact-head full Go, PG15/16, registry, trading, Compose and Chromium gates; no release or merge based solely on source inspection.
