# AD-REC-003 — Source-local Worker Incarnation Lease fence

**Status:** control9 evidence (#143), source19 projection (#145) and source20 opt-in/transaction enforcement (#146) accepted. See [AD-REC-003d1](projected-worker-lifecycle.md) for the projected renewal lifecycle; deployment rollout remains pending.
**Base:** AD-REC-002, PR #141, commit
`9c42a2083b66749d1b040b8d83cf1936aadf2190`.
**Prerequisites:** AD-REC-001 (source schema 18), AD-REC-002 (control schema
8) and their exact-head delivery gates. Select migration ordinals only after
the parent contracts are accepted and the current main/open PRs are checked.

## Problem and evidence

Control and source are independent PostgreSQL databases. Control owns the
effective generation, selected workers and their incarnation lease.
Source owns admission epochs, one-shot auction claims, canonical decisions,
reservations, authorizations and accounting. Control lease observation and
the existing local readiness/drain gate are valuable **preflight** checks
but do not authorize a later source transaction. The source17/18 claim
and record functions test the current source epoch, selected worker and
private claim token, not control lease identity or lifetime.

Two disposable PostgreSQL 16.16 reproductions on the #141 tree (source17
and then source18, both with control8) used the existing two-database `TestPostgresConvergedAuctionAdmission` fixture and its real
restricted trader, control reader and controller logins. After supervisor
renewal to revision 2:

1. Observe lease live through the restricted control reader.
2. Use `decision.NewFencedStore(trader, tenant, 1, runtime, worker)` to create
   a distinct claim.
3. Revoke the exact control lease (revision 2 -> 3); read back live=false.
4. Call `Claim` on another distinct request and `Commit` with the claim
   from step 2 and a nil winner.
5. Query the two diagnostic keys from source with the fixture auditor/admin.

On the predecessor, the second claim and first claim's record both succeed.
The two diagnostic keys have two source claims, one canonical no-winner
decision, zero reservations, and zero reconciliation violations. This is
an intentionally red source-local enforcement requirement, **not** a
failure of the existing control-gate contract. No extra DSP call was made
by the probe, no real traffic or funds were used. Do not add an assertion
that this behavior must remain possible after lease enforcement is enabled.

## Decision

Keep one admission authority. Extend the existing source admission lock,
claim, epoch and decision chain, rather than add another decision or
reservation record. A source-local lease grant is a narrowly scoped,
expiring **projection** of independently read control lease evidence, not
an independently issuable worker lease. Control and source each have their
own explicit transition; control revocation alone is not source revocation.

Separate deployment intent from a granted identity:

- A monotonic, per-tenant source enforcement marker is written under the
  existing source admission lock by an independent operator capability.
  For opted-in tenants, *all* new claim/record entrypoints must require a
  valid source grant; the preceding unleased functions cannot bypass it.
  There is no disable/backslide API. Later source epoch projection does not
  reset this marker. The default preview is unchanged until explicit
  controlled rollout.
- The immutable scope of a grant is tenant, source/config generation,
  runtime/snapshot digest, selected worker, control lease ID, and a unique
  source login incarnation. The source grant references the already
  installed source epoch; the selected worker list is authoritative there.
  A grant cannot advance the epoch, install a policy, create a control
  lease, or select an arbitrary runtime. Same-digest new generations are
  different identities.
- The worker never receives the projector credential. A new restricted
  leased trader capability has only the leased claim/record functions and
  the exact canonical read/reserve capability needed for its existing
  history path. Use separate login credentials per incarnation, bound by
  the trusted provisioner to the grant. Require the real session login,
  not an asserted worker name or merely the current SQL role. Record and
  check both catalog login name and identity (OID) while it exists; a
  missing role or mismatched name/OID fails closed. The provisioner must
  revoke before login rename/drop/rotation and never reuse role identities
  or credentials; catalog identity is not a permanent hardware identity
  or evidence that a rename never occurred. Do not allow a connection
  pool to impersonate the login. This is trusted synthetic provisioning, not
  authenticated remote worker attestation or tenant authentication. Existing canonical history/reserve access is
  a trusted service capability, not tenant-row authorization.
- Use the established restricted-role catalog contract on the actual
  transaction session (roles, login flags, schema, exact function ACLs and
  grant options, no direct table/column/sequence privileges). Enforce the
  login/grant binding inside SQL, not solely in the Go constructor.
  No worker, resolver, delivery, billing, or epoch projector role may
  issue/renew a source grant or change the enforcement marker.

## Lifetime, revisions and evidence transfer

Do not calculate a new full TTL on the projector's receipt of a delayed
control read. Do not compare control wall-clock timestamps directly to
source timestamps without a clock contract. Proposed bounded handoff:

1. Under the source tenant lock, an independent lease projector obtains a
   short-lived, single-use source observation challenge for the exact
   identity and expected current source revision (0 if absent). The source
   records the challenge time with its database clock and a unique ID.
   No grant or claim is created by the challenge. Limit outstanding
   challenges per selected identity; replacement invalidates the prior
   challenge, and expiry does not accumulate actionable challenges.
2. After the challenge commits, the projector performs an uncached,
   restricted READ COMMITTED control observation. The control-side read
   must return the exact effective identity, lease revision and
   conservative remaining lifetime from a single database-clock sample,
   or a non-live result. Control schema9 implements this read through a distinct function-only
   evidence reader returning the exact activation operation, digests and
   revision with whole milliseconds floored at the database sample. The
   boolean `worker_lease_live` alone is insufficient. No worker-supplied evidence,
   stale read, local deadline, ACK alone or desired generation qualifies.
3. If live, the projector submits that evidence with the challenge ID,
   expected source revision and an operation ID in a separate source
   READ COMMITTED transaction. Under the tenant lock, verify source epoch,
   worker, incarnation/login, challenge freshness/identity and CAS;
   accept only a positive bounded lifetime (<=60s) and strictly newer
   control revision for a renewal. Source deadline is at most
   **challenge creation time + conservative remaining control lifetime**
   (floor and subtract a safety margin for clock-rate uncertainty). Source19 uses a fixed five-second observation challenge, whole control
   milliseconds and a 1000ms margin (accept 1001–60000ms, max source
   lifetime 59s from the challenge). The timing bound depends on combined
   elapsed-time uncertainty below the margin, not synchronized clocks.
   Require positive residual lifetime with no silent default.
   Reject if already elapsed at source, even for a first grant. The budget
   for a round trip counts against the deadline; receipt never creates a
   fresh TTL. A single-use challenge and exact operation receipt prevent
   delayed or duplicate observations from extending authority.
4. Grant revision moves monotonically; gaps may reflect control renewals
   not projected, but a stale/equal revision may only recover an already
   committed exact operation outcome, never extend or reactivate it.
   Renewal may shorten the deadline. A source grant that has expired
   before renewal, or has been terminally revoked, cannot be revived in
   the same incarnation/generation. Recovery needs deliberate generation
   transition, not automatic issuance or lease-ID replacement.
5. The source projector is trusted to perform the fresh read after the
   challenge, using separate restricted pools. The typed Observe method
   commits before reading control, and returns an opaque attempt for Apply.
   Exact operation replay or independent Receipt lookup recovers a durable
   result, never liveness. New pending source login identities have no
   schema/function privileges in source19. The source database cannot
   itself prove an assertion about a different database. Time bounds rely
   on healthy monotonic elapsed-time behavior of the database clocks
   over a short interval and a documented conservative rate margin; a
   stopped/backward-adjusted clock invalidates that timing guarantee.
   For clock uncertainty, unavailable control, lost challenge/read or
   ambiguous grant acknowledgement, stop new admission/renewal locally;
   inspect exact source operation state and expire or revoke. No automatic
   reissue, cached refresh, or default fail-open. Source-clock expiry and
   explicitly committed source revocation remain the enforcement events.

An explicit revoke is terminal under the source admission lock, including
a tombstone for an identity with no installed grant, so an in-flight
observation cannot resurrect it. It invalidates outstanding challenges.
For intentional operational retirement revoke source first; confirm it,
then revoke control. If control is revoked first (e.g. emergency or
partition), projection of that state may lag; an already installed source
grant may still authorize source writes before its deadline or source
revocation. Do not advertise zero-lag cross-database revocation, distributed
atomic commit, or a global kill switch. A failed or lost acknowledgement
is unknown; replay the same operation ID and exact immutable payload.

## Atomic source check and claim binding

All enable/project/revoke/claim/record operations use
`adtech_budget.lock_auction_admission(tenant)` and READ COMMITTED.
Evaluate current source epoch, enforcement marker, source grant and
`clock_timestamp()` **after** acquiring the lock, in the same transaction
as the first write. Do not hold this lock through DSP fan-out or a
cross-database read. The source lock serializes revoke and epoch
transitions with claim/record; a transaction that passed the check first
can linearize before revoke. A waiting transaction must observe the new
state and fail. Expiry is evaluated at the protected check, not a promise
that an arbitrary client transaction cannot linger past its deadline.
Short transaction, lock/statement/idle-in-transaction deadlines and
failure handling are required. No new grant can outlive the configured
upper bound by retrying an operation.

For new first claims after opting in, store the exact lease ID and login
binding in the immutable existing claim, along with the original
generation, worker, normalized request and digest of its private token.
Do not store the raw token. Legacy claims retain unknown (NULL) lease
identity, never fabricated by migration. Claim only grants a fresh
invocation once; duplicate or uncertain claim acknowledgement cannot
authorize DSP again.

Record requires the same current source generation/runtime, still-live
grant for the exact claim incarnation, exact login and private claim
token. Renewal of the same incarnation is allowed without a new claim;
do not require the original revision to equal the renewed revision.
A different worker/login/incarnation cannot complete it, even with a
copied private claim token. Any rejected or uncertain record fails closed
without a second DSP attempt or fallback to the old unleased record path.

Use existing canonical decision insertion, exact installed route
validation and canonical reservation logic; never introduce a second
financial or delivery write path. A decision committed before revocation
remains authoritative and safely replays/completes the existing canonical
reservation/authorization transition through restricted history roles.
Lease loss does not retroactively revoke decisions, release balances,
erase tokens, bill, or mutate journal history. An unresolved claim is
still unresolved: the source18 resolver continues to require a strictly
advanced source epoch; lease loss alone does not seal a claim or prove
that DSP never ran. No automatic stale recovery or new attempts here.

## Rollout and migration boundary

The accepted parent #143 provides control9. The additive source19 migration
implements projection state only; preserve selected source17 and source18
blobs and control8/9 lease history. Source20 implements the distinct opt-in and leased claim/record enforcement migration. The marker starts empty and existing claims retain NULL lease fields; no historical financial or decision rows are rewritten. Source19 remains immutable. The separate enabler role can only insert the monotonic marker through an exact operation; legacy and leased wrappers share the same internal claim and canonical decision functions. The leased login is restricted to claim, record, canonical read and canonical reserve; login name/OID and absence of SET ROLE are checked at both writes after the lock. The old
unleased tenant path is retained only for tenants without the explicit
marker. Enable is an operator cutover after draining old workers and after
new identities are provisioned; orphaned legacy claims are resolved using
the existing manual source18 protocol after a generation advance. A
tenant with enforcement enabled and no usable source grant is unavailable
for fresh auctions rather than silently downgrading.

Keep the private loopback synthetic Compose policy and all V0.2 artifacts
unchanged pending a later explicitly verified activation rollout. Do not
claim the default preview uses worker leases yet. Expose bounded non-secret
state/counts to operators; do not log DSNs, lease tokens, raw claim tokens
or transaction credentials. No remote heartbeat, external broker, real
money, live traffic or production clock/HA guarantee is implied.

## Required acceptance matrix (source projection and enforcement; deployment rollout pending)

| Gate | Required evidence |
| --- | --- |
| Upgrade | PG15 and PG16; populated source18/control8, compare all existing table fingerprints, preserve legacy NULL identity/time, no financial drift, immutable canonical migrations |
| Role separation | Actual separate logins; direct SQL old functions denied on opted-in tenant; new worker cannot challenge/project/revoke/enable, read private data or call arbitrary reserve; wrong grants/options, mixed roles, admin, SET ROLE/login substitution, mismatched catalog name/OID or recreated login fail closed |
| Source opt-in | Existing tenant behavior before marker; marker cannot roll back or be bypassed by a new generation; no grant -> no claim/record; worker cannot mark or self-publish |
| Grant transfer | Wrong epoch/worker/runtime/login, desired-only generation, missing/replayed/expired challenge, stale evidence, non-live control, malformed/over-limit lifetime and revision rejected |
| Deadline | Delay read and receipt on actual DB clocks; cap deadline at challenge time + bound; wait past source deadline, no writes; renewal sooner deadline, expired grant terminal; exact retry cannot extend |
| Claim race | Independent backends and real blocked lock observed: grant/revoke first then waiting claim rejects with no DSP; claim winning before revoke is unique; no snapshot at repeatable read |
| Record race | Hold claim, block record behind source revoke or epoch advance, confirm old record fails; record wins first -> canonical history replay; wrong login/worker/token rejected, including newer same-digest generation |
| Revocation ordering | Tombstone before delayed first grant, delayed renewal after revoke, duplicate and ambiguous acknowledgement; separate control-only revoke demonstrates bounded non-atomic window rather than claiming instant source stop |
| Restart/outage | Restricted reader/controller/projector/source unavailable, uncertain issue/claim/record commit, process restart with stale lease and old pool: no implicit renew/reissue/re-auction/fallback |
| Historical continuity | Existing winner and no-fill replay after expiry/revoke/control outage, canonical reservation/authorization only, exact same grant, no extra DSP or ledger/billing effects; unresolved claim still needs advanced source epoch |
| CI and product | Go build/test/race/vet; real PG15/16 configuration and trading/budget matrix; independent DSP/Gateway and disposable Compose; exact push + PR heads, all required jobs passed |

The explicit leased runtime stages a handler for an exact lease key and requires the corresponding lease-aware gate; the existing control-read-only diagnostic remains valid for unopted tenants only and cannot bypass source20. Historical replay uses the existing separately provisioned fenced trader and delivery pools. The default preview has no opt-in marker.

The first implementation test should make the two current diagnostic
source writes fail for an opted-in tenant **after source revoke is
committed**, not assert instantaneous revocation by a different
database. Include concurrent publication/claim/record lock-overlap
tests rather than sleep-only race tests. The operator must be able to
distinguish control-only revoke, source-applied revoke and uncertain
outcome without interpreting either as an auction outcome.
