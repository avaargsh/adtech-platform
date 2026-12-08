# AD-REC-003d1 — Projected lease renewal lifecycle

**Scope:** source20/control9, after the accepted source transaction
enforcement in PR #146. No new migration, worker credential, scheduler,
protocol, ledger operation, preview activation or competing authority.

The existing control-only supervisor is a diagnostic preflight for
unopted tenants. For an explicitly opted-in tenant, the trusted deployment
controller can instead construct `decision.NewProjectedWorkerLeaseSupervisor`
for an already-issued and already-projected lease (exact tenant, generation,
worker incarnation, lease ID, unique source session login and common current
revision). The controller owns separate restricted control mutation,
evidence-reader and source-projector pools; the request handler has none of
these capabilities. Issue, initial projection, generation activation,
enforcement enable and eventual retirement remain explicit operator actions.

## Single renewal loop

Use the existing single-use `WorkerLeaseSupervisor.Run`, not a second
scheduler. Integrate its readiness with
`demo.NewSupervisedSourceFencedEffectiveAuctionGate`; independent control
lease readback and the existing source20 claim/record checks are mandatory.

1. Immediately on Run, and serially thereafter, renew control with the
   exact previous revision. Require the acknowledged next revision.
2. Commit the source observation challenge with the previous source
   revision; then independently read control evidence. Require exactly
   the just-acknowledged revision, not a newer concurrent revision.
3. Apply under the existing source CAS/tenant lock using a deterministic
   renewal operation ID derived from the identity and target revision.
   Require the exact committed PROJECT receipt, with the original
   expected revision and next revision. No lock spans a database handoff.
4. Only then publish the conservative local readiness bound. Take the
   local monotonic sample **before** beginning the source observation;
   bound it by the independently observed remaining milliseconds minus
   two seconds (source subtracts one second, with an additional second
   of local margin), capped at the renewal start plus control TTL. Never
   subtract local wall time from a database deadline. Timeout, nonpositive
   remaining lifetime, expired previous local deadline, invalid response
   or cancellation is terminal even if a transaction actually committed.

Projected renewal requires a 3–60 whole-second TTL and a cadence with
interval + timeout strictly less than TTL minus two seconds, in addition
to the existing supervisor cadence checks. Actual usable lifetime can be
shorter due to delay; the loop never refreshes readiness on delayed or
uncertain acknowledgements. These are elapsed-time bounds under the
existing healthy-clock assumption, not synchronized wall clocks or a
proof of distributed instantaneous revocation. The source SQL fence is
still the authority. Prior local readiness may remain usable during an
in-flight renewal only until its previous bound or terminal failure.

## Failure and retirement boundary

If any stage fails, the supervisor becomes terminal, cannot Run again and
does not issue, retry or revoke. The control revision may have advanced
without an acknowledged source projection; source may have committed but
the reply may have been lost. Inspect the exact source receipt through
`ProjectedWorkerLeaseRenewalOperationID(key, targetRevision)` and
`SourceWorkerLeaseProjector.Receipt`. A historical receipt, including one
found after restart, **is not liveness**. Do not try another revision,
reissue or reuse an incarnation/login following a failed or uncertain
lifecycle; operator reconciliation and deliberate generation transition
are required for recovery. No automatic same-incarnation process restart
or stale-claim resolution is provided.

To stop locally, cancel the supervised loop and wait for Run to return;
call the attached gate's permanent Drain to close admission and wait for
entered calls (cancellation of Drain does not reopen it). Historical
replay remains outside this gate. An intentional operator retirement must
confirm the source terminal revoke before the control revoke, using
explicit revisions from the two independently committed states; never
assume they are equal on partial renewal. Do not cancel dispatched DSP
work or equate a lease failure with a resolved claim. The [controlled retirement contract](worker-retirement.md) (AD-REC-003d2)
now provides the explicit drain, graceful supervisor stop and source-first
retirement/recovery operations. Hosting, listener shutdown and credential
provisioning remain outside the gate.

## Evidence

The existing PG15/16 source20/control9 hosted enforcement fixture now
exercises the projected supervisor's exact successful receipt, adoption
through the supervised gate, cancellation + terminal Drain and historical
winner/no-fill replay. It also holds the real source tenant lock while
a control renewal commits, advances the control revision independently,
then checks that the supervisor never projects the superseding evidence;
a separately source-tombstoned lease demonstrates a real partial control
commit with no source receipt, no readiness and no automatic retry.
The DB-clock expiry, claim/record lock races, role separation, generation
advance, immutable history and zero accounting drift checks remain in the
same fixture. Unit tests cover a shortened, zero and elapsed local
deadline; prior supervisor failure and cancellation tests remain.

Default Compose remains unopted and unleased. All acceptance evidence is
disposable synthetic traffic and synthetic amounts only.
