# AD-CFG-001 — route/policy snapshot compiler

V0.3 groundwork, independent from V0.2 release. The compiler is pure Go,
not wired into the gateway, database, or deployment. A trusted caller
supplies one tenant and 1–32 bidder routes, each including campaign,
contract version, currency, publisher, creative, fee basis points and
authorization TTL. Reject duplicate bidder IDs, inconsistent currencies
for a shared campaign/account, invalid IDs, fee outside 0–10000 and TTL
outside 1–300 seconds. New IDs use a bounded ASCII alphabet; this is not
a migration of existing arbitrary IDs. Currency validation is syntactic.

Sort routes by exact bidder ID; encode the fixed JSON struct with
`format=adtech.route-policy/v1` and hash those bytes using SHA-256.
The resulting version is `sha256:<64 lowercase hex characters>`. The
format marker, tenant and every route/policy field are included in the
digest. Never change the canonical encoding of v1 in place. Snapshot
accessors copy all slices; callers cannot mutate compiled content through
the exported API. Input mutation concurrent with compilation is not
supported.

This is a **partial configuration identity**, not the full durable auction
config version: adapter endpoints, timeouts, auction behavior, credentials,
targeting and inventory are not represented. Do not substitute this digest
for the existing gateway version or publish policies from it yet. Future
publication must bind complete configuration, persist immutable content,
verify the expected digest, atomically stage authoritative delivery policies,
and fence rollout/ACK. A retry must recover its original configuration
rather than silently evaluate under a different one. No mutable control DB
lookup should enter the synchronous auction path.

The compiler does not validate that campaign/publisher/creative records
exist or that a tenant is authorized to use them. Those checks belong to
a later trusted control-plane publication transaction. SHA-256 provides
content identity, not producer authentication or authorization.

## Read/restore boundary

`Restore(expectedTenant, expectedVersion, raw)` accepts only exact v1
canonical bytes, at most 64 KiB. The caller obtains expected tenant and
digest from trusted metadata. Restore parses and recompiles, then requires
byte-for-byte equality and matching digest. A digest computed from an
untrusted payload alone is not an authority. Reject noncanonical whitespace,
field aliases, duplicate/unknown keys, omitted or null zero values, unsorted
routes, trailing documents, unsupported formats and invalid policy bounds
even if the provided digest matches those malformed bytes. Never rewrite
persisted data to make verification pass. The returned snapshot owns its
content; callers must not concurrently mutate raw during restoration.
The fixed v1 golden encoding is covered by tests. This codec is not a
persistent registry, signature scheme or rollout mechanism.

## Independent registry

Apply `migrations/config/0001_snapshot_registry.sql` in a separate control
database, not the source financial or consumer database. The schema has a
NOLOGIN owner, distinct trusted writer and reader capability roles, and
no public access. Provision runtime logins separately. The registry stores
exact bytea (not JSONB normalization) by (tenant_id, version), with a
database SHA-256/length constraint and immutable row trigger. Repeated exact
writes converge; conflicting bytes fail. A writer transaction with uncertain
outcome must retry the same identity. The read adapter distinguishes absence
from failure, verifies every returned payload through Restore, and returns
no usable snapshot on failure. The SQL writer is trusted; SQL digest and
size checks do not validate canonical v1 business fields. A caller with that
capability can store malformed digest-consistent bytes, which Go Restore
rejects. Neither writer nor reader role establishes tenant authorization.
There is no mutable active version, policy publication, rollout ACK, cleanup,
database CONNECT isolation or production migration runner in this step.

The separate config-registry workflow provisions disposable PostgreSQL 15/16
services, restricted actual login connections, and verifies eight concurrent
exact writes, read-after-reconnect, absence, direct SQL permission denials,
digest mismatch rejection and semantic restore rejection. It does not
change the source migrations or V0.2 Compose profile.

## Desired publication intent (not activation)

Config migration 0002 adds a per-tenant generation fence and an immutable
operation journal. A distinct trusted publisher role can request a desired
snapshot already present in that tenant's registry. Expected generation zero
means no prior intent. The head row serializes compare-and-swap operations.
An exact operation replay returns its original generation even after later
requests; a different payload for that operation fails. A stale generation
fails; choosing a previous snapshot requires a new operation and advances
the generation. A returned generation is not evidence that it remains current.

The Go publisher verifies the supplied snapshot and commits explicitly; the
reader resolves the desired pointer and immutable bytes within a read-only
repeatable-read transaction and runs Restore. A trusted SQL publisher can
reference a digest-valid but semantically malformed registry entry, so a
desired pointer is never authority to activate. Reader validation fails
closed. No source financial policy installation, complete auction config
binding, active version, worker ACK, tenant authentication or cross-database
atomicity is provided. A subsequent activation protocol must obtain evidence
of authoritative policy installation and runtime adoption for the same
generation before marking anything effective. No V0.2 runtime change.

## Source authority policy projection installation (V0.3 candidate)

Source migration 0015 creates an immutable installation manifest keyed by
tenant and target runtime version, and restricted installer/verifier roles.
The trusted caller must supply a separate `runtime-sha256:<digest>` identity
for a complete runtime configuration. The current partial route/policy
compiler does not compute or prove that complete identity. The Go installer
first validates the partial snapshot via Restore; SQL checks the digest,
tenant, shape, bounds and registered account/currency. In one transaction,
the manifest and all projected rows in the existing delivery_policy table
are written. The existing billing and authorization functions are unchanged.
Exact retries verify the complete row set, conflicting targets and existing
unmanifested policy rows are rejected. Independent readback compares receipt
bytes and every projected policy row plus exact count. Neither installation
nor readback changes budget balances or grants delivery by itself.

The source SQL installer is a trusted capability, not an authenticated
control-plane publication service; its parser does not enforce every Go
canonical JSON rule. The receipt demonstrates a particular source projection,
not provenance of the complete runtime digest, current desired generation,
tenant authorization, or runtime adoption. No generation reconciliation
or cross-database transaction is claimed. Future orchestration must bind
the verified complete configuration and current generation to this receipt
before enabling runtime loading. The source trader remains a trusted
capability, so this is not an independent enforcement barrier against a
trader choosing a known installed version. Never interpret "installed" as
"effective". The frozen V0.2 Compose bootstrap remains schema 14; the integrated V0.3
candidate expects schema 15 on fresh volumes. Candidate CI proves the 14→15
upgrade separately from Compose; no production migration runner.

## Generation-bound verified projection evidence (not activation)

Control migration 0003 records immutable evidence for exactly one desired
generation, using the same tenant row lock as publication intent CAS. The Go
recorder first uses the independent source verifier to read the committed
manifest and exact policy set, then records the tenant/generation/snapshot
digest, runtime target and verified count in the control DB. The snapshot
digest is derived from the immutable referenced intent on readback. A
different runtime target or count conflicts; repeated exact results converge
only while the generation is current. A superseded generation rejects even
an exact retry, including when the next intent references identical bytes.
Previous evidence remains historical; a reader returns no current evidence
until the new generation is independently verified. The reader resolves and
restores the immutable partial snapshot in one repeatable-read transaction.

The trusted recorder capability is separate from writer, reader and publisher.
Direct SQL recorder calls can assert evidence without executing Go source
verification. The control DB cannot independently prove source provenance,
deployment database identity or full runtime digest. The two commits are not
a distributed transaction: a crash after source verification can leave no
control evidence, and privileged source drift after observation is not
excluded. Retry exact inputs while the intent remains current; do not infer
activation from a successful call or a readback, which can be superseded
immediately. No active pointer, runtime acknowledgement, tenant authentication,
trader enforcement, source schema change or billing behavior is added.

The PostgreSQL 15/16 budget workflow provisions a separate logical control
database after schema-15 source checks, with distinct actual restricted
logins. The cross-database test exercises missing/wrong projection rejection,
exact retry, target conflict, current-only readback, same-snapshot generation
advance, observed stale-recorder row-lock overlap, permission denials and
zero financial reconciliation drift.
