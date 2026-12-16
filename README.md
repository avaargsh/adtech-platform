# AdTech Platform

Reliable, agent-ready programmatic advertising infrastructure.

## V0.5 Synthetic Demo Preview — local product delivery candidate

The read-only Budget & Billing and Auction Explorer workbench displays
actual synthetic PostgreSQL evidence. On a trusted local Linux Docker
host with Compose v2, Python 3, GNU Make and OpenSSL, use a fresh checkout
and an unused explicit project name:

```sh
export COMPOSE_PROJECT_NAME=adtech-demo-local
make demo-up
make demo-seed
make demo-run
```

Open http://127.0.0.1:8787/ and query the emitted Auction ID with impression
ID `i`. The identifier is printed before the transaction attempt so an
uncertain failure can be investigated without blindly retrying.
`make demo-down` stops services and retains data. No commercial traffic,
external settlement, full Campaign Web management or production readiness
is claimed. See [operator delivery](docs/runbooks/demo-delivery.md) and
[V0.5 release candidate scope](docs/releases/v0.5-demo-preview.md).
The optional console overlay publishes only host loopback; the historical
default preview below remains portless.

## Synthetic reference implementation — V0.4 accepted baseline

This preview demonstrates a bounded deterministic first-price auction, durable budget reservation and policy authorization, signed synthetic impression billing, and recoverable event delivery. PostgreSQL is the financial authority. All money is simulated; this is not a live ad exchange or a production-ready deployment.

```text
Mock DSP -> Go policy gateway -> Source PostgreSQL
                                  decision / reservation / authorization
                                  evidence / journal / transactional outbox
                                    |                    |
                               Reclaimer            Publisher
                                                         |
                                                Independent PostgreSQL
                                                immutable consumer inbox
```

### Run a disposable preview

Prerequisites: Docker Engine with Compose v2, OpenSSL and a shell. Use a new project and fresh volumes. Do not use production credentials or existing valuable data.

```sh
sh ops/preview/init-env.sh
docker compose build dsp
docker compose up -d --wait --no-build db config dsp policy reclaimer
docker compose run --rm -T --no-deps configure
docker compose run --rm -T --no-deps client ready
docker compose run --rm -T --no-deps client authorize
```

The authorize command creates a synthetic grant, not proof of actual ad delivery. To exercise the full lifecycle including signed billing, replay, reclamation, independent consumer and container restarts, run the automated acceptance with a **new disposable project**:

```sh
COMPOSE_PROJECT_NAME=adtech-preview-test-$(date +%s) bash tests/smoke/compose_preview.sh
```

**Warning:** the acceptance script removes its own project's containers and volumes on exit. Never target a project with valuable data. For manual preview, use `docker compose down` to stop without removing volumes.

Optional services:

```sh
docker compose --profile delivery up -d --wait consumer publisher
docker compose --profile monitoring up -d prometheus
docker compose run --rm -T --no-deps client prometheus
```

The accepted V0.4 baseline uses source schema 20 (monotonic tenant opt-in
and source-local leased Claim/Record), control schema 9 and optional
independent consumer schema 1. Lease enforcement requires explicit operator
opt-in, separately provisioned lease identities, a lease projector and a
per-incarnation trader. The existing projected worker supervisor can renew
an already-issued and projected lease through the control/source evidence
protocol; it does not issue, enable, revoke or recover leases automatically.
The trusted operator can explicitly drain admission, stop supervised renewal,
retire source authority with an exact REVOKE receipt and then revoke control
using its independent revision. Recovery of an uncertain source reply
requires that receipt; control revocation may remain unconfirmed. Neither
retirement nor lease expiry resolves an existing claim. No automatic restart,
credential provisioning or listener management is provided.
The default preview does not provision lease identities, issue leases or enable
enforcement; it remains deliberately on the established non-leased
synthetic path.

The explicit configure command registers the fixed synthetic manifest,
publishes and verifies its projection, waits for the worker's ACK, activates
generation 1 and projects the source epoch. The policy process uses only
the restricted claimed trader; historical replay and signed billing share
the same HTTP service. The frozen V0.2 preview at ebd15a5 uses schema 14.
No automatic upgrade of existing volumes is provided. No host port is
published; all processes in the shared loopback namespace must be trusted.
Keep the generated .env private and with its volumes.

### Runtime and product boundaries

The supported runnable reference is the private `adtech-demo -mode policy`
with the reclaimer and optional publisher/consumer. The candidate-only
`-mode gateway` and `-mode mock-dsp` are development fixtures, not alternate
financial authorities. PostgreSQL source migrations, not a Go in-memory
balance model, define committed financial transitions.

The accepted schema 17 trading authority, retained through additive source
schemas 18–20, assembles those building blocks in the private
Compose process: publish and confirm the registered manifest, stage and ACK
the actual worker, activate and project the exact source epoch, and serve
through the history-first claimed-auction path. The fixed single generation
and worker are deliberate default preview bounds. The lease-capable path is
explicitly opt-in; it is not a second trading authority or a claim of automated
rolling updates. Do not interpret an ACK or a registered manifest
alone as permission to serve. The normal product binary rejects the preceding-schema `legacy-policy`
mode. Only the dedicated historical regression build
(`go build -tags adtech_legacy_test ./cmd/adtech-demo`) includes it; the
implementation is excluded from the product Docker build context.

### Engineering evidence and operations

- [Compose preview runbook](docs/runbooks/compose-preview.md)
- [Private runtime metrics](docs/runbooks/private-policy-metrics.md)
- [Synthetic policy performance baseline](docs/runbooks/policy-performance-baseline.md)
- [V0.2 preview acceptance and evidence boundary](docs/releases/v0.2-preview.md)
- [Reservation exposure audit](ops/sql/reservation_backlog.sql)
- [Outbox backlog audit](ops/sql/outbox_backlog.sql)
- [First-attempt reconciliation audit (schema18)](docs/runbooks/first-attempt-audit.md)
- [Source worker lease fence](docs/architecture/source-worker-lease-fence.md)
- [Projected worker lifecycle](docs/architecture/projected-worker-lifecycle.md)
- [Controlled worker retirement](docs/architecture/worker-retirement.md)
- [Campaign draft workflow](docs/architecture/campaign-draft-v1.md)

CI covers Go validation, independent process smoke, PostgreSQL 15/16
financial integration, the independent configuration registry matrix and
the disposable Compose lifecycle. Accepted product increments:
[#85](https://github.com/avaargsh/adtech-platform/pull/85) (schema 15),
[#98](https://github.com/avaargsh/adtech-platform/pull/98) (runtime registry
and preparation ACK), [#106](https://github.com/avaargsh/adtech-platform/pull/106)
(schema 16 and historical replay),
[#121](https://github.com/avaargsh/adtech-platform/pull/121) (canonical
schema 17 synthetic product),
[#136](https://github.com/avaargsh/adtech-platform/pull/136) (additive schema 18 terminal stale-claim recovery),
[#141](https://github.com/avaargsh/adtech-platform/pull/141) (control schema 8 incarnation lease; opt-in gate only),
[#143](https://github.com/avaargsh/adtech-platform/pull/143) (control schema 9 lease evidence),
[#145](https://github.com/avaargsh/adtech-platform/pull/145) (source schema 19 lease evidence),
[#146](https://github.com/avaargsh/adtech-platform/pull/146) (source schema 20 leased admission opt-in),
[#149](https://github.com/avaargsh/adtech-platform/pull/149) (projected worker lease renewal),
[#151](https://github.com/avaargsh/adtech-platform/pull/151) (controlled, source-first worker retirement),
[#139](https://github.com/avaargsh/adtech-platform/pull/139) (read-only Campaign account/currency preflight),
[#144](https://github.com/avaargsh/adtech-platform/pull/144) (Campaign publication intent), and
[#147](https://github.com/avaargsh/adtech-platform/pull/147) (Campaign source projection). Each was merged with its tested tree
unchanged. V0.2 stays pinned to its original accepted SHA. Consult CI for
the exact revision being used; newer code is not automatically accepted.
See [configuration architecture](docs/architecture/config-snapshot-v1.md)
and [projection reconciliation](docs/runbooks/config-projection-reconciliation.md).

### Limits

At-least-once reference delivery to a durable PostgreSQL receipt, not external exactly-once messaging or settlement. Trusted service capability roles are not tenant-level authorization. No real SSP/DSP integration, OpenRTB interoperability, external broker, production TLS, HA, online upgrade runner, certified performance SLO, or real advertising traffic is claimed. Historical unleased reservations and publication of historical outbox events require explicit operational review. Governed agent integration remains a project direction rather than a delivered agent control plane.

### Campaign authoring (P1)

Compile a bounded campaign draft into the existing canonical route-policy snapshot, then register that exact immutable snapshot with the existing control registry:

```sh
go run ./cmd/adtech-campaign-compile < campaign.json > compiled-campaign.json
ADTECH_CONFIG_WRITER_DSN="$CONFIG_WRITER_DSN" go run ./cmd/adtech-campaign-register < compiled-campaign.json
```

The registration command requires a trusted operator-provisioned config-writer capability. It stores only the immutable snapshot; it does not publish, project, activate, serve, or change budget balances. It is not tenant authentication. Inspect a registered snapshot's account/currency compatibility before requesting publication:

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" ADTECH_CAMPAIGN_AUDITOR_DSN="$SOURCE_AUDITOR_DSN" \
  go run ./cmd/adtech-campaign-preflight -tenant preview -version "$SNAPSHOT_VERSION"
```

Preflight is an operator-only, point-in-time read, not a publication gate or assurance of available funds. The source policy-installation transaction still checks account/currency existence before staging policy rows. To request a desired publication separately, supply an explicit operation ID and generation fence (0 only when creating the initial intent):

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" ADTECH_CONFIG_PUBLISHER_DSN="$CONFIG_PUBLISHER_DSN" \
  go run ./cmd/adtech-campaign-request-publication -tenant preview -version "$SNAPSHOT_VERSION" -operation initial-v1 -expected-generation 0
```

This records intent only; it does not install source policies, prepare a runtime, activate, serve or change funds. A receipt acknowledges the requested operation (including historical replay), not the current desired or effective head. Once an operator has independently compiled and registered the exact supported synthetic runtime manifest, reconcile that desired generation into the source authority using its exact identities:

```sh
ADTECH_CONFIG_READER_DSN="$CONFIG_READER_DSN" ADTECH_RUNTIME_READER_DSN="$RUNTIME_READER_DSN" \
ADTECH_PROJECTION_CONTROLLER_DSN="$CONTROLLER_DSN" ADTECH_POLICY_INSTALLER_DSN="$INSTALLER_DSN" \
ADTECH_POLICY_VERIFIER_DSN="$VERIFIER_DSN" \
  go run ./cmd/adtech-campaign-reconcile-projection -tenant preview -version "$SNAPSHOT_VERSION" \
  -generation "$DESIRED_GENERATION" -runtime-version "$RUNTIME_VERSION"
```

This stages and verifies source policies and records a fenced confirmation; it does not select or register a runtime, acknowledge a worker, activate, project an epoch or change funds. An uncertain outcome may leave a binding or staged policies: retry only the same current target. All five campaign commands are excluded from the serving image. See the [Campaign draft workflow](docs/architecture/campaign-draft-v1.md) for statuses and exit codes.

### Offline algorithm research

The [synthetic simulator](algorithms/simulator/README.md) is an offline research
and replay harness. It explores bidding, pacing, and delayed-feedback behavior
without live traffic or money. The accepted [#148](https://github.com/avaargsh/adtech-platform/pull/148)
stress and delay-alignment evidence includes both passing delay-only cases
and failed combined late-price/delay cases. Simulated budgets and
counterfactual results are not production authorization, financial evidence,
or a second serving path. The source PostgreSQL hard cap, history-first decision and journal
remain authoritative.

Development proceeds from the accepted main branch through small, tested pull
requests. Historical candidates and frozen release trees are evidence, not
alternative product routes.
