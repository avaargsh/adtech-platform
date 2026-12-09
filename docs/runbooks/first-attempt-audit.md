# First-attempt reconciliation audit and recovery evidence (V0.4 AD-REC-004a)

Requires the selected `0017_source_auction_admission.sql` and additive
`0018_auction_admission_resolution.sql`. The report itself has no write or
claim lifecycle authority. The existing broad auditor is intentionally
separate from the narrower admission observer and resolver roles.
The alternate schema18 claim implementation is not used.

## Run a bounded read-only page

Use a separately provisioned LOGIN inheriting only the existing
`adtech_budget_auditor` capability. Supply its DSN via the approved secret
mechanism in `ADTECH_FIRST_ATTEMPT_AUDIT_DSN`, not the command line.
This auditor has broad SELECT across source tenants; a tenant filter is
not authentication or RLS. Do not use owner/admin, trading, projector,
delivery, billing or mixed-capability logins.

```sh
go run ./cmd/adtech-first-attempt-audit \
  -tenant example-synthetic-tenant -state UNRESOLVED -limit 100
```

Report: tenant, database-clock observation time, optional state filter,
at most 200 entries, and optional `next` key. Each entry preserves its
auction/impression key, canonical state, immutable claim generation, and latest
source generation visible in the snapshot. The additive `recovery` object
contains a diagnostic disposition, immutable `claimed_at` (UTC or explicit
JSON null), and `reservation_present` (exact tenant/auction/impression key,
**any** reservation state, including released). No token/digest, worker
identity, winner/price, authorization, account balances, reservation amounts
or financial rows. Retain tenant and state
filter and pass `next.auction_id` / `next.impression_id` with
`-after-auction` / `-after-impression` to continue. No next means no further
matching rows in that snapshot. Omit state to see all categories.

| State | Meaning |
| --- | --- |
| `UNRESOLVED` | No canonical decision visible for this claim. |
| `COMMITTED_NO_FILL` | Exact normalized request and epoch runtime match a committed no-fill without an operator seal receipt. |
| `SEALED_NO_DELIVERY` | Exact canonical no-winner with a valid immutable stale-claim resolution receipt; not evidence of a DSP response. |
| `COMMITTED_WINNER` | Exact matching committed winner; not delivery, impression, billing or settlement proof. |
| `IDENTITY_CONFLICT` | Existing decision differs in currency/floor or supported runtime identity from the claim epoch, or resolution receipt disagrees with the canonical row/claim generation. |
| `UNSUPPORTED_RUNTIME_IDENTITY` | Request matches but decision runtime digest grammar is unsupported. |

A generation-1 unresolved claim with observed source generation 3 remains
unresolved. The epoch comparison is not permission to re-auction or evidence
of which network calls ran. Canonical decision rows do not record generation
or claim token; matching runtime identity does not certify the source
generation of a decision.

## Recovery evidence (AD-REC-004a)

| Recovery disposition | Observation and safe handling |
| --- | --- |
| `CURRENT_EPOCH_HOLD` | Unresolved, claim generation equals source head, no reservation observed. Wait/investigate; never seal or retry based on age, worker lease expiry, drain, or revocation. |
| `STALE_SEAL_CANDIDATE` | Unresolved, claim generation below source head, no exact-key reservation observed. Potential input to a separately authorized explicit stale seal, not an executable command or proof that no external DSP call ran. |
| `BLOCKED_PRIOR_RESERVATION` | Unresolved with an exact-key reservation in any state. Investigate; the existing resolver refuses the seal and the audit never repairs or releases funds. |
| `CANONICAL_REPLAY_ONLY` | Committed no-fill or winner. Use the existing canonical history path, not a new claim, DSP attempt, or recovery write. |
| `TERMINAL_SEAL` | Valid terminal no-delivery receipt and canonical row. Never re-auction; the seal is not evidence of a DSP response. |
| `MANUAL_REVIEW` | Identity conflict or unsupported runtime; never automate a seal or retry. |

The state and recovery evidence come from one source snapshot; no additional
role, migration, or mutable recovery state is introduced. `observed_at` is
the database transaction clock, not the claim insertion time. New claims
have immutable source-clock `claimed_at`; historical schema17 claims have
unknown time (JSON null). Unknown age neither proves a timeout nor prevents
identifying an older generation. This page does not define an age threshold,
scan schedule, liveness probe, or recovery queue.

A candidate is **not authorization**. Re-read the exact normalized request
through the narrower function-only `AdmissionObserver`, confirm claim
generation and current source generation, and use the existing independently
restricted `ClaimResolver` only with an explicitly approved exact operation
identity. The resolver locks the source admission authority and rechecks
identity, expected head, canonical decision and reservation at write time.
Concurrent cutover, late commit, or a newly visible artifact may invalidate
any prior observation. Never reset the claim, issue another bid, or
automatically release a reservation. No control-plane or lease-table
observation substitutes for a source generation advance. See
[admission reconciliation](config-projection-reconciliation.md#read-only-admission-reconciliation-schema18-candidate)
for exact lookup and age-bounded sampling.

## Safety and observation

One explicit read-only repeatable-read transaction, two-second context
deadline, bytewise keyset ordering. Each page is a NEW snapshot; restart
sweeps to include earlier keys and later resolutions. Output size and
context are bounded, not a production-scale scan capacity claim. Errors,
cancellation, wrong role or unavailable database return no successful
partial/empty report (nonzero CLI exit, no driver error/DSN output).
No automatic reset, retry, reclaim, takeover or financial write.
Investigate using authoritative evidence; an absent decision can mean
in-flight, late commit, abandoned request or uncertain external effect.

## Candidate acceptance

PG15/16 new audit gate follows the actual source-local admission and
converged dual-worker HTTP-router gates. It observes six existing claims,
five decisions including unclaimed legacy decision, two grants and stale
unresolved generation-1/2 claims at generation 3. Actual restricted trader
creates five additional disposable keys; restricted tentative commit is
invisible until commit. Three admin-only inconsistent decision fixtures
exercise identity/runtime conflict and unsupported grammar; no actual funds
are moved. Test compound pagination and tenant scope, independent auditor
and wrong/mixed roles, denied mutation, JSON CLI continuation, all six
recovery dispositions, historical null time versus known time, and a
synthetic released legacy artifact that blocks the existing restricted
resolver without altering account balances. Assert unchanged two grants/202
synthetic reserved nano/zero consumption/journal/drift and no additional seal
receipt. The schema20 lease enforcement gate observes actual source
revocation/expiry at the current generation (hold), later same-digest epoch
advance (candidate), and explicit terminal resolution (seal), with no
duplicate demand. Runtime acceptance requires the exact hosted CI result.

The report is read-only even after schema18 enables the independently restricted
explicit terminal resolution operation. A sealed attempt may never be re-auctioned.
