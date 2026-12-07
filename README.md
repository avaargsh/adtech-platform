# AdTech Platform

Reliable, agent-ready programmatic advertising infrastructure.

## Synthetic reference implementation — V0.3 development / V0.2 Preview baseline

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
docker compose up -d --wait --no-build db dsp policy reclaimer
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

The current V0.3 development source bootstrap requires schema 16 (the frozen V0.2 preview at ebd15a5 uses schema 14) and restricted source logins. The consumer uses a separate database and its own schema 1. No automatic upgrade of existing volumes is provided. No host port is published; all processes in the shared loopback namespace must be trusted. Keep the generated .env private and with its volumes.

### Runtime and product boundaries

The supported runnable reference is the private `adtech-demo -mode policy`
with the reclaimer and optional publisher/consumer. The candidate-only
`-mode gateway` and `-mode mock-dsp` are development fixtures, not alternate
financial authorities. PostgreSQL source migrations, not a Go in-memory
balance model, define committed financial transitions.

The configuration snapshot, publication, registered manifest, confirmation,
preparation ACK and historical replay packages are independently tested
building blocks on main. The disposable Compose profile still uses static
synthetic configuration; it does not deploy the configuration control
database, select an effective worker, or route live trading through a
dynamic serving fence. Do not interpret a successful ACK or a registered
manifest as permission to serve.

### Engineering evidence and operations

- [Compose preview runbook](docs/runbooks/compose-preview.md)
- [Private runtime metrics](docs/runbooks/private-policy-metrics.md)
- [Synthetic policy performance baseline](docs/runbooks/policy-performance-baseline.md)
- [V0.2 preview acceptance and evidence boundary](docs/releases/v0.2-preview.md)
- [Reservation exposure audit](ops/sql/reservation_backlog.sql)
- [Outbox backlog audit](ops/sql/outbox_backlog.sql)

CI covers Go validation, independent process smoke, PostgreSQL 15/16
financial integration, the independent configuration registry matrix and
the disposable Compose lifecycle. Accepted V0.3 increments:
[#85](https://github.com/avaargsh/adtech-platform/pull/85) (schema 15),
[#98](https://github.com/avaargsh/adtech-platform/pull/98) (runtime registry
and preparation ACK), and [#106](https://github.com/avaargsh/adtech-platform/pull/106)
(schema 16 and historical replay). Each was merged with its tested tree
unchanged. V0.2 stays pinned to its original accepted SHA. Consult CI for
the exact revision being used; newer code is not automatically accepted.
See [configuration architecture](docs/architecture/config-snapshot-v1.md)
and [projection reconciliation](docs/runbooks/config-projection-reconciliation.md).

### Limits

At-least-once reference delivery to a durable PostgreSQL receipt, not external exactly-once messaging or settlement. Trusted service capability roles are not tenant-level authorization. No real SSP/DSP integration, OpenRTB interoperability, external broker, production TLS, HA, online upgrade runner, certified performance SLO, or real advertising traffic is claimed. Historical unleased reservations and publication of historical outbox events require explicit operational review. Governed agent integration remains a project direction rather than a delivered agent control plane.

Development proceeds through small, tested pull requests.
