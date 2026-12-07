# Synthetic policy auction performance baseline

Run only against a disposable PostgreSQL database with migrations 0001–0012 applied, three restricted service login DSNs configured as in the PostgreSQL integration workflow, and a fresh fixture tenant. Never point this script at a production database. The fixture is intentionally retained for audit until the disposable database is destroyed.

```sh
go build -o /tmp/adtech-policy-perf ./cmd/adtech-demo
ADTECH_PERF_DISPOSABLE_DB=1 python3 tests/perf/policy_baseline.py /tmp/adtech-policy-perf /tmp/policy-perf.json
```

The harness launches two real loopback processes, warms up once, then sends 32 unique requests each at concurrency 1, 4 and 8. After stopping the DSP it replays exactly the same identities at those concurrency levels, requiring the original authorization UUID. Every request opens a fresh HTTP connection. The client measures wall time per attempt and nearest-rank P50/P95/P99; it also reports attempted and successful requests per second, status counts, environment and commit. At 32 samples P99 is the maximum, not a statistically stable tail estimate. No latency or QPS threshold is enforced: correctness is the gate.

The budget fixture permits exactly 97 reservations of 101 nano-USD each, including the warmup. Require one decision, candidate binding, reservation, lease, grant and policy binding per identity, no charges or outbox records, and zero reconciliation violations. No real advertising or signed billing load is generated. This is a finite closed-loop benchmark on a shared runner, not capacity testing, a production SLO, or evidence of physical ad delivery. For larger samples and sustained throughput, use separate controlled hardware and test admission, timeout, billing and reclaimer interference independently.

CI publishes one JSON artifact per PostgreSQL version, including partial phases when the test fails after initialization. Compare like-for-like hardware, workload and commit, not unrelated runner timings.
