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
"effective". The V0.2 Compose bootstrap remains schema 14; candidate CI
applies 0015 only after all schema-14 gates. No production migration runner.

## Verified synthetic runtime manifest (AD-CFG-005a)

The separate v1 runtime manifest is limited to the existing private single
`mock` HTTP DSP and first-price demo. It binds tenant, exact partial
snapshot version, fixed versioned auction/adapter behavior identifiers,
canonical literal loopback HTTP /bid endpoint, key reference and trusted
credential revision, admission/fanout and integer nanosecond timeouts.
The compiler accepts no secret material; reference/revision fields must
be identifiers, not encoded secrets. It does not verify the actual secret
revision or executable build. Other adapters, routing schemes, external
endpoints, targeting, mutable credentials, deployment and database pool
settings are outside this format. Changes to the represented behavior
contract require a new format or behavior version; do not silently reuse
a v1 identity.

CompileRuntime derives runtime-sha256 from bounded canonical bytes.
RestoreRuntime requires a separately trusted tenant, runtime digest and
the exact partial projection, recompiles and compares bytes. InstallVerified
rechecks the typed manifest before calling the existing source installer.
The older trusted Install and SQL functions remain available; no privilege
or schema changes are implied. No demo startup, active generation, runtime
ACK, credential resolver, persistent full manifest registry or cross-DB
transaction is implemented here. Before rollout, retain historical
configuration and recover decisions using their original exact version;
a retry with a conflicting configuration must fail closed rather than
re-auction. The manifest is not proof that a running process adopted it.

## Immutable runtime registry and registered reconciliation (AD-CFG-005b)

Config migration 0004 retains the exact full runtime manifest bytes by
tenant/runtime digest, with the immutable same-tenant projection reference.
The typed Go writer verifies both codecs before writing; the restricted
reader restores both documents against trusted identities in one read-only
snapshot. The public projection reconciliation entry restores this recorded
manifest before generation binding and source staging. Historical lookup
does not follow the desired pointer. See the
[reconciliation runbook](../runbooks/config-projection-reconciliation.md).
The source SQL and legacy trusted binding capabilities remain explicit
low-level seams; no worker adoption, effective version, domain
authorization, or durable decision retry loader is implemented.

The convergence gate additionally checks the manifest's structural format,
tenant and snapshot identity at the trusted SQL put boundary, while keeping
exact bytes and strict Go restoration. A separate PG15/16 config-only gate
exercises the runtime writer/reader (without source DB dependencies), eight
concurrent exact writes, mutation trigger and denied partial-role grants.
The existing registered-reconciliation gate remains unchanged in purpose.

## Synthetic runtime materialization (candidate)

The v1 manifest producer key ID now shares the actual signed impression
ingress contract: 1–64 ASCII letters, digits, hyphen or underscore. The
earlier draft compiler accepted some IDs that the runtime could not load;
this candidate rejects those before installation. Canonical bytes and hashes
for already supported IDs are unchanged. No released runtime format is
altered.

`PreparePolicyRuntime` restores the exact trusted tenant/runtime digest and
partial snapshot before resolving the named credential revision. A trusted
resolver returns matching tenant, key ID and revision plus the secret;
mismatches or invalid secret size fail closed. Secret bytes are copied
into process memory and are not in the manifest, and resolver errors are
sanitized. This is not proof that the provider supplied the genuine secret
for that revision; the resolver and its revision provenance remain trusted.
The prepared object derives all supported `PolicyConfig` fields from the
verified artifacts without caller overrides. Publisher, fee and TTL remain
authoritative source policy fields, not additional runtime tuning inputs.

`BuildHandler` constructs the existing local synthetic runtime (including
the decision version equal to the runtime digest). It does not start a
listener, enable traffic, consult an effective version, or send a runtime
ACK. A trusted lifecycle owner still has to gate serving against the current
generation and independently verified source evidence. The existing direct
trusted PolicyTrading path and V0.2 CLI/Compose remain unchanged.

The PG15/16 disposable source integration constructs a handler with real
restricted pools and a loopback mock DSP, issues one synthetic auction,
then verifies an independently installed different runtime digest cannot
re-auction that decision. Reconstructing the old manifest from its exact
bytes recovers the original delivery grant with one total DSP call, one
reservation (101 synthetic nano), no billing and zero reconciliation drift.
This is in-process reconstruction, not evidence of registry persistence,
server restart, rollout/activation, remote secret service, or live spend.

## Persisted historical runtime preparation (combined candidate)

`PrepareRegisteredPolicyRuntime` accepts only an independently trusted
tenant, exact historical runtime digest, restricted runtime registry reader,
and credential resolver. It restores the immutable manifest/projection pair
before resolving the named revision and delegates to the existing prepared
runtime builder. Missing, wrong-tenant, noncanonical, or inaccessible
records fail closed without resolving credentials. It never follows a
desired pointer, substitutes a newer revision, or starts serving.

The combined PG15/16 gate uses distinct disposable control and source DBs:
publish/reconcile two exact registered generations, issue a synthetic
auction under the first runtime, reject the second runtime for the existing
decision before DSP, close the original registry-reader pool, and use the
decision's recorded digest plus a new restricted registry reader to prepare
the first runtime again. Assert the same authorization, one DSP call, one
reservation, no billing and zero financial drift. The fixture reads the
decision with an administrator query; it does not implement a production
decision lookup or gateway dispatch. No actual process restart, real secret
provider, durable retry router, worker ACK, serving cutover, live traffic,
or production migration is implied. The caller remains responsible for
tenant authorization, source database identity and lifecycle fencing.

## Confirmed-generation runtime preparation (AD-CFG-005d)

The staged loader `PrepareConfirmedPolicyRuntime` joins the persistent
registered-generation link (0005), canonical historical bytes, current
control projection confirmation and a fresh independent source policy
readback. It resolves only the bound credential revision and re-reads the
current confirmation after resolution. Missing/unconfirmed or superseded
generations fail closed; no latest-version fallback. A publication after
the final read can still supersede the result: this is observational
preparation, not an atomic generation fence, durable worker ACK, effective
pointer, serving authorization or continuous-health proof.

The combined PG15/16 gate exercises missing and bound-but-unconfirmed
generations, exact current preparation, supersession during credential
resolution, a conflicting-version auction retry before DSP, and a fresh
restricted registry connection recovering the historical digest for exact
grant replay. The mock DSP should be called once, with one reservation,
no billing and zero drift. The test intentionally invokes staged handlers
in-process; it is not a real deployment or traffic cutover. Historical
binding lookup and direct preparation remain trusted recovery primitives,
not authorization to serve new auctions under a stale configuration.

## Historical decision identity lookup (source schema 16 candidate)

The dedicated `adtech_budget_decision_runtime_reader` NOLOGIN capability
may execute exactly `read_decision_runtime(tenant,auction,impression,currency,floor)`.
It returns only the immutable recorded runtime digest for a committed
decision, including no-fill. No raw table read, winner details, decision
write, budget mutation, grant, billing, or existing trader capability.
Currency/floor conflict and unsupported legacy opaque configuration IDs
are errors, not absence. The lookup observes a committed statement snapshot;
absence is not a lock or permission to auction. Tenant identity and
authorization remain trusted inputs; this is not tenant RLS.

`decision.HistoricalReader.Lookup` validates normalized request and digest.
`PrepareHistoricalDecisionRuntime` chains that restricted source lookup to
the restricted control reader and named credential resolution, without a
caller-supplied config version or desired-pointer fallback. It returns a
prepared synthetic runtime only; no HTTP retry router, current-version
selection, concurrent-first-decision coordination, source attestation, ACK,
activation, serving or production migration is provided. Missing decision
is distinct from lookup error or a present decision with missing registry
content. The existing canonical decision and delivery authorities remain
responsible for all financial effects.

PG15/16 first compares all 12 source table fingerprints before/after the
additive 0016 capability-only migration, audits legacy and V0.3 permissions
and drift, then exercises real restricted source login: hidden uncommitted
row, committed winner/no-fill, tenant-scoped keys, conflicts, legacy refusal,
denied trading/financial calls, cancellation and closed connection. The
dual-DB synthetic fixture repeats the historical replay with no supplied
digest, using the distinct source reader and registry reader; admin SQL
only asserts persisted state. Existing source-only, registered and
confirmed-generation tests still run. No V0.2 preview schema change.

## Combined historical decision recovery and current preparation evidence

The independent source 0016 decision-reader and control 0006 preparation
ACK candidates are additive. The combined PG15/16 gate first prepares and
acknowledges generation 1 for one worker incarnation, invokes its synthetic
handler in-process, advances to generation 2 with a distinct runtime and
acknowledges that preparation, then recovers the original committed
decision through fresh restricted source/control readers. The old
authorization replays without another DSP call or financial mutation;
the current ACK remains bound to generation 2. History cannot record
a runtime preparation ACK. Neither ACK nor historical lookup grants
serving authority, implements a production router, or authorizes traffic.

## Request-bound historical replay-only entry (combined candidate)

`PrepareHistoricalReplayHandler` uses the committed decision's normalized
request identity to read its immutable runtime digest and restore the
canonical manifest/projection. It derives the route and bounds from those
artifacts. Unlike full historical runtime preparation, it does not resolve
impression credentials, instantiate a DSP client, accept a billing pool,
or expose impression/metrics/health endpoints. It returns an auction-only
handler for that exact tenant, auction/impression IDs, currency, floor
and recorded runtime version. No caller-selected version or active fallback.

The replay gateway holds a decision-read interface, not a decision writer
or demand engine. It rejects mismatching normalized bodies before any
decision/budget call. It re-reads the committed canonical decision with
the exact version before reserving/authorizing; an absent or failed read
returns unavailable, never re-auctions. No-fill remains no-fill; an
unfinished canonical decision may resume its existing idempotent reserve
and authorize transition. This is not a financially read-only endpoint:
the existing trader and delivery roles retain those authorities. Terminal
reservations cannot expose a grant. The existing first-auction and full
trusted synthetic runtime paths remain unchanged.

The dedicated PG15/16 acceptance gate extends the persisted historical
fixture: a newer configuration conflicts, a fresh historical reader
constructs the request-bound handler, changed IDs/currency/floor and
impression route fail, same grant is recovered with one DSP call, one
decision/reservation/grant and no billing. Unit cases exercise a reader-only
stub, absence/error/no-fill, terminal/unknown, bad route and grant.
The replay-only test also acknowledges both current generations using the
separate ACK capability, and verifies that replay does not alter current
ACK evidence. The candidate Compose preview pins source schema 16, while
V0.2 main remains at schema 14.
No full dispatcher, live serving, global request admission/cache, tenant
authentication, ACK/activation, source identity attestation, real
credentials, or V0.2 changes. Existing control 0006 ACK and source 0016
history lookup remain distinct migrations.

## History-first synthetic auction dispatch (candidate)

`NewHistoricalFirst` accepts the same strict bounded private auction JSON
as the existing gateway and forwards the identical bytes to the selected
handler. Admission covers parsing, key wait, selection and execution.
Within one router instance, requests for the same auction/impression key
serialize regardless of currency/floor; waiters are cancellable, distinct
keys can progress, and the active-key map is bounded by admission.
After acquiring the key it always checks history first. Only a clean
absence calls the injected first-auction selector. Unavailable or
conflicting history, missing runtime, malformed selector result or
cancellation fails closed; no implicit current or fallback handler.

`NewSyntheticPolicyAuctionRouter` binds the trusted tenant to the restricted
source decision lookup and control-registry replay-only builder. It accepts
an explicit trusted new-auction selector instead of interpreting desired,
effective or ACK evidence as permission to serve. No impression endpoint,
listener, worker authentication, activation selection or production
deployment is provided. The existing canonical decision and reservation
authorities remain authoritative. Instance-local arbitration is not
distributed deduplication, a source-side first-decision fence, or a guarantee
after an uncertain/failed first attempt or process crash.

PG15/16 synthetic integration uses separate control/source databases,
actual restricted readers and prepared handlers for two generations:
concurrent same-instance first/retry requests resolve one decision/grant
after a successful first attempt; a changed revision leaves historical
grant unchanged, new key selects the newly prepared fixture runtime,
changed request and failed authoritative reads cannot select first.
Assert two unique DSP calls/decisions/reservations/grants for two keys,
current ACK unchanged, no billing or drift. Unit gates cover normalized
forwarding, fail-closed selection, bounded admission, key cleanup,
cancellation and unrelated-key progress. No new migrations.

## Read-only first-attempt reconciliation (candidate)

On the converged source schema18, join immutable admission claims to their
epoch runtime and the exact canonical decision in a bounded, read-only
repeatable-read report. The source current generation is observed from
epoch receipts. Missing decision remains unresolved regardless of generation.
Expose no tokens or financial amounts, and never infer claim age from the
observation clock. AD-REC-004a adds redacted recovery evidence to this same
snapshot: exact-key prior reservation presence (any state), known insertion
time, and a disposition distinguishing current hold, stale seal candidate,
reservation block, canonical replay, terminal seal and manual review.
No lease or clock condition grants resolution authority; only the existing
explicit source resolver may seal, with exact identity and head CAS.
Additive schema18 records immutable source insertion time for new claims;
canonical schema17 remains unchanged. Pre-upgrade claim insertion time is unknown (NULL), not migration time, and those claims are excluded from age-bounded samples but preserved in exact lookup. Age is not proof of failure.
Separate capability/tenant scope and error handling are documented in the
[operator runbook](../runbooks/first-attempt-audit.md). The observer is read-only; no claim mutation, reclaim, or retry authority is introduced by it.

### Terminal stale claim resolution (candidate source schema 18)

After a claim has committed but no canonical decision is known, absence is
not evidence that DSP did not run. No TTL, reclaim, retry, new token or
automatic re-auction is introduced. The explicit independent resolver role
has one source function and no direct table, trading, projection, budget,
delivery or billing grants. Its typed client validates the exact capability
on the same transaction session before invoking the function.

A caller supplies the original normalized request/runtime, claim generation,
expected current source generation and unique operation ID. Only a
strictly advanced **source** epoch permits a new resolution, not control
activation alone, worker death, elapsed time or a same-digest change without
source projection. The same source admission transaction lock used by
project/claim/record serializes this action; READ COMMITTED is mandatory.
A previously committed canonical winner or no-fill is preserved and returns
ALREADY_COMMITTED, without a resolution receipt. For an exact unresolved
stale claim, the transaction records a canonical no-winner decision under
the original runtime and an immutable STALE_UNRESOLVED resolution receipt
with both generations. SEALED_NO_DELIVERY is a terminal non-delivery
decision, not evidence of a DSP response or an observed auction no-bid.
Historical replay may return the existing public NO_FILL status; the
auditor receipt distinguishes operator seal from canonical no-fill without a seal. No money
is reserved, consumed, released, authorized or billed by the seal.
A preexisting reservation blocks new seal; no legacy financial repair.

Exact successful operation retry returns SEALED_NO_DELIVERY even after a
later source cutover. Mismatched request, operation, generation, missing
claim, higher isolation, unavailable DB and mixed-role caller fail closed.
Only successful seals consume operation IDs. Previously committed history
remains independently recoverable. The old token cannot commit against a
new source epoch and no new worker can claim the sealed key. Losing or
unknown acknowledgement requires exact operation replay, not another
DSP attempt. This is source-only, not atomic cross-DB activation, recovery
of external side effects, a failure detector, global credential revocation,
or proof of DSP exactly once. Earlier legacy arbitrary reservation roles
must not serve the fenced path. Preview schema 18 does not grant a resolver
login or run recovery.

The PG15/16 gate requires the converged source schema 17 only (the earlier
alternative schema18 first-attempt migration is excluded). It fingerprints
all 14 existing source tables during the 17->18 upgrade and explicitly requires the populated source17 fixture (six claims/five decisions), verifies the new
empty immutable receipt table and role ACL, then uses actual separate
control/source pools, a winner, an ordinary no-fill, a stranded claim,
same-digest source cutovers, an actual blocked second resolution backend
and rollback, exact retry, historical replay and zero additional
DSP/financial effects.

Both the read-only first-attempt audit and the narrow admission observer separately report SEALED_NO_DELIVERY
when the exact canonical no-winner has an immutable resolution receipt.
A receipt/decision/claim-generation mismatch is IDENTITY_CONFLICT, not a
successful seal. The read-only report requires source schema18 and never
grants mutation or retry permission. A report is an observation; use
independent original request/epoch evidence for any explicit resolution.

The narrow observer returns the immutable closing generation for a valid seal. The observer and resolver are added together in schema18, without modifying canonical schema17. The observer exposes a zero-valued `closed_generation` for non-seal states and an immutable closing generation for valid seals. Every observation verifies exact role capabilities on the same read-only transaction session and uses one source statement snapshot. After a later cutover, the closing generation remains pinned; an inconsistent receipt on a winner is rejected. The observer remains separate from the forensic auditor and resolver.
