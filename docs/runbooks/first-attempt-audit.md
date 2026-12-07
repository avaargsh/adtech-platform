# First-attempt reconciliation audit (V0.3 candidate)

Source schema 18 (`0018_auction_first_attempt.sql`) is required. This command
is **read-only** and intended for trusted operators of the source database.
It is not wired into live auction, activation, reservation or billing paths.

## Run a bounded page

Use a separately provisioned LOGIN that inherits only the existing
`adtech_budget_auditor` capability. Obtain its connection string from the
approved secret mechanism in `ADTECH_FIRST_ATTEMPT_AUDIT_DSN`; do not pass it
on the command line or print it. The auditor already has broad source-table
SELECT rights across tenants; the tenant filter in this command is not
tenant authentication or RLS. Never use an owner/admin or mixed trading,
delivery, billing or claim service credential.

```sh
go run ./cmd/adtech-first-attempt-audit \
  -tenant example-synthetic-tenant \
  -min-age-seconds 3600 -state UNRESOLVED -limit 100
```

The JSON report contains tenant, database-clock observation time, minimum
claim age, optional state filter and at most 200 entries. Each entry contains
the immutable auction/impression key, claim timestamp and observed state.
For a claim-bound row, the report also shows its claimed generation and the
source generation observed in the same snapshot (if present). A cooperative
claim omits both fields. No runtime/token digest, bid, winner identity or price
is emitted.
A `next` key indicates another page; pass its exact two fields with
`-after-auction` and `-after-impression`, retaining the same tenant, age and
state filter. No `next` means no additional matching rows in that page's
snapshot. Omit `-state` to inspect all five states.

| Observed state | Meaning | Operator handling |
| --- | --- | --- |
| `UNRESOLVED` | No canonical decision visible for this claim in this snapshot | Investigate; do not retry, delete or reset the claim. |
| `COMMITTED_NO_FILL` | Matching decision records explicit no-fill | No new auction; canonical outcome remains authoritative. |
| `COMMITTED_WINNER` | Matching decision has a winner | Not proof of reservation, delivery, billing or settlement; follow existing financial reconciliation. |
| `IDENTITY_CONFLICT` | A canonical decision exists but currency/floor or a bound runtime differs from the claim | Quarantine and investigate identity lineage. No fallback. |
| `UNSUPPORTED_RUNTIME_IDENTITY` | Matching canonical decision has an unsupported runtime digest grammar | Recover evidence via the existing controlled historical path; no new auction. |

A stranded generation-1 claim observed with source generation 2 still remains
UNRESOLVED; the generation comparison is not recovery permission. Canonical
decisions do not store generation, so this report does not certify which
generation or token actually committed the decision. The state check does not establish that a runtime is installed or currently
available. A matching no-fill/winner is not an authorization to render or bill.
A minimum-age threshold is a reporting filter, not a timeout, lease,
failure detector or eligibility to take over.

## Observation boundary

Each page uses one explicit read-only repeatable-read transaction with a
database-clock cutoff and a two-second context deadline. No partial page is
returned if reading, role checks, cancellation or transaction completion
fails. An empty successful page is distinct from unavailable/denied:
the latter exits nonzero with no JSON report. The command does not disclose
driver errors or DSNs.

The keyset ordering is bytewise by auction/impression. Each page is a new
snapshot, not a complete frozen scan; records may appear or resolve between
pages. Periodically restart from the first page to capture earlier keys.
Output size and request duration are bounded, not a claim of scan capacity
or a production latency SLO; no new index, schema change or retention policy.

An unresolved claim may represent an in-flight request, uncertain commit,
failed call, or process loss. A late decision may become visible on a later
read. No evidence here distinguishes whether a DSP was contacted or whether
it accepted an external effect. The existing immutable claim remains held;
no automatic takeover, deletion, refund, reset, or re-auction is provided.
Investigate using authoritative downstream evidence before designing any
separate recovery protocol. Existing reservation and ledger audits remain
independent.

## Candidate acceptance

The disposable PG15/16 workflow provisions actual independent auditor,
mixed-capability, claim-only and administrator logins. The gate checks
bounded state-filtered pagination, tenant scope, older and future synthetic
timestamps, five observed states, tentative then committed canonical
decision visibility, unavailable role/connection failure, denied writes,
CLI JSON and zero financial mutation/drift. It reads the actual prior
claim-bound router fixture and injects a new disposable bound-runtime mismatch
as a negative case, demonstrating conflict without financial mutation. Hosted runtime evidence is
required; do not treat static checks as operational acceptance.
