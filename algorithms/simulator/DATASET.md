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

## Model-driven bidding with a prefix budget (AD-ALG-003a)

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 10000000000 -bid-eval-seed 43 > bid-43.json
```

The training behavior uses a separate fixed bid of 900001 micro-CPM with
enough synthetic budget to observe every request; the experiment fails if
any training observation is missing. The group estimator from AD-ALG-002b
is reused, fit on only the 60% training split; conditional CVR learns only
from clicks. Smoothed rates are rounded *down* to integer basis points,
and the frozen six-group model plus training config and scenario digest are
included in the output. The independent evaluation seed is selected before
scoring. The same ordered scenario and integer budget cap are used by four
policies, with independent spend counters:

- fixed-v1: unchanged constant candidate.
- expected-value-v1: unchanged oracle probability candidate (not deployable).
- learned-value-v1: value times the two fitted context probabilities; it
  cannot see oracle probabilities, competitor prices or latent outcomes.
- learned-paced-v1: identical learned candidate, with a cumulative prefix
  spending cap floor(budget * request_index / request_count). Unused
  allowance carries forward. When the candidate exceeds prefix allowance,
  abstain (do not clip). Global budget blocks take precedence over pacing
  blocks; both exclude a candidate before the existing first-price clearance.

The prefix cap is deterministic request-count pacing, not a wall-clock
production controller. It enforces the envelope, not target spend, and can
prefer lower-priced/low-value contexts while allowance is small. A zero
evaluation budget still trains the synthetic model but cannot spend. The
same invocation replays byte-identically, and v1 report fields remain
unchanged because new pacing fields are omitted when zero.

### Executed comparison, Go 1.27.4

Seed 42 training; 10,000 requests per scenario, evaluation budget CNY 10,
fixed bid 400000 micro-CPM, value CNY 1 per conversion. Spend below is CNY
(nano counters divided by 1e9); synthetic ROAS is value/spend. All policies
use equal caps, **not equal realized spend**.

| Eval seed | Policy | Wins | Conversions | Spend | Spend at 25% of requests | Synthetic ROAS |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 43 | fixed | 277 | 9 | 0.110800 | 0.026800 | 81.2274 |
| 43 | oracle | 214 | 6 | 9.999790 | 9.999790 | 0.6000 |
| 43 | learned | 244 | 6 | 9.998087 | 9.998087 | 0.6001 |
| 43 | paced | 2120 | 5 | 9.997577 | 2.498618 | 0.5001 |
| 999 | fixed | 315 | 12 | 0.126000 | 0.026800 | 95.2381 |
| 999 | oracle | 215 | 9 | 9.999741 | 9.999741 | 0.9000 |
| 999 | learned | 240 | 9 | 9.999618 | 9.999618 | 0.9000 |
| 999 | paced | 2169 | 8 | 9.996842 | 2.491052 | 0.8003 |

The simple prefix rule addresses early budget exhaustion but **does not
improve conversion yield or ROAS** in these two synthetic experiments.
First-price bids at unconstrained estimated conversion value can be much
higher than synthetic market prices; the low fixed bid leaves most budget
unused. Do not infer algorithm superiority from this table. A future
experiment should introduce a train/validation-only, price-aware or shaded
bid policy and evaluate on new independent seeds under spend-matched
comparisons. This experiment is not production financial authority.

## Canonical export convergence (AD-ALG-002)

The same dataset schema also accepts a previously generated paired report:

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 10000000000 -fixed-bid-micro-cpm 900001 > report.json
go run ./cmd/rtb-sim -report-stdin -dataset-strategy fixed-v1 < report.json > imported.json
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 10000000000 -fixed-bid-micro-cpm 900001 -dataset-strategy fixed-v1 > generated.json
cmp imported.json generated.json
```

The input mode rejects generator/holdout flags, missing/duplicate/unknown JSON
fields, trailing documents, noncanonical field representation/order and input
above 32 MiB. It replays the source config and checks the complete report,
including the policy not selected for export; this is deterministic synthetic
validation, not authentication of external events. Both modes use one dataset
constructor. The source hash is SHA-256 of the compact canonical full report,
not the raw file's whitespace. Retain the report to audit per-request cost and
bid details by source hash + strategy + request ID; market, bid, clearing price
and oracle scores remain out of training rows.

The additive manifest diagnostics `splits` record request, impression, click,
conversion and spend counts and whether both observed CTR/CVR label classes
are present in each split. Empty or one-class cohorts are explicitly identified.
These booleans do not establish sufficient sample size or real model quality.
The established 60/20/20 boundaries, row labels, and scenario versions remain
the sole dataset contract. This absorbs the replay verification and split
diagnostics of #133 without introducing a second dataset package or CLI.

## Historical market quantiles and spend comparison (AD-ALG-003b)

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 3000000000 -market-validation-seed 101 -market-eval-seed 202
```

No additional proposal arithmetic module or serving path is introduced.
The existing observed-label response estimator and first-price replay are
reused. Historical market evidence in the **training scenario only** gives
the minimum focal winning price (including floor and deterministic identity
tie rules). The same 60% training prefix used for fitting CTR/CVR estimates
the empirical distribution in each of six context groups. For each group,
the report records nearest-rank quantiles 10/25/50/75/90/100, the historical
threshold price and the count of historical auctions winnable at that
price. The distribution assumes fully observed competing offers: it is
synthetic benchmark evidence, not an available production feature.

At inference the candidate is min(frozen modeled conversion value,
historical context quantile price). Current competitors, current floor,
oracle probabilities and outcomes are not passed to this proposal. Existing
prefix pacing and global budget admission remain authoritative for the
synthetic replay. This is a quantile-based first-price shading baseline,
not a calibrated probability-of-win model for real exchanges.

The quantile grid is fixed before experiments. A distinct validation
seed runs all six paced candidates at a common budget cap; choose maximum
conversions, then lower spend, then lower quantile. Only that frozen choice
is evaluated on each independent holdout. The report contains training,
validation and evaluation digests, fitted rates, historical group evidence,
all validation summaries, and fixed, learned-paced and market-paced holdout
summaries. No held-out selection or re-fitting. Scores use synthetic
immediate response labels; no actual financial authority.

The spend comparison is against learned-paced: it is marked comparable
only if both realized spends are positive and their absolute difference is
no greater than floor(1% of the larger realized spend), in integer nano
currency units. The conversion-count delta is omitted otherwise. This is
a predeclared tolerance, not exact spend matching or a causal test.

### Executed synthetic experiment

Go 1.27.4; 10,000 requests per seed, train 42, validation 101, held-out
seeds 202 and 303, per-policy evaluation cap CNY 3; one synthetic CNY of
value per conversion. Validation chose quantile 50, converting 185 times
on 2.998196301 CNY. Candidates at 10, 25, 75, 90 and 100 converted 32, 101,
173, 159 and 159 times respectively.

| Evaluation seed | Policy | Wins | Conversions | Spend (CNY) | Synthetic ROAS |
| --- | --- | ---: | ---: | ---: | ---: |
| 202 | fixed | 344 | 7 | 0.137600000 | 50.8721 |
| 202 | learned-paced | 995 | 1 | 2.993584500 | 0.3340 |
| 202 | market-paced | 4229 | 181 | 2.999360316 | 60.3462 |
| 303 | fixed | 303 | 9 | 0.121200000 | 74.2574 |
| 303 | learned-paced | 976 | 2 | 2.997897940 | 0.6671 |
| 303 | market-paced | 4230 | 175 | 2.999795567 | 58.3373 |

Both comparisons versus learned-paced meet the 1% spend tolerance. Fixed
spends substantially less and is not comparable. The original learned-paced
baseline overbids relative to the generated market; the historical cap
reduces overbidding and changes context selection under pacing. The large
synthetic improvement is **not** a real-world conversion lift, benchmark
against an optimized commercial DSP, calibrated win probability, or evidence
of causal advertising effectiveness. A fresh synthetic holdout and eventually
authorized logged auction feedback with censoring-aware estimation would be
needed for stronger conclusions.


## Expected-surplus bidding from the empirical win curve (AD-ALG-007)

Run the offline experiment with independent validation and evaluation seeds:

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 3000000000 -market-validation-seed 101 -market-eval-seed 202 \
  -market-surplus > market-surplus-202.json
```

This experiment reuses the train-only response estimator and six-context
historical market distribution from AD-ALG-003b. For each context, it
estimates the win probability at each of the fixed historical quantile
prices as `historical_wins_at_price / observations`. It selects the candidate
with maximum expected surplus:

```text
expected_surplus(bid) = P(win | bid, context) * (modeled_conversion_value - bid)
```

The model evaluates only the fixed 10/25/50/75/90/100 quantile candidates.
This is a six-point empirical CDF, not a continuous or independently
calibrated commercial-exchange win model. Ties choose the lower bid, then the
lower quantile. A candidate with no positive expected surplus abstains.

The proposal reads only the frozen training response model, historical
market curve, pre-auction placement/device context and conversion value. The
response value is the simulator's smoothed six-group `BidModel`; it does not
consume the separate calibrated logistic `predict.CalibratedArtifact` from
#132 because the two feature schemas are not yet aligned. No calibration or
model-artifact interoperability is claimed.
Current competitor offers, current floor, current outcomes, oracle response
probabilities and validation/test labels do not enter the proposal. Existing
first-price clearing, global budget and request-prefix pacing remain the
synthetic evaluation gates. Win-probability Brier, log loss and ten-bin ECE
are reported on bids admitted by those gates, separately for validation and
independent evaluation. The nested baseline report retains fixed, learned-
paced and validation-selected market-quantile comparisons; the surplus
policy itself has no validation-fitted parameter.

All values remain deterministic synthetic evidence. The experiment does not
establish real-exchange win-probability calibration, causal conversion lift,
commercial DSP superiority, online readiness, budget reservation, delivery
or billing authority. Real use would require authorized auction logs,
consistent bid/floor/clearing semantics, exploration or propensity evidence,
and censoring-aware evaluation before any serving integration.
