# First-attempt reconciliation audit (V0.3 unified schema18 candidate)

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
at most 200 entries, and optional `next` key. Each entry contains only the
auction/impression key, state, immutable claim generation, and latest source
generation visible in the snapshot. No token/digest, worker identity,
winner/price, authorization or financial rows. Retain tenant and state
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

**The report does not expose claim timestamps.** Its observed_at is the transaction clock, not claim creation; no timeout detector, SLA, or reclaim eligibility can be inferred. Additive schema18 records immutable insertion time for newly created claims for the separate function-only `AdmissionObserver` (exact normalized request lookup including the pinned closing generation for a valid seal, and age-bounded unresolved sample). Historical schema17 claim insertion time is unknown (NULL), so exact Lookup works but age-bounded sampling excludes these claims. Use the bounded generation-based audit to find historical unresolved claims of unknown age. For exact lookup and known-age sampling use the narrower role rather than the broad auditor; see [admission reconciliation](config-projection-reconciliation.md#read-only-admission-reconciliation-schema18-candidate).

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
and wrong/mixed roles, denied mutation, JSON CLI continuation, unchanged two
grants/202 synthetic reserved nano/zero consumption/journal/drift. Runtime
acceptance requires the exact hosted CI result.

The report is read-only even after schema18 enables the independently restricted
explicit terminal resolution operation. A sealed attempt may never be re-auctioned.
