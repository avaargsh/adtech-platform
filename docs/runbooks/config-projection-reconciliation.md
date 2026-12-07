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
interfaces; the typed method is not an authorization cutover. Full
manifest bytes are not stored by the control database in this change.
A trusted caller must retain/recover them for exact retry; source receipts
and control confirmations are not full manifest persistence or evidence
of runtime adoption. No active pointer, worker ACK or distributed
transaction is implied.

## Historical runtime manifest registry (config 0004)


The independent control migration `0004_runtime_manifest_registry.sql` adds
an immutable exact-byte registry keyed by tenant and runtime-sha256, with a
same-tenant projection foreign key and DB digest/size constraints. Writer
and reader are distinct capabilities without direct table access; the reader
returns both byte sequences from one read-only MVCC snapshot and restores
both with canonical codecs. Registry absence and read/verification failure
are distinct. SQL also checks the manifest's string-valued format, tenant
and snapshot identity against the row's bound metadata after verifying the
bounded exact digest. JSONB is used only for that structural validation;
raw bytes remain immutable. Trusted SQL writers can still store structurally
correlated, digest-valid noncanonical documents (for example whitespace
changes), but the Go reader and orchestration reject them. The registry
does not authenticate the credential revision, verify actual executing code,
authorize tenants or prevent a compromised trusted SQL capability from
asserting evidence. It stores no credential values in the supported Go format;
trusted identifier fields must not carry secrets.

The registered bind function checks the matching registry row in the
binding authority before entering the same generation fence as 0003. No
source transaction occurs until both full manifest verification and current
binding commit. Historical manifest retention enables same-identity restore
after reconnect, credential revision changes and future retries using known
runtime version; this is not yet a durable-decision retry loader. An old
runtime version can be staged again only for a freshly desired generation,
not by rewinding a publication head. The existing confirmation reader
reports projection installation evidence only, including legacy opaque
confirmations, and must not be used as full-runtime or activation proof.
No runtime activation, worker ACK, gateway loading, credential resolution,
production DB migration, source schema change or V0.2 change.

For new durable orchestration use `ReconcileRegistered` with exact tenant,
generation, snapshot digest and runtime digest. It restores the registry pair
before any binding and reuses the same verified reconciliation implementation
as `ReconcileVerified`, with the additional registered-bind precondition.
The existing `Reconcile` and `ReconcileVerified` remain trusted low-level
projection-only and caller-retained-manifest entry points respectively; they
are not the durable registered path or production activation authority.

## Recover an already bound generation

ReconcileBound accepts tenant, generation and the restricted runtime registry
reader. It reads the exact recorded target joined to its immutable registered
manifest, closes the read transaction, then uses ReconcileRegistered to
restore both documents and re-enter the current-generation fence. It does
not require a caller-retained runtime digest or bytes. An unbound generation,
a hash-only binding without matching registry content, malformed content or
a superseded generation fails closed. Before migration 0005 this lookup could recover a legacy binding that had
matching registered bytes. Migration 0005 narrows that behavior: require an
explicit registered-generation link even when the registry contains that
same runtime hash. No inferred legacy backfill.
The lookup is historical, not permission to activate. Registry and binding
authority connections must address the same trusted control database.
The PG15/16 acceptance adds reconnect recovery after source rollback and
checks restricted lookup, stale and unbound rejection. No duplicate manifest table, active pointer or runtime ACK.

## Recovery of exact registered generation (config 0005)

The registered path atomically records an immutable generation link while
holding the existing publication lock. Full canonical bytes remain only in
0004's content-addressed registry; both exact foreign keys tie the link
to the generation's binding and matching runtime manifest. No legacy
hash-only bindings are backfilled. An explicit registered reconcile for
the same current exact target may attach a link; a different target cannot
replace the binding. The trusted SQL capability can still assert a link
without Go canonical verification, so this is not runtime attestation.

After a bound attempt fails, a fresh process uses ReconcileBound with a
trusted tenant and generation plus the restricted runtime registry reader.
BoundRuntime restores both exact byte encodings from the linked registry in
one read-only repeatable-read transaction. The registered reconciler then
re-enters the original generation and source confirmation fences. A stale
generation remains historical and cannot be newly reconciled; an absent
link requires the original explicit registration/reconciliation request.
A registered manifest without a linked generation is not a bound attempt.
The PG15/16 test covers missing accounts, reconnect without caller-held
target/bytes, exact retries, historical restore and stale rejection, legacy
distinction including a matching registered hash, trusted malformed bytes,
permission denials and zero financial drift. No activation authority.

## Standalone runtime registry acceptance

The independent configuration workflow applies the same single migration
0004, preserving the registered-binding and distinct runtime-role design.
It exercises actual restricted runtime and partial registry logins in
PostgreSQL 15 and 16 without provisioning source tables: eight concurrent
exact writes, independently reopened historical reads, digest and structural
rejection, exact-byte canonical rejection, direct table/function permission
denials, and mutation-trigger rejection in the disposable administrator
session. The existing separate source/control gate still exercises registered
reconciliation, stale generations and financial invariants. Migration 0004
is a single V0.3 candidate, not an additional migration alongside the
registry-only candidate. These checks do not establish tenant authorization
or a runtime activation capability.

## Prepare a known historical runtime (combined candidate)

Use `PrepareRegisteredPolicyRuntime` only with a separately trusted tenant
and exact runtime digest, for example the identity from a durable decision.
It reads the full registry pair using the restricted runtime reader;
registration alone is not proof of a bound generation or source installation.
The helper does not read a decision, pick an active version, reconcile,
acknowledge a worker, or authorize traffic. The explicit PG15/16 synthetic
gate demonstrates new control-reader connections and exact historical
authorization replay, not a live retry router or process restart.

## Runtime preparation ACK (config 0006 candidate)

A confirmed preparation carries its exact tenant, generation, snapshot and
runtime identity internally. BuildAndAcknowledge first constructs the
synthetic handler, then records an immutable per-worker ACK through a
distinct restricted control capability. SQL uses the same publication head
row lock as intent and confirmation and requires a registered link and
matching confirmation. Exact current retries converge; stale attempts,
including previously acknowledged workers, fail closed. The current read
restores both canonical documents and never presents historical ACKs as
current. No handler is returned if the ACK fails or its outcome is unknown.

Worker ID is trusted instance metadata, not authenticated by this role.
Direct trusted SQL can assert preparation without constructing a handler.
ACK is point-in-time evidence, not a live process, heartbeat, credential
attestation, active pointer, traffic grant or distributed transaction.
Use a fresh worker instance ID for a new worker incarnation. The generation
can advance immediately after ACK commit; a separate fenced activation
and runtime serving protocol is still necessary. Source schema 15 and
V0.2 stay unchanged.

PG15/16 acceptance builds a confirmed handler without serving it, rejects
failed builds and historical-only preparation, proves exact ACK retries,
observes actual backend lock contention with a publisher, rejects delayed
ACKs after supersession, checks independent worker identities, immutable
rows and restricted roles, and checks zero funds/financial drift.

The same-digest generation acceptance additionally requires a new ACK after
publication of identical manifest bytes, rejects confirmed legacy bindings
without a registered-generation link, and observes that a rolled-back ACK
never becomes readable in an independent restricted connection. A trusted
SQL-only malformed-manifest ACK is deliberately inserted in a disposable
fixture; canonical current readback must reject it, even when the stored
digest matches those bytes. This is a verification of fail-closed readback,
not proof that privileged SQL assertions are authenticated.

The independent configuration registry PG15/16 gate exercises the reverse
lock order using restricted ACK and publisher sessions: a tentative ACK
holds the tenant head while a publisher waits, with actual overlap observed
via pg_blocking_pids. A separate reader cannot observe uncommitted ACKs.
When ACK commits, the waiting publication advances the generation and
retains historical evidence only; when ACK rolls back, the successor
advances without any ACK row. A different tenant can publish while this
head is held. The fixture asserts source confirmation through the trusted
controller capability, so the existing source/handler gate is still
required. This test adds no activation or source schema change.

## Effective runtime activation (config 0007 candidate)

The effective head is distinct from desired publication and from handler
serving state. An explicit trusted activation operation names the desired
generation, exact snapshot and runtime hashes, expected previous effective
generation, and a nonempty unique set of 1–32 worker incarnation IDs.
The control transaction locks the same publication head as publication and
ACK, requires the exact registered/confirmed binding and each named worker's
immutable ACK, records the operation and worker evidence using foreign keys,
and advances the separate effective head atomically. The same current
operation and normalized worker set are idempotent; conflicting operations,
CAS conflicts and stale-generation attempts fail closed. A new desired
publication leaves the old effective head unchanged until a new activation.
A rollback is a new increasing generation using the old immutable bytes,
never a pointer rewind. A restricted runtime reader restores the exact
effective manifest and projection in one read snapshot, not the current desired.

The activator role cannot directly mutate the receipt, worker evidence or
head. The typed entry revalidates canonical bound content; direct trusted
SQL can still assert operation authority and worker metadata. The list is
an explicitly supplied required set, not independently discovered worker
membership/quorum or identity authentication. ACK is not continuous health.
The effective pointer does not grant permission to serve, fence in-flight
requests, or modify a live handler. No CLI/Compose, source schema, or trading
runtime changes. PG15/16 gate exercises partial ACK refusal, CAS and exact
retry, transaction rollback, observed lock overlap, historical rollback via
new generation, role isolation and zero financial drift.

## Independent effective-head concurrency acceptance

The config-only PG15/16 workflow applies 0007 after the existing ACK
acceptance and provisions an actual restricted activator login. A pending
activation holds the publication head; an independent publisher must wait
on that exact backend (verified with pg_blocking_pids), while an unrelated
tenant publishes. Before commit, the effective reader and receipt counts
show only the prior committed state. Commit retains the new historical
effective target after desired advances; rollback leaves neither receipt
nor worker evidence and preserves the former effective head. Identical
runtime digests across generations do not substitute for fresh ACKs.
A second activation operation waits on the same head and loses the CAS;
an exact current retry converges without adding evidence. Fresh reader
connections recover the committed target. Fixture confirmations and ACKs
are trusted claims, not source or worker health evidence; the separate
source/handler acceptance remains mandatory. No serving permission is added.

## Additional activation acceptance

The same effective digest does not waive the desired generation fence. A
blocked attempt on the prior generation fails when a successor commits;
the last effective evidence remains readable until new exact ACKs and CAS
advance it. The PG15/16 gate also asserts that trusted direct SQL may create
a structurally correlated noncanonical activation, but typed activation
and canonical effective readback refuse it. A closed independent control
reader returns failure, not absence, and cannot activate a target. No
second 0007 migration is included. Source schema 16 remains independent.

## Activated historical replay integration

The request-bound historical replay-only entry is exercised after two
explicit effective generation transitions in a distinct synthetic tenant.
Preparation and ACK do not activate the first runtime, and publication
and preparation of the second retain the old effective runtime until the
controller executes the exact activation CAS. The second prepared handler
rejects the first decision's version; replay-only recovery uses the
historical request and restricted readers, not the effective digest.
The replay cannot consult DSPs, resolve a credential, or store a new
decision; canonical reserve/authorize retains its original idempotent
semantics. Independent readback keeps the second effective receipt, two
activation receipts, two worker evidence rows and the current ACK;
the original decision, grant, reservation, zero billing and zero drift
are asserted. Synthetic handlers are invoked directly in the fixture,
not selected by a serving router. This is not a traffic or liveness fence.

## Effective auction admission (synthetic local gate)

`BuildAndStageWorkerRuntime` builds the exact confirmed handler and records
its ACK before returning an opaque worker/generation token. No handler is
exposed by the token. `EffectiveAuctionGate.Adopt` observes the independent
canonical effective receipt and installs only the selected worker's exact
generation/snapshot/runtime. Local atomic CAS never rewinds a generation.
A new desired publication alone does not disturb the previous effective
handler. Every POST auction obtains a bounded fresh control read and pins
the matching immutable local handler once. If the read fails or the new
effective generation has not been adopted, return 503; never fall back to
cached stale authority. An admitted in-flight request continues on its
captured handler, including after a subsequent activation.

Only the private synthetic auction path is covered. Admission linearizes at
the effective read snapshot; this is not an atomic cross-DB write fence,
worker authentication/heartbeat/lease, globally serialized first decision,
production-ready latency, or a network deployment. A separate historical
request-bound replay handler (without a demand engine or decision writer)
recovers committed decisions without choosing the latest runtime; this gate
does not automatically route historical attempts. Original idempotent
reservation/authorization and finance constraints remain authoritative.
Impression/billing routes are not exposed. Real traffic, CLI and source schema
are unchanged by this local gate.

The unit gate pins an in-flight handler over a same-digest generation change;
the disposable PG15/16 gate checks an actual selected/ACKed staged worker,
old-effective/new-desired separation, stale/adoption gaps and closed authority
pool refusal, three exact decision versions/grants, explicit historical replay
without another DSP call, 303 synthetic reserved nano, no billing and zero drift.

## Effective history-first synthetic router

NewEffectivePolicyAuctionRouter binds the trusted tenant of one
EffectiveAuctionGate to the existing request-bound historical router.
History is checked first on every admitted exact key; a committed
historical hit never checks current activation or consults a DSP.
Only clean absence reaches the local gate, which independently requires
the selected effective generation and worker. Lookup, restoration,
identity conflict, or unavailable authority fail closed, never falling
through to an alternative first selector. History and effective read
pools may be independently unavailable.
The combined PG15/16 test exercises the same tenant under distinct
generations: unactivated refusal, selected/adopted g1, desired-only g2
while g1 remains effective, activation gap that rejects unseen requests
but permits exact historical replay, g2 adoption, and three unique
synthetic decisions/grants. A closed historical reader refuses new
requests even with a healthy gate; a separate closed gate reader refuses
new requests without breaking independent historical reads. The final
effective receipt and ACK remain g2; activation and worker receipt counts
stay two; 303 synthetic nano reserved, zero consumption, no journal
or reconciliation drift. The original gate integration (including counted first selection) and
standalone history-first tests are retained.
This is an in-process opt-in composition, not a live listener, source-side
generation fence, global first-decision serialization, worker lease,
authenticated identity or liveness. No production latency or traffic claim.

## Source decision admission fence (source 0017 candidate)

Control EffectiveRuntime is not the data-plane cutover point. The source
controller reads the explicitly requested effective generation with canonical
manifest and projection, then advances an independent source head by CAS.
The source transaction verifies exact already-installed projection bytes and
records an immutable receipt referencing that installation. Exact current
operation retries converge; conflicting/stale operation IDs and predecessor
CAS fail closed. The cross-database observation is trusted and not atomic;
the source head may lag the control head. No generation rewind is allowed.
A newer control effective observation can supersede a pending replication;
the source enforces only its own monotonic head, not current control liveness.

For the new restricted fenced trader, absence of a committed decision
requires a matching source generation before starting demand. That check is
advisory: source cutover can occur while DSP is in flight. The first-decision
commit takes a shared source head row lock and rechecks exact generation and
runtime digest in the same transaction as the original canonical decision
function. Cutover takes an exclusive lock. Once cutover commits, stale
first-decision calls fail (even no-fill and same-digest generations). Calls
committed before cutover may complete via their immutable canonical decision;
historical replay never requires an active generation. Canonical reservation
wrapper admits only an exact registered committed winner, not an arbitrary
unbound proposal. Delivery retains its independent existing policy/lease
authority. This is decision admission, not cancellation or drain of in-flight
DSP work, a request lease, worker authentication, or per-decision generation
attribution. BuildAndStageFencedWorkerRuntime constructs an auction-only handler before
ACK and adopts its opaque token via EffectiveAuctionGate. Explicit worker IDs
are trusted metadata, not authenticated process identity. Fenced historical
replay uses a request-bound no-demand handler and canonical reserve only.
The new fenced gate rejects legacy staged tokens, and the fenced history-first
router composes only that gate with the restricted historical replay path.

The two new source capabilities have no raw table rights or membership in
legacy trader roles. Legacy V0.2 and synthetic preview Trader privileges
are deliberately preserved for compatibility; they can bypass the fence
and MUST NOT be supplied to the new serving path. The preview only applies
schema17 bootstrap, without configuring the source head or new logins.
Production cutover, real credential rotation/revocation, worker authentication,
tenant isolation and in-flight drain remain future gates.

PG15/16 checks preserve all 12 preexisting row fingerprints on quiescent
schema16->17, audit exact restricted privileges and empty new tables. The
runtime fixture separately stages control and source, tests future and absent
fence refusal before demand, a real in-process synthetic DSP call crossing
cutover, exact old grant reuse, fresh new grant, actual blocked decision
backend on tentative cutover (commit and rollback), same-digest refusal,
canonical reservation, role isolation and zero drift. This gate constructs the fenced handler before recording each ACK and
invokes only synthetic in-process HTTP; it is not a listener deployment.
