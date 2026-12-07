# Auction foundation (M0/M1 historical design record)

This document describes the initial clearing-only milestone, not the current
project capabilities or release status. See the [current README](../../README.md)
for the deployed reference and acceptance boundaries.

The current package clears normalized bids for a single impression and one configured currency. `Price` is integer micro-currency CPM, not a monetary ledger amount. Currency syntax is checked; ISO currency allowlisting and decimal conversion belong to a later ingress adapter.

First-price winner pays its offered CPM if a subsequent contract-defined billable event is accepted. Clearing alone grants neither delivery authorization nor a debit. Reject duplicate bidder/bid identities; ignore malformed, nonpositive, below-floor, or wrong-currency candidates. Tie-breaking is lexicographic bidder ID then bid ID, independent of arrival order. This is an initial deterministic policy, not a fairness or production guarantee.

## Local verification

Go 1.23.2: test-first build failed because the implementation did not exist; after implementation, five unit tests passed, `go test -race ./...` passed and `go vet ./...` passed on the local candidate. Hosted results must be checked separately.

## Next gates

1. Pin and integrate prebid/openrtb with explicit decimal conversion, supported currency and impression identity validation.
2. Add bounded HTTP fan-out with deadline, cancellation, response size limits, and simulated DSPs.
3. Add PostgreSQL-backed reservations and billable-event idempotency before any charging.

At that initial milestone no HTTP endpoint, real DSP, financial authority,
deployment or load benchmark existed. This statement is historical; see the
current README for later synthetic integrations.
