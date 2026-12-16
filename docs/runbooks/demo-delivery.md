# Synthetic V0.5 operator delivery (candidate)

Trusted local Linux Docker host only. Do not expose the console or database, use a shared host, or claim real commercial traffic or external settlement. This wrapper delegates to existing Compose, configure, client and evidence commands. It does not implement a second transaction path.

From a fresh checkout of the reviewed candidate, choose a new explicit project name:

```sh
export COMPOSE_PROJECT_NAME=adtech-demo-local
make demo-up
make demo-seed
make demo-run
```

Open http://127.0.0.1:8787/ locally; refresh budget and query the printed auction ID with impression ID `i`. The unified Make wrapper now includes the existing Campaign overlay on all invocations. After seeding, compare desired/effective generation and inspect the three restricted connection observations. The console stays bound to host loopback, with read-only credentials; activation evidence does not prove serving. Each `demo-run` performs one new synthetic auction and signed billing batch; it is not an idempotent replay of an earlier command. It uses the selected project's restricted evidence CLI to recover the exact authorization timestamp and never prints the authorization grant. On failure, inspect actual transaction state before starting another auction. No automatic transaction retry or rollback is provided.

`make demo-down` stops services and preserves data volumes, `.env`, and the checkout owner marker. The initial `demo-up` is intentionally fresh-only. Use the existing Compose runbook with the same project and all three files (`compose.yaml`, `compose.console.yaml`, `compose.campaign.yaml`) for an explicit resume; do not delete the owner marker or rotate credentials to force startup. Never commit `.env` or `.adtech-demo-project`.

For an actual end-to-end test, use a **different fresh checkout** and unique disposable test name, with Playwright 1.51/Chromium installed on a supported host:

```sh
export COMPOSE_PROJECT_NAME=adtech-preview-test-evidence-local
make demo-test
```

The existing smoke script verifies fresh project inventory and removes only its disposable project resources. No destructive `demo-reset` target is provided by this increment. Wrapper unit tests use subprocess doubles and are not live transaction acceptance:

```sh
python3 -m unittest discover -s tests/smoke -p preview_demo_delivery_test.py -v
```

## Presentation boundaries

The normal operator lifecycle does not launch the optional Prometheus collector. For private operator metrics follow [private-policy-metrics.md](private-policy-metrics.md); if separately enabled, stop that collector explicitly before stopping the preview. Never expose its port. Use the independent disposable test for the concurrent replay, natural expiry and source/config outage/recovery demonstrations; do not inject faults into the presentation project. The delivery CI checks actual Campaign aligned generation, both optional read capabilities and financial invariants in the same normal Make lifecycle.
