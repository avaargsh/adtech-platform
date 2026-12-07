# AD-ALG-002: Advertising event observation dataset

Strictly offline, CPU-only export of paired `rtb-sim/v1` synthetic experiment
evidence into one policy-specific `rtb-dataset/v1` dataset. It is not a
production event collector, billing stream, or trained CTR/CVR model.

## Generate and verify

```sh
go run ./cmd/rtb-sim -seed 42 -requests 10000 -budget-nano 10000000000 > report.json
go run ./cmd/rtb-dataset -strategy fixed-v1 < report.json > fixed.json
go run ./cmd/rtb-dataset -strategy expected-value-v1 < report.json > value.json
go run ./cmd/rtb-dataset -strategy expected-value-v1 < report.json > replay.json
cmp value.json replay.json
go test -count=1 ./algorithms/datasets ./cmd/rtb-dataset
```

The input must be the canonical simulator JSON (whitespace may vary;
field order and representation must match). This intentionally rejects missing
booleans, duplicate fields, unknown fields, extra documents and ambiguous
encoding instead of allowing Go's zero-value defaults to fabricate negatives.
It is not an arbitrary third-party JSON ingestion interface. Input is bounded
to 32 MiB and datasets to 10–10,000 requests. Nonzero CLI exit means rejection;
a rejected source does not emit a dataset.

The exporter then executes the same deterministic simulator over its declared
config and checks the **entire** source report, including the unselected policy,
against that replay. This validates completeness, paired consistency, source
digest, clearing identities, budget/per-impression costs and observed labels against
the synthetic generator, not authenticity or origin of external events.
The manifest identifies report and dataset schema versions, configuration,
currency, focal campaign, selected policy, scenario SHA-256 and the SHA-256 of
the compact canonical full source report (not the hash of the whitespace in the
input file).

## Row and label contract

One row for each ordered request under the explicitly selected policy.
Experiment identity is manifest source digest + strategy + campaign, with
request ID unique within it. Separate requests across different policy views of
the same scenario are paired evidence, **not independent observations**.

| Block | Meaning |
| --- | --- |
| request_id, ordinal, split | Linkage and ordered-split metadata, not features |
| features | Only pre-auction floor micro-CPM |
| outcome.impression | Focal synthetic impression occurred |
| outcome.click | True/false only on impression; otherwise JSON null |
| outcome.conversion | Click-conditional CVR label true/false only on click; otherwise JSON null |
| audit | Candidate/admitted bid, budget block, winner, clearing price, charge and remaining budget; never train on this block |

A lost bid does not imply that the user would have failed to click or convert.
A non-clicked delivered impression is not a conditional-CVR observation.
The synthetic oracle probabilities and competitor quotes are deliberately
excluded from the feature block and dataset. The decision audit can indirectly
reflect policy/oracle information; model consumers must use only the
`features` allowlist with the relevant observed label and never flatten the
whole row into a model input.

Splits are contiguous 70% / 15% / 15% by request ordinal (no real event
timestamps exist). For n requests, train indices [0, floor(0.70*n)),
validation [floor(0.70*n), floor(0.85*n)), remainder test. Both policy exports
use exactly the same split boundaries. Repeated exports of the same scenario
must not be mixed across splits. Each split has request, impression, click,
conversion and spend counts, plus booleans indicating presence of both
classes for CTR on impressions and CVR on clicks. These are minimal class
support diagnostics, not model training readiness.

## Executed 10,000-request example (seed 42)

| Policy | Split | Requests | Impressions | Clicks | Conversions | CTR both classes | CVR both classes |
| --- | --- | ---: | ---: | ---: | ---: | --- | --- |
| fixed | train | 7000 | 208 | 14 | 0 | yes | no |
| fixed | validation | 1500 | 48 | 1 | 0 | yes | no |
| fixed | test | 1500 | 33 | 1 | 0 | yes | no |
| expected value | train | 7000 | 3045 | 168 | 8 | yes | yes |
| expected value | validation | 1500 | 0 | 0 | 0 | no | no |
| expected value | test | 1500 | 0 | 0 | 0 | no | no |

Expected-value export: 6,955 unobserved CTR labels and 9,832 unobserved
conditional-CVR labels. The budget was effectively depleted during train, so
the two holdouts have zero observed responses. Fixed export has 9,711 and
9,984 unobserved labels, respectively, and no positive conversion label in any
split.

Canonical source SHA-256:
`a937aa4913c406f63d8e384b1ea9da2dd99acb78953e6539139acca1b8e5f102`.

### Positive-control coverage fixture

The same seed and request count, but a CNY 100 cap and a CNY 1 CPM fixed bid:
```sh
go run ./cmd/rtb-sim -seed 42 -requests 10000 -budget-nano 100000000000 -fixed-bid-micro-cpm 1000000 > covered.json
```

| Policy | Split | Impressions | Clicks | Conversions |
| --- | --- | ---: | ---: | ---: |
| fixed | train | 7000 | 384 | 14 |
| fixed | validation | 1500 | 72 | 3 |
| fixed | test | 1500 | 65 | 7 |
| expected value | train | 6372 | 366 | 13 |
| expected value | validation | 1389 | 70 | 3 |
| expected value | test | 1355 | 64 | 7 |

All six split/policy combinations have both observed CTR/CVR classes. This is
a positive control for export and class diagnostics, not a fair policy
comparison, meaningful sample-size guarantee, or predictive-quality result.

## Limits and next acceptance gate

The floor is generated independently of true response probabilities; the
current feature allowlist therefore has no designed predictive signal. The
dataset verifies observation semantics and linkage, **not a useful production
training distribution**. Before ALG-004/005, add synthetic pre-bid contextual
features with declared label-generating effects (not oracle scores), adequate
exposure/class coverage through the held-out portions, and verify split-level
statistics; then use a training-only preprocessing/feature fit and compare to
a constant-rate predictor. Later external datasets need their own provenance,
event-time/label-maturity, privacy and selection-bias contracts. No actual
traffic, delayed conversions, unbiased off-policy estimation, or real payments
are established by this export.
