# AD-ALG-002a: versioned synthetic observation dataset

Export one behavior strategy per file from a fresh deterministic experiment:

```sh
go run ./cmd/rtb-sim -seed 42 -requests 1000 -dataset-strategy fixed-v1 > fixed.json
go run ./cmd/rtb-sim -seed 42 -requests 1000 -dataset-strategy expected-value-v1 > value.json
go test -count=1 ./algorithms/simulator ./cmd/rtb-sim
```

The default command without the flag still emits the paired simulator report.
The dataset version is rtb-dataset/v1 and metadata records the source
simulator version, config, strategy, currency, campaign and scenario hash.
Each file contains exactly one row per request for one strategy.
Do not concatenate paired strategy files as independent training examples.

| Observation | click | conversion_given_click | conversion_given_impression |
| --- | --- | --- | --- |
| No focal impression | null | null | null |
| Impression, no click | false | null | false |
| Click, no conversion | true | false | false |
| Click and conversion | true | true | true |

Null denotes unobserved, not zero. The conditional CVR target is defined only
for observed clicks. The impression-level conversion target is the joint
click-and-conversion event within the simulator's immediate outcome model.
No delayed outcomes or attribution windows are represented.

Ordered splits are 60/20/20 by synthetic request position (integer boundaries,
at least five requests). Paired strategies assign the same request to the
same split. These are not timestamps or a real temporal holdout.
Use scenario hash plus request ID to group records within the same scenario;
different scenario hashes do not establish independence if seeds overlap.
Small or sparse datasets may lack positive labels in a split.

V1 feature allowlist: floor_micro_cpm only. Request ID and split are metadata.
All labels and report metadata are excluded from model features. The oracle
pCTR/pCVR, competing bids, future outcomes and budget decisions are not
exported as features. The simulator independently samples the oracle
probabilities and floor, so this dataset does not establish learnable
predictive signal. It is a label plumbing and schema validation fixture only.

No actual ad traffic, unbiased counterfactual inference or production billing is claimed. The opt-in v2 experiment below closes the synthetic predictive baseline gate only.

## Opt-in context scenario and predictive baseline (AD-ALG-002b)

The default v1 contracts and replay digest are unchanged. Passing
`-scenario-version rtb-sim/v2` selects a new deterministic generator and
`rtb-dataset/v2` for dataset exports. The only extra row feature is
`context: {placement, device}`: placement is banner/native/video; device
is mobile/desktop. All are known before the auction. A separately seeded
PCG stream generates context, controlled response probabilities (with jitter),
and latent response draws. Floors and markets retain the v1 generator.
The probabilities and latent outcomes stay out of dataset rows. The paired
expected-value rule still uses simulator oracle probabilities and is **not**
a learned bidder.

Run the offline training/evaluation baseline (no production integration):

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 10000000000 -fixed-bid-micro-cpm 900001 -holdout-seed 43
```

Use the same command with holdout seed 999 for replication. The behavior
strategy is fixed-v1; this deliberately high bid and budget cover every
request in the bounded synthetic market, not an economically optimal bid.
The constant model fits the overall empirical rate; the context model fits
six placement/device rates, both with Laplace smoothing (positive + 1) /
(observed + 2). Training consumes only the training split of seed 42;
holdout scoring uses all rows from a separately generated seed. Neither
validation/test rows from the training seed nor holdout labels affect fitting.
CTR uses observed impression labels, conditional CVR observed click labels.
No null label becomes a negative. Both classes must appear in each target's
train and holdout, with at least ten observations per group on each side;
failure returns no result. Report lists version, config, strategy, source
hashes, splits, label counts, group rates, Brier score and log loss.

Executed with Go 1.27.4; 6,000 training impressions (878 clicks, 257
conversions), 10,000 impressions per independent holdout:

| Holdout seed | Target | Observed | Positive | Brier constant → context | Log loss constant → context |
| --- | --- | ---: | ---: | --- | --- |
| 43 | CTR | 10000 | 1549 | 0.130977 → 0.120362 | 0.431396 → 0.388988 |
| 43 | CVR given click | 1549 | 427 | 0.199979 → 0.183757 | 0.589559 → 0.544403 |
| 999 | CTR | 10000 | 1528 | 0.129492 → 0.118890 | 0.427695 → 0.384902 |
| 999 | CVR given click | 1528 | 479 | 0.215623 → 0.199794 | 0.622840 → 0.582292 |

These are synthetic predictive plumbing checks under an intentionally strong
feature signal; they do not demonstrate real traffic generalization, causal
lift, budget optimization, market efficiency or online inference readiness.
For censored lower-bid behavior, metrics describe only observed outcomes.
