# AD-REC-003d2 — Controlled Worker retirement

**Scope:** source20/control9, following the accepted projected-renewal
lifecycle (#149). No migration, scheduler, preview enablement, credential
provisioning, new ledger path or automatic stale-claim recovery.

## Keep three different outcomes separate

- **Local quiescence:** admission is permanently closed, entered gate
  operations have left, and the exact attached renewal loop has finished.
  This is local process evidence, not a durable source fence.
- **Source retirement:** an exact committed REVOKE receipt is the terminal
  tombstone of the specific tenant/generation/worker/lease identity. This
  prevents new source20 claim and record writes from that identity.
- **Control retirement:** an acknowledged control CAS advances its
  independently persisted revision and revokes the control lease. A live
  reader returning false could also indicate expiry or an advanced epoch;
  it is not evidence that a revoke committed.

Neither local shutdown nor lease loss resolves an unresolved claim. The
source decision, financial reservation and authorization remain the only
committed authority; history-first replay is outside the drained gate.

## Planned local retirement

The deployment controller constructs a gate with
`NewSupervisedSourceFencedEffectiveAuctionGate` for the exact identity.
The constructor rejects a mismatched supervisor even before readiness.
Do not pass controller or projector database credentials into a request
handler or store them on the gate.

1. `demo.QuiesceSupervisedWorker(ctx, gate)` immediately closes fresh
   admission and waits for all entered calls (including adoption and
   preflight). Renewal continues while waiting for already-dispatched
   demand work to complete. This is graceful, not a promise that an
   already failing or expiring lease can finish an auction.
2. Only after drain completes, call the attached
   `WorkerLeaseSupervisor.Stop(ctx)`. Stop disables readiness immediately,
   prevents a subsequent Run (also before first Run), admits no further
   renewal after its synchronized dispatch boundary, and joins Run.
   An already-admitted renewal is allowed to finish using its existing
   deadline; Stop itself does not cancel that database mutation or infer
   its result. Independent owner cancellation, timeout or lost reply can
   still make it uncertain.
3. A canceled wait leaves the gate closed. If Drain has not finished,
   the renewal loop may continue to protect in-flight work; the operator
   owns the loop and must resume the wait or use the explicit emergency
   path. If Stop has begun, it remains terminal even if its wait expires.
   Neither failure automatically revokes a database lease or opens the gate.

`demo.RetireSupervisedWorker(ctx, gate, retirer, plan)` combines this
sequence with the durable source-first operator action. Check the plan
identity against the gate before draining. The operator provides exact
source and control expected revisions; a renewal admitted during drain or
Stop can advance either revision. The CAS must then fail closed; never
guess a new revision or automatically retry. For a multi-step planned
operation, quiesce first, independently reconcile revisions, then retire.

## Durable action and restart reconciliation

The trusted operator owns `decision.WorkerLeaseRetirer`, constructed
with separate existing restricted source-projector and control-controller
pools. Its plan explicitly names the exact lease key, source revision
(including zero for a not-yet-projected selected worker), control revision
and immutable source operation ID.

- `Retire`: commit the source revocation through the existing tenant
  lock/CAS, then independently read the exact persisted REVOKE receipt.
  Its key, operation, expected revision, revision, kind and absent deadline
  must match. Only then attempt the control revoke CAS. No DB lock spans
  the handoff; no implicit retry, issue or epoch activation.
- `Finish`: after a source commit with an uncertain reply or operator
  restart, independently read the original exact source receipt. Absent,
  wrong-key, wrong-revision or PROJECT receipts do not authorize control
  mutation. No source mutation is repeated by Finish. After independent
  reconciliation, the operator may supply a different *control* CAS
  revision while retaining the exact original source retirement identity.
- If the control mutation errors or acknowledgement is uncertain, return
  the confirmed source receipt and a zero control revision. This means
  **control unconfirmed**, not rolled back or completed. Control9 does not
  expose an immutable control-revocation receipt; operator inspection of
  the authoritative control state is necessary. Do not rely on a non-live
  response, replay a control mutation automatically, or report success
  from an already-revoked state. An exact source operation can separately
  be replayed by an operator through the existing source API.

A restarted process cannot revive a source tombstone or a revoked control
lease. Reissuing the same worker/generation (even with a different lease
ID) fails the existing control identity CAS. Use an explicit generation
advance, independently prepared runtime, new lease ID and newly
provisioned unique source login; adopt only after the effective epoch
and source lease are confirmed. This is an operator-driven restart
contract, not a restart scheduler, remote process attestation or automatic
listener/credential management. Listener shutdown belongs to the host:
a history router may still replay independently of the terminated gate;
do not stop an HTTP server or close shared history pools on gate retirement.

## Acceptance

The actual PG15/16 source20/control9 enforcement fixture covers an
in-flight DSP response held through a canceled Drain, new admission
rejection and canonical successful completion, a separate real blocked
control tenant lock with the committed source tombstone observed before
control revoke, source CAS failure, rejected missing/PROJECT/mismatched
receipts, source-committed/restarted operator completion, independently
divergent source/control revisions, no false success on a repeated
control CAS, terminal same-incarnation reissue rejection, new epoch with
new login/lease, immutable history and unchanged financial reconciliation.
Unit tests cover stopping before Run, cancellation of Stop while an
already-admitted renewal completes, and quiescence with a pinned handler.
Existing source claim/record lock race tests remain intact.

Default Compose remains unopted and unleased. All validation is disposable
synthetic traffic and synthetic amounts.
