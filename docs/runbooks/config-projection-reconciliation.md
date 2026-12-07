# V0.3: source projection reconciliation (candidate)

The control registry and source financial database are independent authorities.
Configuration migration `config/0003_projection_confirmation.sql` does not
belong in the source migration manifest. The source remains schema 15.

For a trusted caller's exact `(tenant, desired generation, snapshot version,
runtime version)`:

1. Read and restore the desired snapshot from the control registry. No implicit
   adoption of a newer desired generation is allowed.
2. Bind the runtime target durably in the control DB, holding the same tenant
   head row lock as publication. The generation's target cannot change. A
   conflicting target requires a newly published generation.
3. Install the projection in the source database using the restricted installer.
   Commit independently, then read back the exact installation manifest and
   complete projected policy set using the separate restricted verifier.
4. Record confirmation only under the current desired generation's head lock.
   A stale generation cannot be newly confirmed, even when its source install
   succeeded. An exact retry for the current generation is idempotent.
5. Read current confirmation as observational metadata only. When a new desired
   generation commits, an old confirmation is no longer returned by this read.
   Its immutable historical record and staged source rows remain.

Failure before binding leaves no binding; failure after binding may leave an
unconfirmed binding. A source commit might succeed despite a lost response or
failed verification. Retry the identical tuple; do not delete source evidence
or change the binding. If a newer publication commits during installation or
readback, the final fence rejects the stale confirmation. A rollback to a
previous snapshot is another desired generation; it can reuse its exact
immutable source runtime target.

No distributed transaction, background poller, runtime loader, worker ACK,
effective-version pointer, or runtime activation is implemented. The full
runtime hash is supplied by a trusted caller, not independently computed here.
The control reconciler's SQL function capability is trusted to report a source
verification; the control DB cannot independently attest cross-database
readback, and guarantees do not cover a compromised reconciler or privileged
database administrator. The stored confirmation is point-in-time evidence, not
continuous source health or authorization. Existing trusted traders can still
refer to staged versions. Do not expose these credentials to traffic handlers.

CI runs the reconciliation test in PostgreSQL 15 and 16, provisioning a
disposable control database alongside the existing source database (distinct
DBs in the same test cluster). It uses real restricted logins, simulated
unavailable source readback, exact retry, a deterministic cross-database
supersession interleaving, historical record counts and financial invariants.
There is no change to V0.2 release, Compose credentials or activation.

## Confirmation consistency gate

The trusted control SQL function now checks the asserted route count against
the registered immutable snapshot bytes before recording it. This is a
structural check, not proof of remote verification. The Go confirmation
reader also restores the referenced canonical snapshot within the same
read-only repeatable-read transaction; malformed or count-inconsistent
observations return no usable confirmation. The PG15/16 gate rejects wrong
counts at the SQL seam, injects a digest-consistent malformed snapshot through
the trusted capabilities, overlaps a real publisher transaction with a
confirmer (observed via pg_blocking_pids on exact backend PIDs), and checks
that four concurrent exact retries converge. Any recorded confirmation still
represents historical installation evidence only, never activation.

## Typed runtime manifest orchestration

Use ReconcileVerified with an exact verified runtime manifest and desired
generation. It restores the manifest against the current canonical snapshot
before any durable binding, installs through InstallVerified, reads back
through the independent source verifier, and confirms under the existing
generation fence. A failed verifier leaves a durable target and staged
source installation, but no confirmation. Retry the identical manifest
and generation. A new credential revision requires a new runtime target;
a conflicting target for an already bound generation is rejected.

The existing Reconcile and SQL capabilities remain trusted low-level
interfaces; the typed method is not an authorization cutover. No active
pointer, worker ACK or distributed transaction is implied.

## Durable manifest recovery (config migration 0004)

ReconcileVerified atomically binds the desired generation and persists the
exact bounded canonical runtime manifest bytes before source installation.
The manifest row has an immutable exact foreign key to the binding tuple
and a database identity constraint over the bytes. No secret value or
secret hash is part of the supported Go format. The SQL reconciler is
trusted: structural and digest checks do not themselves enforce canonical
Go semantics, credential provenance or source attestation.

A failed source transaction, lost source ACK or unavailable readback may
leave a committed binding and manifest. A new process using the restricted
reader and reconciler can call ReconcileStored(tenant, generation), which
restores the same snapshot and manifest from the control DB, then retries
ReconcileVerified with the original identity. If no binding manifest has
committed, recovery by generation is unavailable; retry the original
caller input. If a new desired generation has committed, retrying the old
generation fails closed. BoundRuntime provides historical readback by
generation, not a lookup by auction decision runtime hash; it verifies
both exact byte encodings within one read-only repeatable-read transaction.
Legacy hash-only bindings do not manufacture manifest bytes. A typed
retry may attach verified bytes to the same current exact binding; it
cannot change the bound target.

The PG15/16 gate exercises source rollback after manifest commit, distinct
reconnected read/reconcile sessions, generation-fenced recovery, historical
bytes after supersession, missing legacy bytes, SQL hash corruption,
semantic malformed manifest rejection, immutable rows and restricted role
denials. Source schema 15, funds, Compose and V0.2 remain unchanged.
No process loads this configuration into the live auction path yet.
