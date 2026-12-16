# Executive Showcase — Process 00 evidence contract

Baseline: 28357d44a04eebe2d9001b2806a9dec80f3f4ef3. Five exact-main workflows succeeded before this change. This does not certify any showcase commit.

| Display | Authority | Scope/unit/time | Failure/limit |
|---|---|---|---|
| Overview limit, available, reserved, consumed | GET /api/v1/budget, demoview.ReadPreviewBudget | One complete preview account; decimal string nano-currency, observed_at | Clear values during refresh, invalid data, empty/multiple accounts or truncated response; never aggregate currencies |
| Internal reconciliation | Same read-only snapshot, reconciliation_violations EXISTS | Preview tenant; boolean at observed_at; not a count | No external settlement claim; unknown on failed read |
| Trade evidence, simulated fee and publisher split | GET /api/v1/trade, canonical journal | Exact auction/impression, decimal string nano-currency; observed_at | Missing is not zero; no aggregate revenue |
| Campaign desired/effective/historical | GET /api/v1/campaign/status, optional distinct control/runtime readers | Fixed preview tenant; separate observations | 404 disabled, 503 unavailable; effective receipt does not prove live serving |
| Runtime request rates, latency, reclaimer | Existing private metrics and optional Prometheus profile | Process counters reset on restart; private namespace | Not yet exposed in Web; no implied health |
| CPU/memory/container health, global trade count | No verified existing console API | Not implemented | Do not render fake KPIs |
| CI and browser artifacts | Exact SHA Actions and screenshot receipts | Historical tests, not live state | Inspect actual artifacts before release |

No new routes or permissions in this slice. Preserve loopback, GET-only, CSP and existing reader ownership. Business flow is conceptual, not an observed transaction. Demo guide links to existing Make workflow; it does not execute commands. Full runtime acceptance and independent review required before merge.

Process 02 first slice: the transaction summary uses only the exact-key canonical journal from the existing trade API, validates integer conservation and currency, and displays charge/fee/publisher amounts as exact decimal nano-currency strings. Missing journal does not imply zero; editing either key clears prior summary, timestamp and raw evidence. No new endpoints, ledger, settlement claims, or aggregate KPIs. Real Compose assertions must cover the committed 101/15/86 split and withhold amounts on absent or unavailable evidence.

Process 02 lifecycle slice: seven business-stage observations use the same exact-key persisted evidence. Display order is conceptual, not chronological; only existing claim/resolution/authorization/impression timestamps are shown when valid. Presence is not proof of success. Missing stages are labeled not observed; missing records, query edits or failed responses clear the whole timeline and financial summary. No additional data source or timestamp inference.

Process 06 first slice: the Engineering Evidence section is a static, read-only index, not a CI service. It identifies the actual historical Compose run 49829739091 at HEAD 65111354ba17ba528070e020da28324eeb95e9c0, its 13-state manifest and archive digest, and links to the repository for current review. It never labels the running binary with that historical SHA. Current deployment identity, full current CI, review, and release remain unverified by the page. Historical artifact availability is subject to Actions retention. Do not embed credentials, arbitrary command execution, or simulated runtime health.
