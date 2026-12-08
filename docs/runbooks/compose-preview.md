# Disposable local Compose preview

This kit is for synthetic traffic and simulated money only. Docker Engine, Compose v2, OpenSSL and a shell are required. Run from the repository root.

```sh
sh ops/preview/init-env.sh
docker compose build dsp
docker compose up -d --wait --no-build db config dsp policy reclaimer
docker compose run --rm -T --no-deps configure
docker compose run --rm -T --no-deps client ready
docker compose run --rm -T --no-deps client authorize
```

The client is an explicitly invoked tool container. The DSP and policy process share a network namespace to preserve the existing literal-loopback restrictions; the reclaimer and optional Prometheus also join that trusted namespace; PostgreSQL remains separate. No host port is published. The policy process is not an authenticated public auction API. Do not join untrusted containers to its namespace.

The bootstrap applies the exact 0001–0018 migration sequence on a **new** PostgreSQL volume, seeds one synthetic account (no legacy policy), creates separate restricted source service logins, and records schema version 18 and readiness only after successful initialization. Older preview volumes deliberately fail the new health check; no automatic upgrade is attempted. The generated .env has private permissions and is excluded from Git and Docker build context. Preserve it with the volume; do not regenerate credentials against an existing database. This is not an upgrade migration runner. If initialization fails, inspect logs and recreate only the disposable preview volume after confirming no valuable data is present.

For the complete automated acceptance, use a new disposable project with no existing volume:

```sh
COMPOSE_PROJECT_NAME=adtech-preview-test-$(date +%s) bash tests/smoke/compose_preview.sh
```

The smoke requires successful empty Docker container, volume and network inventories for the exact disposable project label before building or registering destructive cleanup. Any inventory failure or existing project resource stops the smoke before any Compose operation.

**Warning:** the acceptance script removes that project's containers and volumes on exit. Do not run against a project containing valuable data. It tests a deliberately denied source projection after control activation, zero DSP/claim/decision/reservation/journal effects during that gap, exact operator recovery, container restart, signed billing and exact replay, periodic reclamation of both expired reservation classes, and database restart durability. The mock-only process-local `/metrics` counter measures all POST attempts reaching its `/bid` handler (including errors/no-bids); CI checks 0 during the denied gap, 1 for the first auction including replay, 2 after the expiring auction and 3 after the post-restart auction including replay.

Each of the two paid auction keys is submitted by eight barrier-started HTTP clients; every response must return the same canonical grant. After restart, eight concurrent exact historical replays and eight independently signed duplicate impression requests must all succeed; the database still has one claim/decision/reservation/authorization and one evidence/journal/outbox row per paid key. The final two receipts consume exactly 202 synthetic nano with zero reserved funds and zero reconciliation violations. This is a bounded same-key concurrency and restart acceptance, not a throughput, production DSP accounting or exactly-once guarantee.

Stop without deleting data:

```sh
docker compose down
```

By default the outbox row remains pending. The optional delivery profile starts an independent PostgreSQL container and publisher.

No TLS, external clients, real ad delivery, production credentials, online migration, high availability, resource sizing, image digest pinning or production readiness is asserted. Image tags are development baselines. Host Docker administrators and users with access to the environment can access preview secrets.

## Independent consumer inbox boundary

The source bootstrap applies only top-level migrations 0001–0018. The independent consumer migration `migrations/consumer/0001_ledger_inbox.sql` must be applied to a separate downstream database, not the source schema. The consumer bootstrap rejects an unexpected migration set or incomplete credentials before making any database connection; CI also verifies the deployed restricted inbox login. CI provisions that database and its restricted login and runs the lost-source-ACK recovery test. The default profile does not start the publisher or downstream database. Enable the optional profile with `docker compose --profile delivery up -d --wait consumer publisher` after building the preview image. The downstream database uses its own volume and independent credentials. Fresh preview credentials and a fresh source volume are required; older schema-14/15/16/17 volumes are rejected. CI starts delivery after the pending-row assertions. In the disposable source database only, it denies the publisher ACK capability and invokes the real one-shot publisher: the downstream receipt must commit while the source stays unacknowledged with a live or expired claim, one attempt and unchanged ledger. It restarts the consumer, restores the exact capability, and starts the periodic publisher. Only natural lease expiry permits a new claim token and a subsequent ACK, with the original receipt timestamp and payload unchanged. No source row or clock is manipulated. After restarting consumer and publisher, CI submits a second distinct signed impression and requires a new durable receipt and source ACK, unchanged first receipt, exactly two journal/outbox/evidence rows, and zero reconciliation violations. This is a direct database reference sink, not a message broker or external settlement. A source outbox row remains pending until durable downstream acceptance and fenced ACK. No broker delivery or external settlement is claimed.

## Single trading runtime (V0.3)

The fresh source volume starts with no policy or admitted auction. The separate config volume applies exactly control migrations 0001–0008 and provisions independent capability logins. Start the worker and immediately run the explicit `configure` command (bounded startup waits of 90 seconds). It registers the fixed synthetic manifest, publishes generation 1, reconciles and verifies the policy projection, waits for the worker's actual build ACK, activates that exact generation and projects its source epoch. Exact operator retries resume the same tuple; there is no automatic selection of a new generation. The worker has read/ACK, source verification, restricted claim/record/reserve, history, delivery and billing pools, but no publication, activation, projection or admin credentials. It reconstructs generation 1 on restart from durable configuration. No legacy trader login or fallback auction writer is provisioned in Compose. Legacy CLI mode is explicitly labeled for preceding-schema regression tests only.

The operator must wait for configure success and then client ready before sending any auction. `/healthz` is process liveness, not proof of source epoch installation or worker lease; missing or stale source epoch denies new decision writes. For a read-only view use `docker compose run --rm -T --no-deps audit` (or pass `-tenant preview -state UNRESOLVED`). The audit login can see source-wide rows; this is not a tenant authorization boundary and does not authorize retries. No claim reset or TTL is implemented.

Use new volumes and a fresh private .env for this candidate, including the new config volume and service credentials. Existing schema-14/15/16 and earlier schema-17 previews lack the new capabilities and are not automatically upgraded. V0.2 remains pinned to ebd15a5 and its original schema-14 instructions. This remains a fixed-generation, single-worker synthetic product preview; rolling configuration updates, authenticated worker leases, general tenant authorization, real SSP/DSP traffic and production readiness are out of scope.

## V0.4 source recovery boundary (candidate)

The only additive source migration is `0018_auction_admission_resolution.sql`;
the selected schema17 bytes remain unchanged. Control schema8 appends the worker incarnation lease contract; schema9 adds a restricted observational evidence function. Neither provisions lease logins in this preview. The new
function-only observer and resolver roles are **not** provisioned as Compose
worker credentials. Existing historical claim times remain NULL. The separate
operator API can seal an explicitly identified unresolved claim only after
the source epoch has advanced, with a stable operation ID and no prior
financial artifacts. No retry of external demand, automatic recovery, worker
lease or financial mutation is introduced. See the schema18 acceptance tests
for the restricted role and migration invariants.

## V0.4 control-only worker lease contract (candidate)

The control schema8 migration introduces a controller-only generation/worker
incarnation lease with a 1–60 second database-clock TTL, revision CAS, permanent
revocation and a separate function-only observation role. The typed adapters
verify exact login membership and catalog privileges on the same transaction
as each operation; admin, mixed-role and privilege-drift sessions fail closed.
This catalog check is point-in-time, not continuous revocation.

The optional gate checks effective receipt, selected worker, matching lease,
independent live read and (when configured) a conservative controller-side
supervisor. A terminal drain closes new admission and waits for entered
operations without reopening on cancellation. Exact history replay remains
outside this gate. These are opt-in integration seams; the existing fixed
synthetic Compose preview provisions no lease login, issues no lease, and is
not upgraded to lease-enforced serving. A control read is not an atomic source
claim fence. Do not infer abandonment, retry external demand, reissue a lease
or modify financial authority from expiry. Authenticated heartbeat, process
binding and source-transaction fencing remain separate future work.


## V0.4 source lease projection (candidate source schema19)

Source schema19 creates projection and immutable operation-receipt tables,
a function-only operator projector role and an inert pending worker login
group. No claim, decision or financial API has changed; no operator/worker
lease login or projection row is provisioned by Compose. Readiness checks
source19 and control9. Use a fresh disposable volume; no online upgrades.
See [AD-REC-003](../architecture/source-worker-lease-fence.md) for the
challenge/remaining-time bound, CAS, exact operation recovery and terminal
source revoke. A source projection receipt is NOT permission to serve or a
distributed revocation guarantee. Source-local claim/record enforcement
and opt-in are a separate next migration.

## V0.4 source lease enforcement (candidate source schema20)

Fresh preview bootstrap applies schema20 but does not enable any tenant or
provision leased credentials. The existing private loopback path remains
unleased and uses the original fenced trader. No upgrade of existing
volumes, production deployment or automated lease projection is implied.
For the isolated test harness only, the operator prepares separate per-
incarnation leased logins, stages the leased handler, activates and projects
the selected generation, explicitly enables enforcement through its dedicated
enabler and projects bounded lease evidence. An enabled tenant without a
live exact source grant rejects new claims. No downgrade operation exists.
History remains readable/completable using the existing canonical history
path, including after source revocation. Preserve the source17–19 and
control8–9 migration bytes. Use synthetic traffic and amounts only.

## V0.4 projected renewal lifecycle (AD-REC-003d1)

The [projected supervisor contract](../architecture/projected-worker-lifecycle.md)
provides a controller-side renewal loop for explicitly opted-in source20
tenants. The default preview remains unopted; it does not provision or run
that lifecycle. A source receipt does not grant readiness by itself. Stop
locally after an uncertain renewal, inspect the exact receipt and reconcile
the two database revisions; never automatically retry or reuse an expired
incarnation.

## V0.4 controlled worker retirement (AD-REC-003d2)

See the [operator retirement and recovery contract](../architecture/worker-retirement.md).
For a leased Worker, drain local fresh admission and let entered calls
finish, stop and join the exact supervisor, then commit source retirement
and confirm its immutable REVOKE receipt before the control CAS. A failed
control acknowledgement is unknown, not a successful revocation; inspect
the authoritative state. Default Compose does not provision leased workers
or automatically execute the operator lifecycle.
