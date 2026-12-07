# Disposable local Compose preview

This kit is for synthetic traffic and simulated money only. Docker Engine, Compose v2, OpenSSL and a shell are required. Run from the repository root.

```sh
sh ops/preview/init-env.sh
docker compose build dsp
docker compose up -d --wait --no-build db dsp policy reclaimer
docker compose run --rm -T --no-deps client ready
docker compose run --rm -T --no-deps client authorize
```

The client is an explicitly invoked tool container. The DSP and policy process share a network namespace to preserve the existing literal-loopback restrictions; the database and reclaimer have their own containers. No host port is published. The policy process is not an authenticated public auction API. Do not join untrusted containers to its namespace.

The bootstrap applies the exact 0001–0012 migration sequence on a **new** PostgreSQL volume, seeds one synthetic account and policy, creates four separate restricted service logins, and records readiness only after successful initialization. The generated .env has private permissions and is excluded from Git and Docker build context. Preserve it with the volume; do not regenerate credentials against an existing database. This is not an upgrade migration runner. If initialization fails, inspect logs and recreate only the disposable preview volume after confirming no valuable data is present.

For the complete automated acceptance, use a new disposable project with no existing volume:

```sh
COMPOSE_PROJECT_NAME=adtech-preview-test-$(date +%s) bash tests/smoke/compose_preview.sh
```

**Warning:** the acceptance script removes that project's containers and volumes on exit. Do not run against a project containing valuable data. It tests container restart, signed billing and exact replay, periodic reclamation of both expired reservation classes, and database restart durability.

Stop without deleting data:

```sh
docker compose down
```

No TLS, external clients, real ad delivery, production credentials, online migration, high availability, resource sizing, image digest pinning or production readiness is asserted. Image tags are development baselines. Host Docker administrators and users with access to the environment can access preview secrets.
