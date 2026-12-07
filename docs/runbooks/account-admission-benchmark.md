# Account-local admission: synthetic evidence and rollout hold

Evidence: candidate `dcbe533f05759dc8b984387466d6345eefd1af87`, [PG15/16 workflow 47755185370](https://github.com/avaargsh/adtech-platform/actions/runs/47755185370). Two opposite-order trials per PostgreSQL version, eight clients, 64 unique preseeded decisions per cohort, bounded retries (40 attempts). Loopback HTTP only; no external DSP, billing or reclaimer load. Numbers below are rounded from ADMISSION_PERF raw logs; not a production SLO.

| PG | Limit | Completed unique QPS trial 0 / 1 | Exhausted trial 0 / 1 | Attempts trial 0 / 1 | All-identity P99 ms trial 0 / 1 |
|---|---:|---:|---:|---:|---:|
| 15 | off | 292.8 / 436.1 | 0 / 0 | 64 / 64 | 74.3 / 46.2 |
| 15 | 1 | 87.9 / 193.3 | 8 / 0 | 785 / 343 | 237.7 / 187.6 |
| 15 | 2 | 405.1 / 488.9 | 0 / 0 | 156 / 152 | 91.2 / 65.3 |
| 15 | 4 | 481.9 / 286.0 | 0 / 0 | 126 / 159 | 74.9 / 118.1 |
| 16 | off | 649.7 / 630.2 | 0 / 0 | 64 / 64 | 37.6 / 33.6 |
| 16 | 1 | 508.5 / 508.5 | 0 / 0 | 165 / 178 | 96.4 / 83.2 |
| 16 | 2 | 692.1 / 738.9 | 0 / 0 | 129 / 136 | 49.1 / 54.7 |
| 16 | 4 | 690.8 / 391.7 | 0 / 0 | 109 / 158 | 62.7 / 134.6 |

## Decision

Keep admission opt-in and disabled by default. Limit 1 exhausted 8/64 identities in PG15 trial 0 (12.5%) and generated 785 attempts; a passing invariant test does not certify a service-level target. Limit 2 had higher observed goodput than the paired disabled cohort in these four trials but incurred retries and does not prove a general improvement. Limit 4 results varied by ordering. Do not select a production limit from this small fixture.

Before enablement, require repeated paired mixed hot/independent-account tests, explicit completion and deadline targets, reason-specific overload observability, bounded client retry budgets and concurrent billing/reclaimer load; assess across replicas separately. HTTP 503 alone does not identify account admission rejection. Report persisted identities separately from acknowledged completions. No financial authority, migration or runtime-default change in this alignment. Re-run on the integrated HEAD; previous numbers are historical evidence, not the new HEAD result.
