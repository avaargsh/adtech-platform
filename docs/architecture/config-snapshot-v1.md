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

## Durable one-shot first-attempt admission (candidate)

The explicit fenced synthetic constructor uses source schema 0018, following the generation fence 0017, separate
from configuration control migrations. The committed decision remains
authoritative. The router first reads history; only observed absence reaches
the dedicated claim function. It must obtain a positive, explicitly committed
claim and re-read canonical history before new selection. A loser re-reads
history, recovering a committed decision if now present; otherwise it fails
closed. A claim error/cancellation never dispatches the new selector. Existing
history bypasses claim entirely and can recover even if the claim DB handle
is unavailable.

The immutable claim primary key is tenant/auction/impression, independent of
currency, floor or runtime generation; request currency/floor are audit
metadata. A single restricted function-only role can create one claim, not
read claims directly, modify decisions, reserve funds, authorize or bill.
The auditor can read claims; no service can reset them. Each positive claim
is consumed forever even if first selection, DSP, or canonical commit fails.
This is intentional: without trustworthy downstream idempotency or recovery
evidence, retrying a stranded claim may duplicate side effects. No expiry,
lease stealing, rollover or automatic retry. Canonical decisions can still
be replayed if an original attempt eventually commits.

This is at-most-one first path **among cooperating fenced routers sharing the
same trusted canonical source**, not exactly-once network delivery, protection
against direct trader use, generation activation, worker authentication or a
source transaction fence on legacy writers. The unclaimed constructors remain
only the earlier single-instance reference. The combined typed constructor
requires a source-fenced effective auction gate and derives its trusted tenant
from the gate, not an independently injected selector; the source generation
write fence remains authoritative. A missing/stale effective gate can strand
an acquired claim before DSP, by design. No deployment/listener/real traffic,
money or production latency claims. Production readiness requires retained
claim lifecycle/capacity controls and a separate independently verified
recovery protocol. Preview pins schema 18 but grants no claim login and does
not run this router.

PG15/16 gate applies schema18 and fingerprints all 14 existing source tables (including the source generation fence head and receipts)
before/after. Exact role catalog checks, actual competing restricted logins
(one true, one false), immutable rows, tenant/request conflict cases, two
independent in-process routers with separate claim sessions and source-fenced effective gates, one DSP/grant
for overlapping retry, stranded claim, runtime switch, claim outage and
unavailable history are explicit tests. Assert two unique decisions,
reservations/grants, three claims (including stranded), no billing or drift.

### Claim-bound source writer (candidate hardening)

The same unreleased source migration 0018 additionally defines a distinct
claim-bound trader. Claim acquisition uses the exact installed source
generation/runtime and normalized request, a private 256-bit random token
(only its SHA-256 digest is stored), and an explicitly acknowledged
READ COMMITTED transaction. The gateway checks history again, and only
the holder of the request-bound recorder may start demand. No database
transaction spans the network call. The commit transaction takes the source
head share lock again and verifies the immutable claim, generation, runtime,
request and token before using the installed-route canonical decision
function. Source cutover invalidates unfinished claims, including same-digest
generations. Existing canonical replay needs no attempt token.

The typed claim-bound builder rejects older/mixed trader roles, and its
effective gate rejects unclaimed staged tokens. The history-first constructor
does not call the cooperative claim function, so no claim is consumed before
effective worker selection. Its own selected handler claims before DSP.
The new role has exactly five function capabilities, including canonical
reservation and readback, but no raw record, arbitrary reserve, direct table
or billing access. Older cooperative claims cannot be turned into
claim-bound write authority. The previous constructors and credentials remain
synthetic compatibility only; do not use them to serve the claim-bound path.
The source generation/claim gates are not cross-database atomicity,
authentication, global legacy credential revocation, or exactly-once DSP
network delivery. Uncertain/abandoned attempts remain permanently stranded;
no retry, recovery or TTL is introduced.

The PG15/16 gate preserves the earlier cooperative acceptance and runs the
same scenario with independent claim-bound staged handlers and pools, an
independent historical replay trader, negative direct unclaimed/wrong-token/
wrong-floor/high-isolation/stale-generation commits, exact claim bindings,
and the same two unique grants/202 synthetic nano reserved, zero billing
and drift. No additional migration number, preview credential, main merge,
production listener or real money.

## Read-only first-attempt reconciliation (candidate)

The claim/decision audit uses the existing independent auditor capability, no
new migration or grant. A scoped bounded report classifies observed canonical
relationships as unresolved, committed no-fill, committed winner, conflicting
normalized request or bound runtime or unsupported runtime grammar in a single read-only
repeatable-read snapshot. Time is read from the source DB; age is a report
filter only. Each page is a fresh snapshot, not a complete frozen scan.
Optional claim and current source generations identify a stale observation,
not proven decision-generation lineage or eligibility to recover; tokens and
digests are not reported. No retry/release/claim/decision or financial write is available. See
[operator runbook](../runbooks/first-attempt-audit.md) for CLI and evidence
boundaries. Mixed/privileged roles cannot run the reader; the existing
auditor group remains trusted across tenants, not tenant isolation.
