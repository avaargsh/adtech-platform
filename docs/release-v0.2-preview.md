# AdTech Platform V0.2 — release candidate acceptance

Status: synthetic developer preview; not a production release. This document
records independently verified evidence as of 2026-12-07 and the outstanding
combined-release gates. A passing predecessor is not evidence for a different
commit. Do not publish a release tag until the final main commit has been
verified and the release owner approves.

## Scope

- Deterministic first-price single-impression auction, bounded HTTP demand
  fan-out and exact integer money semantics. Canonical durable decisions,
  reservation identity, policy-bound delivery authorization and signed
  synthetic impression ingress.
- PostgreSQL financial authority: atomic reservation, consumption, journal
  and outbox; exact retry, terminal-state fencing and independent financial
  and evidence reconciliation. A win or authorization alone is not billable.
- Source migrations 0001–0014, strict issuance leases, grant expiry recovery
  and bounded periodic reclaimer with process-local cyclic discovery.
- Fenced outbox claim/retry/ACK, independent durable inbox migration 0001,
  reference publisher CLI and optional Compose delivery profile.
- Private HTTP/DB pool/reclaimer metrics, read-only reservation and outbox
  backlog audits, finite synthetic performance experiments.

No full OpenRTB exchange, actual advertising impression verification, IVT,
external broker, actual settlement, tenant-level authorization, production
TLS/network boundaries, HA, load capacity guarantee, or online upgrade is
claimed. Consumer receipt is a reference sink, not external settlement.

## Verified predecessor evidence

All runs below are GitHub-hosted and tied to the listed exact PR head.
PostgreSQL integration runs cover PostgreSQL 15 and 16.

| Area | Exact PR head | Evidence |
|---|---|---|
| Source upgrade | #71 c7ca71a | [PG run 47755115670](https://github.com/avaargsh/adtech-platform/actions/runs/47755115670): all 11 source table row counts and SHA-256 fingerprints unchanged across 0013→0014, legacy discovery retained |
| Service capabilities | #71 810c90a | [PG run 47755562654](https://github.com/avaargsh/adtech-platform/actions/runs/47755562654): seven source capability groups, rollback-only privilege drift injection and actual source/inbox login separation |
| Publisher crash recovery | #70 97b4dd3 | [PG run 47754191146](https://github.com/avaargsh/adtech-platform/actions/runs/47754191146): actual process SIGKILL and confirmed pre-commit ACK session loss, one unchanged receipt and zero financial drift |
| Outbox operational audit | #72 8efe1b1 | [PG run 47755266310](https://github.com/avaargsh/adtech-platform/actions/runs/47755266310): five lifecycle buckets, retry metadata and rollback-only fixture |
| Full delivery preview | #73 2c003ea | [Compose run 47755656649](https://github.com/avaargsh/adtech-platform/actions/runs/47755656649), [PG run 47755656872](https://github.com/avaargsh/adtech-platform/actions/runs/47755656872): independent consumer/publisher, restart, signed replay, new event delivery and zero drift |
| HTTP baseline | #55 221e020 | [PG run 47751165889](https://github.com/avaargsh/adtech-platform/actions/runs/47751165889): 384 measured successful attempts total, 32 per cohort |
| DB stage attribution | #60 1e1189a | [PG run 47752314933](https://github.com/avaargsh/adtech-platform/actions/runs/47752314933): 512 successful operations, eight independent accounts vs one hot account |
| Optional account admission | #69 61663f2; main alignment dcbe533 | [original run 47753884962](https://github.com/avaargsh/adtech-platform/actions/runs/47753884962), [aligned run 47755185370](https://github.com/avaargsh/adtech-platform/actions/runs/47755185370) |

The aligned #69 push run 47755178255 measured 1024 unique identities,
all completed, zero exhaustion and zero financial drift. Limit 2 improved
matched goodput by 4.93–22.17%, but worsened P99 in all four cohorts and
required 86–147 retries per 64 identities. The aligned PR run also observed
8/64 exhausted identities in PG15 limit 1 trial 0; successful push results
do not establish reliable completion across repeated runs. Keep admission default disabled;
no production tuning or capacity claim. The #69 code is separate from #74
8c8ddeb and must not be advertised as included until its exact blobs and
combined CI are confirmed.

## Reproduce a disposable preview

See [Compose runbook](runbooks/compose-preview.md) for prerequisites, credential
handling and the complete synthetic acceptance. From a fresh checkout of
the intended candidate commit and a new project/volume:

```sh
sh ops/preview/init-env.sh
docker compose build dsp
docker compose up -d --wait --no-build db dsp policy reclaimer
docker compose run --rm -T --no-deps client ready
docker compose run --rm -T --no-deps client authorize
docker compose --profile delivery up -d --wait consumer publisher
docker compose --profile monitoring up -d prometheus
```

Authorization by itself creates no journal/outbox. Use the documented
automated smoke test for a signed billable event and end-to-end receipt.
The smoke test destroys its project's volumes; use a separate fresh
disposable checkout/project with generated credentials and no valuable data.

```sh
COMPOSE_PROJECT_NAME=adtech-preview-test-$(date +%s) bash tests/smoke/compose_preview.sh
```

Stop services without deleting data with `docker compose --profile delivery
--profile monitoring down`. Preserve the .env and volumes together. Do
not print or commit credentials, publish private ports, or regenerate
credentials for a live volume.

## Upgrade and rollback boundary

The Compose bootstrap initializes fresh volumes only. Old volumes fail
closed on the readiness marker, including older schema-14 volumes missing
the preview outbox login. The CI upgrade test proves the specific 0013→0014
migration preserves existing data in a quiescent disposable DB; it is not a
supported online upgrade or a full deployment migration runner. Do not
manually change the readiness marker or rerun bootstrap on existing data.

For any non-disposable environment, require a tested backup/restore,
credential and migration plan and a verified maintenance window before
making changes. Do not restore a stale database independently of its
downstream inbox: cross-database consistency needs separate reconciliation.
No automatic rollback of financial records is provided. Preview failures
should be investigated from logs; never delete a valuable volume.

## Release owner checklist (must use final exact commit)

- [ ] One main-aligned candidate, all intended source, migrations, audit and
  test files retained; no duplicate schema numbers or omitted CI gates.
- [ ] Go build/test/race/vet, trading smoke, PostgreSQL 15/16 and Compose
  workflows all PASS on that candidate. Record run IDs and artifact links.
- [ ] Confirm schema 13→14 row fingerprints, role fault detections, actual
  cross-database capability tests, process/session-loss recovery and both
  independent reconciliation gates ran, not skipped.
- [ ] Confirm full delivery Compose and second event after restart; verify
  no public port bindings, no secret leakage and private metrics only.
- [ ] Record whether optional account admission is included; keep runtime
  defaults unchanged. Include benchmark limitations with any numbers.
- [ ] Normal reviewed merge of the exact tested head, no force or bypass;
  recheck the actual resulting main SHA and its full push CI.
- [ ] Owner approves release notes and the version tag on that verified main
  commit. Mark as synthetic preview; do not claim production readiness.

Initial integration candidate: #74 `8c8ddeb2b8a42368a7f2fb4ffb8bf68245b5f7e1`.
All four exact-head workflows subsequently passed, including [combined PG15/16
acceptance](https://github.com/avaargsh/adtech-platform/actions/runs/47756598522).
PR #74 was merged to main at `911c32942ead6bc7b7128c96b1ea77c581ce434b`.
Final main push CI and release approval must still be verified; the checklist
remains deliberately unchecked until the final release commit is confirmed.
