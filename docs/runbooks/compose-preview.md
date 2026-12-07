# Disposable local Compose preview

This kit is for synthetic traffic and simulated money only. Docker Engine, Compose v2, OpenSSL and a shell are required. Run from the repository root.

```sh
sh ops/preview/init-env.sh
docker compose build dsp
docker compose up -d --wait --no-build db dsp policy reclaimer
docker compose run --rm -T --no-deps client ready
docker compose run --rm -T --no-deps client authorize
```

The client is an explicitly invoked tool container. The DSP and policy process share a network namespace to preserve the existing literal-loopback restrictions; the reclaimer and optional Prometheus also join that trusted namespace; PostgreSQL remains separate. No host port is published. The policy process is not an authenticated public auction API. Do not join untrusted containers to its namespace.

The bootstrap applies the exact 0001–0018 migration sequence on a **new** PostgreSQL volume, seeds one synthetic account and policy, creates five separate restricted source service logins, and records schema version 18 and readiness only after successful initialization. Older preview volumes deliberately fail the new health check; no automatic upgrade is attempted. The generated .env has private permissions and is excluded from Git and Docker build context. Preserve it with the volume; do not regenerate credentials against an existing database. This is not an upgrade migration runner. If initialization fails, inspect logs and recreate only the disposable preview volume after confirming no valuable data is present.

For the complete automated acceptance, use a new disposable project with no existing volume:

```sh
COMPOSE_PROJECT_NAME=adtech-preview-test-$(date +%s) bash tests/smoke/compose_preview.sh
```

**Warning:** the acceptance script removes that project's containers and volumes on exit. Do not run against a project containing valuable data. It tests container restart, signed billing and exact replay, periodic reclamation of both expired reservation classes, and database restart durability.

Stop without deleting data:

```sh
docker compose down
```

By default the outbox row remains pending. The optional delivery profile starts an independent PostgreSQL container and publisher.

No TLS, external clients, real ad delivery, production credentials, online migration, high availability, resource sizing, image digest pinning or production readiness is asserted. Image tags are development baselines. Host Docker administrators and users with access to the environment can access preview secrets.

## Independent consumer inbox boundary

The source bootstrap applies only top-level migrations 0001–0018. The independent consumer migration `migrations/consumer/0001_ledger_inbox.sql` must be applied to a separate downstream database, not the source schema. CI provisions that database and its restricted login and runs the lost-source-ACK recovery test. The default profile does not start the publisher or downstream database. Enable the optional profile with `docker compose --profile delivery up -d --wait consumer publisher` after building the preview image. The downstream database uses its own volume and independent credentials. Fresh preview credentials and a fresh source volume are required; older schema-14/15/16/17 volumes are rejected. CI starts delivery after the pending-row assertions and verifies durable receipt, fenced ACK, restart persistence, and unchanged source ledger. After restarting consumer and publisher, CI submits a second distinct signed impression and requires a new durable receipt and source ACK, unchanged first receipt, exactly two journal/outbox/evidence rows, and zero reconciliation violations. This is a direct database reference sink, not a message broker or external settlement. A source outbox row remains pending until durable downstream acceptance and fenced ACK. No broker delivery or external settlement is claimed.

V0.3 source schema 18 includes policy projection installation, restricted historical decision lookup and opt-in source admission and terminal stale-claim resolution capabilities, but the disposable preview does not provision installer/verifier, historical decision reader, admission projector, admission observer or stale-claim resolver logins, start the configuration control database, or activate projected policy versions or source epochs. The existing preview tenant remains unfenced. Existing schema-14/15/16/17 volumes fail the schema-18 readiness check. V0.2 remains pinned to ebd15a5 and its original schema-14 instructions.
