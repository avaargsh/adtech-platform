# Budgeted gateway (historical intermediate design)

This is the pre-durable-reservation design record. It remains useful for
understanding the budget-only test seam, but is not the product entry point.
Use the policy runtime and PostgreSQL authority described in the
[current README](../../README.md); do not treat this intermediate constructor
as a delivery or billing authorization API.

The opt-in gateway.NewBudgeted constructor connects clearing to reservation.Store. The existing demo constructor remains unbudgeted and returns CANDIDATE only.

Trusted static bidder routes supply tenant, campaign, currency and contract version. These routes are deployment configuration, not tenant authentication. Do not expose this synthetic gateway to untrusted traffic. The request body cannot set these identities. Missing or mismatched route, insufficient funds and terminal reservation states produce NO_FILL; errors and unknown authority results produce HTTP 503 without a winning bid. BUDGET_RESERVED means a committed reservation was observed, not an active lease or delivery token. All responses retain delivery_authorized=false.

Do not automatically re-auction or create a new identity after an uncertain commit. Exact candidate recovery, durable request replay, reservation expiry, authenticated tenant context, and delivery/billing evidence remain open. An HTTP retry reruns clearing; it is not a durable exact-candidate recovery API. No lower-bid fallback is implemented. No new executable mode is wired.

The PostgreSQL matrix exercises the budgeted handler, real HTTP mock DSP and restricted database login in one Go test process. This is not independent-process production validation. The separate existing process smoke still tests only the unbudgeted demo.
