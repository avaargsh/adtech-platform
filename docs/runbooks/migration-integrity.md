# AD-MIG-001: Preview migration file integrity (source20 / control9 / consumer1)

The first migration-governance slice verifies the **trusted release's exact
SQL inputs** before any database connection in each existing preview
bootstrap. It does not execute an upgrade, create a migration history table,
infer the current database version, or replace the source financial authority.

| Database | Accepted SQL sequence | Manifest |
| --- | --- | --- |
| Source | 0001–0020, selected source 0017 lineage | `migrations/SHA256SUMS` |
| Control | 0001–0009 | `migrations/config/SHA256SUMS` |
| Consumer (optional) | 0001 | `migrations/consumer/SHA256SUMS` |

The existing exact filename allowlists and schema/readiness markers remain
unchanged. Each independent bootstrap invokes the same read-only verifier from
a read-only Compose mount, requiring one ordered SHA-256 digest per expected
SQL filename. Missing/extra/reordered/duplicate/malformed entries, changed
bytes, or symbolic links fail before migrations or seed SQL. The separate
hard-coded source17 digest also remains enforced; rewriting its manifest
entry does not bypass that lineage anchor.

Verify all three manifests without connecting to any database, from the
repository root:

```sh
for scope in migrations migrations/config migrations/consumer; do
  (cd "$scope" && sha256sum --strict --check SHA256SUMS) || exit 1
done
python3 -m unittest discover -s tests/smoke -p 'preview_*_test.py' -v
```

The static tests invoke each real bootstrap with a disposable SQL invocation
marker, independently modify every SQL file and verify no SQL is invoked.
Hosted Compose must additionally exercise actual fresh database
initialization and the unchanged runtime lifecycle.

**Trust boundary:** the manifests are reviewed release files, not signatures
or evidence of already-applied database contents. A party able to rewrite both
a migration and its manifest can defeat that check (except the separately
pinned source17 digest). Do not regenerate manifests to silence drift in
previously accepted migrations, run against live funds, or infer upgrade
safety from a successful file check. Future migration additions must append
reviewed SQL and hashes to the appropriate independent chain, update its
exact bootstrap allowlist and schema version, and pass real PG15/16 and
Compose checks.

Existing preview volumes are not upgraded by this change. No rollback,
automatic apply, cross-database transaction, concurrent upgrade or production
migration runner is provided. Schema history/receipts, read-only database
version attestation, explicit upgrade plans and lock/recovery policy require
separately reviewed increments before upgrades are enabled.
