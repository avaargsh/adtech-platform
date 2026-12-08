# AD-ALG-001: Deterministic RTB simulator

A CPU-only, offline experiment harness, not an alternate serving stack. It
imports the existing `internal/auction.Clear` pure rule. A local synthetic
spend counter enforces the experiment budget; it does not import or restore the
historical in-memory budget model (test-only in the product candidate). It never
connects to a gateway, DSP, PostgreSQL or live
delivery/billing system, and has no new dependencies.

## Run and replay

From the repository root (Go 1.23+):

```sh
go run ./cmd/rtb-sim -seed 42 -requests 1000 > report.json
go run ./cmd/rtb-sim -seed 42 -requests 1000 > replay.json
cmp report.json replay.json
go test -count=1 ./algorithms/simulator/... ./cmd/rtb-sim
```

Use `-budget-nano`, `-fixed-bid-micro-cpm`, and `-conversion-value-nano`
to change the common budget cap and campaign parameters. Each invocation
is a fresh simulated experiment. Request count is bounded to 1–10,000;
invalid input exits nonzero without a report.

## Scenario and event contract (rtb-sim/v1)

- Local PCG seeded traffic generation: ordered request IDs, floor, synthetic
  pCTR and click-conditional pCVR (basis points), three competing bid prices,
  and pre-sampled potential clicked/converted outcomes. Both strategies
  reuse the same inputs and latent draws, including when budget policies differ.
  The scenario SHA-256 covers the generated ordered inputs and latent outcomes,
  not the strategy, budget or result. A v1 golden digest guards generator drift.
- One focal campaign in synthetic CNY, two versioned rules:
  `fixed-v1` proposes a constant positive price; `expected-value-v1`
  proposes the integer floor of pCTR × pCVR × conversion value in matching
  units. Neither sees the current competing prices or latent outcomes.
- Prices are integer micro-CPM (10^-6 currency units per thousand impressions);
  numerically one micro-CPM is one nano currency unit per impression. For
  example 4.8% × 5.0% × CNY 100 yields 240,000,000 micro-CPM, or CNY 240 CPM.
  All charges and budgets use integer nano currency units.
- A proposed bid exceeding remaining focal budget is excluded before clearing,
  not clipped. Zero bid abstains. The existing auction handles floor, no-fill,
  winner and deterministic identity ties. Only a focal win triggers an
  immediate synthetic charge; competitor wins never charge the focal budget.
- JSON report contains version, currency, campaign, config, scenario hash and
  both strategies' summaries plus one ordered decision per request. Decision
  records include proposed/admitted bid, market bids, winner, clearing price,
  focal charge, remaining budget and linked impression/click/conversion flags.
  The experiment key is report version + scenario hash + config; within it
  strategy + request ID + campaign ID identify the focal event chain.
  Focal clicks require an impression and conversions require a click.
  Flags on losses mean **not observed**, not negative training labels.
- No timestamps, maps in output, process-global randomness or network effects.
  Byte-identical replay requires the same v1 implementation and config.
  The original Go validation workflow discovers all algorithm and CLI test packages.

## Example executed synthetic comparison

Seed 42; 10,000 requests; per-strategy cap 10,000,000,000 nano (CNY 10);
fixed bid 400,000 micro-CPM, value 1,000,000,000 nano per conversion:

```sh
go run ./cmd/rtb-sim -seed 42 -requests 10000 -budget-nano 10000000000 > report.json
```

Scenario SHA-256:
`3a74f3cb74383459ae853f1ba5312c9a9c7c39364afd1f41e9ec48b521528dfb`

| Rule | Wins | Clicks | Conversions | Spend (nano) | Remaining (nano) | Budget blocks |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| fixed-v1 | 289 | 16 | 0 | 115600000 | 9884400000 | 0 |
| expected-value-v1 | 3045 | 168 | 8 | 9999911320 | 88680 | 6655 |

These are **equal budget caps**, not equal realized spend; the intentionally
fixed baseline is weak. This experiment does not establish strategy superiority
or generalization. CPA is undefined when conversions are zero, and ROAS uses
synthetic conversion value, not measured revenue.

## Explicit multi-bidder scenario replay (AD-ALG-001a)

`algorithms/simulator/replay` preserves the explicit ordered-round replay
from #128. Every participant has a finite synthetic budget; unaffordable
bids are excluded before first-price clearing. It copies the input balances,
rejects unknown bidders/duplicate rounds/duplicate bid identities and
returns no partial result on validation error. Both offline modes share
`internal/auction.Clear`; neither imports the retired budget model.

Unlike the paired focal-campaign experiment above, replay depletes the
winning bidder's own synthetic balance, including competitors. The paired
experiment instead treats the competitor quotes as exogenous and charges
only the focal campaign. Do not substitute one model for the other or compare
results without declaring the market assumptions. The replay library is not
a new HTTP endpoint, production budget manager or settlement authority.

## Evidence boundary and next step

No real traffic, learned/calibrated model, delayed conversions, attribution,
market feedback, pacing, propensity or unbiased counterfactual evaluation,
production latency, online serving or actual financial settlement is proven.
The revealed synthetic competitor quotes and immediate response assumptions
are simulation-only. AD-ALG-002 should define a separately versioned event
dataset schema, observation/missing-label semantics, splits and export
validation before training any predictive models.

## Calibrated RTB response + market surplus (AD-ALG-008)

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 3000000000 -market-validation-seed 101 -market-eval-seed 202 \
  -calibrated-decision
```

Repeat with evaluation seed 303; the response artifact and historical market
must remain unchanged. This mode uses the existing fully observed synthetic
behavior policy (a fixed bid above the generated market/floors) for fitting
and diagnostic response metrics:

- LR fits only the 60% prefix of the training seed. Platt calibrates CTR and
  click-conditional CVR on all rows of a distinct validation seed.
- The artifact `rtb-calibrated-model/v1` explicitly binds
  `rtb-context-and-floor/v1`, training-row digest, model fingerprint,
  calibration-row digest and calibration fingerprint. The original
  `ad-context/reference-one-hot/v1` artifact is not interchangeable.
- The frozen model uses only device, placement and known request floor.
  Downward BPS quantization and integer expected value feed the existing
  historical win-probability / surplus objective. Points below the current
  floor are excluded. No current competitor quotes or oracle labels are
  exposed to the response scorer.
- The independent evaluation seed reports raw/calibrated CTR, conditional CVR
  and joint conversion metrics from observed behavior-policy labels; separately
  it runs the frozen paced strategy against identical synthetic competitors.
  The evaluated win-probability bins cover **admitted bids only**.
- Compare against the group-rate surplus, selected market quantile and learned
  paced baselines only at the same realized-spend gate (within 1%); a conversion
  delta is omitted when not comparable. The group surplus baseline does not
  use current-request floor; this is a combined policy comparison, not an
  isolated estimate of calibration uplift.

The market CDF is grouped by device/placement, not conditioned on current
floor. It is an empirical approximation, not a calibrated conditional win
model. Full observation and exact competitor thresholds are simulator-only
assumptions. Calibration is not guaranteed to improve every held-out metric.
Canonical encoding/fingerprints detect structural inconsistency, not provenance
authenticity. No traffic serving, billing, reservation, ledger or model
deployment authority is added.

Executed synthetic evidence (training seed 42, validation seed 101, 10,000
requests, 3,000,000,000 nano budget per policy):

| Evaluation seed | Strategy | Wins | Conversions | Spend (nano) |
| --- | --- | ---: | ---: | ---: |
| 202 | Calibrated surplus | 3337 | 153 | 2999879890 |
| 202 | Group surplus | 3337 | 153 | 2999879890 |
| 202 | Selected quantile | 4229 | 181 | 2999360316 |
| 303 | Calibrated surplus | 3337 | 142 | 2999848026 |
| 303 | Group surplus | 3337 | 142 | 2999848026 |
| 303 | Selected quantile | 4230 | 175 | 2999795567 |

All three policies are within the 1% comparable-spend gate for both seeds.
CTR and conditional CVR log loss improved slightly on both holdouts; joint
conversion log loss changed from 0.157136 to 0.157230 (202), and from 0.151258
to 0.151222 (303). The calibrated policy is identical to group surplus on
these fixtures and underperforms the selected quantile on conversions.
This is a reproducible negative result, not a rollout recommendation:
the remaining challenge is market resolution / budget allocation rather than
assuming a better response model necessarily produces better bids.

### Gate the actual RTB response scorer before offline bidding

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 3000000000 -market-validation-seed 101 -market-eval-seed 801 \
  -calibrated-decision -calibration-selection-seeds 701,702
```

The `rtb-gated-decision/v1` report reuses the actual independent-seed
`rtb-calibrated-model/v1` artifact, not the censored-observation benchmark
model. Isotonic is fitted on exactly the same calibration rows as Platt
(the source digest and counts must match). The shared AD-ALG-013b gate
compares identity, Platt and isotonic on 2–8 independent selection seeds
which must differ from the model-training, calibration/market-validation
and final evaluation seeds. The selected CTR/CVR pair and every metric
violation are bound to the model and calibration fingerprints, selection
row digests and fitted isotonic maps. The gate fingerprint detects
inconsistency, not authenticity.

Only the selected frozen pair is used by the typed prebid scorer; identity
fallback submits raw predictions, rounded down to BPS. The same scorer
drives the existing surplus/first-price/pacing/budget path. The final
response evaluation reports identity and selected metrics without
changing selection. Omitting selection seeds retains the original
**ungated research diagnostic**, not a promotion or serving path. The gate
is an offline experiment, not a signed artifact or real-money approval.

## Budget-weighted conditional market (AD-ALG-009a)

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 3000000000 -market-validation-seed 101 -market-eval-seed 202 \
  -budget-weighted
```

This is a fixed, validation-selected **shadow price** (cost multiplier), not
an online adaptive controller or a solved global constrained optimum.
For a prebid conversion value v, candidate price b and empirical win
probability F(b|context, floor band), choose a positive maximum of
F(b|context, floor band) * (v - lambda*b); ties choose lower price and then
lower quantile. Actual expected surplus is reported without the multiplier.
The multiplier is bounded 1x–128x and uses BPS integer arithmetic. The
existing per-request prefix budget and remaining budget gates are unchanged.

- Fit 24 market groups (2 devices x 3 placements x 4 fixed floor bands:
  [0,300k), [300k,500k), [500k,700k), [700k,+inf)) on the 60% training
  prefix only; retain 20 quantiles (5%, 10%, ..., 100%). Reject sparse groups.
- The calibrated response model is shared with AD-ALG-008, frozen before
  policy selection. The scorer sees only the typed prebid features.
- Evaluate the fixed grid 1,2,4,8,12,16,24,32,48,64,96,128 on the validation
  seed using independent equal budget caps, reusing the same prebid scores.
  Choose highest observed conversions, then lower spend, then lower weight.
- Freeze the selected weight and market digest before generating the holdout.
  Compare with the existing scored surplus and market quantile policies.
  Actual-spend comparisons remain fail-closed at the 1% tolerance.

Executed synthetic evidence (training seed 42, validation seed 101, 10,000
requests, 3,000,000,000 nano budget per policy; selection was 48x on validation,
360 conversions, 2,793,808,060 nano spend):

| Evaluation seed | Budget-weighted conversions | Weighted spend (nano) | Calibrated surplus conversions | Market quantile conversions |
| --- | ---: | ---: | ---: | ---: |
| 202 | 354 | 2765565832 | 153 | 181 |
| 303 | 341 | 2759602210 | 142 | 175 |
| 404 | 391 | 2793371881 | 164 | 207 |

Conditional market SHA-256 remained
`8d5f48df273dbdd0fc8f5ab34d1183b4f9598864b925af4121c3a29ab4705f12`
for all three seeds. The new policy stayed within the cap and obtained more
synthetic conversions, but spent 6.9–8.0% less than the baselines. All
actual-spend comparison flags are false and conversion deltas are omitted.
These are equal-cap results, not matched-spend performance claims. The
combined change (floor conditioning, finer grid, and cost weight) is not
an isolated causal effect of any one component. The benchmark still assumes
fully observed synthetic market/response evidence, not production traffic.
A dynamic feedback/pacing controller and matched-spend evaluation on fresh
holdouts are follow-up work; no online admission or financial authority
has changed.

## Gated shadow price and causal budget feedback (AD-ALG-009b)

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -budget-nano 3000000000 -market-validation-seed 101 -market-eval-seed 804 \
  -budget-weighted -calibration-selection-seeds 701,702 \
  -budget-policy-validation-seed 703
```

The `rtb-gated-budget/v1` report requires five mutually exclusive provenance
roles: training (42), response calibration (101), gate selection (701/702),
budget policy validation (703), and final evaluation (804 etc.). The legacy
`-market-validation-seed` flag denotes **response calibration** in this mode;
both market quantile and budget controller selection use the separate
`-budget-policy-validation-seed`. The gate and actual model/scorer are
shared with AD-ALG-008; the prior ungated fixed-price experiment is retained
as a research diagnostic. Missing, empty or overlapping seed roles fail.

The existing 24-group conditional market and fixed shadow-price grid are
unchanged. After choosing the fixed weight on policy validation, the
feedback controller relaxes the multiplier using the prior settled prefix:

- target = floor(budget * completed requests / total requests);
- deficit BPS = floor(10000 * (target - settled spend) / target), or 0
  when target is 0;
- effective multiplier = base - (base - 1x) * min(gain * deficit BPS, 10000) / 10000
  (integer BPS arithmetic).

The fixed gain grid is 0, 4, 16, 64, 256, 1024 (gain 0 reproduces the fixed
policy). Prefer validation candidates attaining at least 99% of the cap,
then maximize conversions, lower spend, and lower gain; if none attain
99%, prefer greatest spend and mark comparability only from actual
holdout spend. The gain is frozen before evaluation. The original
per-request prefix cap and total budget remain authoritative. No current
or future competitor prices or response outcomes enter the controller.
This is proportional feedback, **not full PID or a learned dual optimizer**.

Executed 10,000 requests per scenario with the command above, holdout seeds
804/805/806, and independent 3B nano caps. Gate selects Identity; gate SHA
`2b2c35e213894f88768a869a771e45ce7a0a3596cbe9aaa22e0cfe279f095056`.
The fixed weight is 48x; selected gain is 64 (371 validation conversions,
2,993,957,656 nano spend). Market and gate fingerprints, selected weight,
and gain remain unchanged across holdouts.

| Seed | Fixed weight conversions / spend (nano) | Feedback conversions / spend (nano) | Quantile conversions / spend (nano) | Matched spend delta vs quantile |
| --- | ---: | ---: | ---: | ---: |
| 804 | 385 / 2763633927 | 380 / 2983191399 | 185 / 2999388323 | +195 |
| 805 | 358 / 2767265784 | 353 / 2986452690 | 170 / 2997555647 | +183 |
| 806 | 396 / 2749928959 | 388 / 2990723935 | 197 / 2999687454 | +191 |

All feedback/quantile and feedback/scored-surplus comparisons pass the
existing 1% realized-spend gate. Maximum prefix deficit is below 0.73% of
total budget on all three feedback runs; no overspend. All feedback/fixed
comparisons remain **not comparable**: fixed spends less and yields more
conversions on these fixtures. Thus feedback solves the budget-attainment
experiment and provides matched-spend evidence versus the older quantile
and surplus baselines; it does not establish superiority over the fixed
48x policy. No production or causal single-component lift claim.
Repeat seed 804 output SHA-256:
`27a5f3a7fd1f9f10eb53dfb4ed0f74632f3093e85ec8ed66a436a5b0a412ba8b`.

### Feedback control evidence and stability diagnostics

The proportional feedback law is unchanged. The report now records the
realized utilization in BPS, explicit 99%-of-cap attainment (false for a
zero budget), absolute 1x floor-weight request count, number of adjacent
weight changes, maximum absolute adjacent weight step in BPS, and
settled-prefix checkpoints every 250 requests, including request 0 and
the terminal prefix. These are sampled **observations**, not a 250-request
controller update interval. The feedback multiplier still changes per
request. The terminal checkpoint omits the next multiplier because no
subsequent auction occurs.

Each checkpoint contains the completed request count, linear prefix target,
settled spend, normalized deficit and next request's actual multiplier.
The evidence is accumulated from the canonical settled-prefix callback;
no extra predictions or counterfactual outcomes are consumed. Unit tests
replay the same auction, reconstruct actual charges, validate all checkpoints
and full-resolution weight-change statistics, and prove gain 0 is the fixed
policy ablation. Integer ratios also cover zero and MaxInt64 budgets.

Fresh independent evaluation seeds 807/808/809 use the same frozen gate
(Identity), 48x anchor, gain 64, policy-validation seed 703 and 3B nano cap
as above. Seed 804 was repeated for regression; conversions and spend
match the previously recorded result exactly. New report fields change
the JSON digest, not the underlying auction decisions.

| Seed | Feedback conversions | Feedback spend (nano) | Utilization (BPS) | Quantile conversions | Quantile comparable delta | Weight changes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 807 | 370 | 2993089213 | 9976 | 204 | +166 | 9950 |
| 808 | 367 | 2991109659 | 9970 | 181 | +186 | 9935 |
| 809 | 373 | 2985557282 | 9951 | 191 | +182 | 9941 |

All three meet the 1% realized-spend gate against the quantile policy,
but not against the static shadow-price policy. Each trace has 41
checkpoints. The maximum adjacent weight step is 470,000 BPS (47x) for
all three; the controller varies on over 99% of adjacent requests.
This is a concrete chattering/stability warning, not proof of control
instability in a real auction. A rate-limited or windowed feedback
candidate should be compared on new independent policy-validation and
holdout seeds before adoption; no such policy is promoted here.

Repeated seed 804 with the expanded report is byte-identical; new JSON
SHA-256: `fe441911ea89add4a59228361ea6d102a2d9faac9637184aa1bf4eba9e08e4f1`
(the earlier digest is historical).

## Single-factor budget ablation (AD-ALG-009c)

The gated budget report now includes `ablation` (`budget-ablation/v1`),
with the following five ordered policies on the **same** evaluation
requests, frozen response scorer, conversion value and independent equal
synthetic caps:

1. Existing scored context-only surplus (6 groups, 6 quantiles, cost 1x).
2. Context-only surplus with 20 quantiles (change grid resolution only).
3. Floor-conditioned surplus with 24 groups and the same 20 quantiles
   (change the market conditioning only; current floor feasibility remains
   enforced at every stage).
4. The selected fixed cost weight from the independent policy-validation
   run (change shadow price only).
5. The selected causal feedback gain from the same policy-validation run
   (change feedback only).

Coarse/fine market digests bind the identical training prefix; common
quantiles, counts and contexts are tested for equality. Stages 1, 4 and 5
reuse the exact existing results, not a second clearing implementation.
Each stage includes config, realized spend, conversions, utilization BPS,
CPA (nano per conversion), ROAS (synthetic value/spend) and win metrics.
CPA is null without conversions; ROAS is null without spend. Every
adjacent comparison uses the 1% realized-spend gate and excludes
conversion delta when incomparable. Equal caps alone are not matched spend.
These are ordered controlled synthetic comparisons, not a full factorial
interaction analysis or real-market causal inference.

Executed the same gated CLI command with train seed 42, calibration 101,
selection 701/702, policy validation 703, evaluation seeds 813/814/815 and
10,000 requests. Each cap tunes its own weight/gain on validation, then
freezes them, so this measures budget-scale sensitivity, not a single
policy's out-of-distribution transfer. Identity was selected in all runs.

| Budget cap (nano) | Seed | Coarse | Fine | Conditional 1x | Fixed weighted | Feedback | Fixed / feedback utilization (BPS) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1,500,000,000 | 813 | 69 | 69 | 88 | 232 | 232 | 9996 / 9996 |
| 1,500,000,000 | 814 | 68 | 68 | 88 | 226 | 226 | 9996 / 9996 |
| 1,500,000,000 | 815 | 73 | 73 | 68 | 192 | 192 | 9995 / 9995 |
| 3,000,000,000 | 813 | 154 | 154 | 176 | 382 | 379 | 9250 / 9989 |
| 3,000,000,000 | 814 | 144 | 144 | 152 | 377 | 368 | 9413 / 9981 |
| 3,000,000,000 | 815 | 151 | 151 | 128 | 329 | 321 | 9275 / 9963 |
| 4,500,000,000 | 813 | 217 | 217 | 261 | 431 | 428 | 9192 / 9989 |
| 4,500,000,000 | 814 | 212 | 212 | 223 | 425 | 416 | 9184 / 9972 |
| 4,500,000,000 | 815 | 209 | 209 | 212 | 383 | 382 | 9112 / 9978 |

Results are synthetic conversion counts. Validation picked 96x/0, 48x/64,
and 24x/64 (fixed weight/gain) respectively. All nine feedback runs
attained 99% of cap and were comparable to the market quantile baseline.
No overspend. Coarse versus fine was identical in all nine holdouts;
floor-conditioning was comparable but mixed (+19/+20/-5, +22/+8/-23,
+44/+11/+3). At the low cap the fixed weight yielded +144/+138/+124
conversions versus the unweighted conditional market at matched spend,
and validation retained gain 0. At the two higher caps, fixed versus
unweighted and feedback versus fixed were **not** comparable. More
consumption under feedback did not imply more conversions than fixed.
Rate limiting/windowed feedback remains a separate follow-up experiment.

The 3B/813 report was reproduced byte-for-byte:
`7e11da4793650354d8d145704e3525247254c26938a72dd305e26c9416885a18`.
No promotion, online serving, live traffic or financial authority.

## Stability-constrained budget feedback (AD-ALG-009d)

The gated budget report also contains `stability` (`budget-stability/v1`).
It retains the original per-request proportional controller as a diagnostic
and uses the **same** canonical settled-prefix auction callback and
evidence collector. A bounded controller holds the multiplier until a
completed-request block boundary, subtracts a 5 BPS deadband from the
cumulative prefix deficit ratio, and moves toward the resulting target
multiplier by at most the configured absolute step. The anchor and 1x
floor remain hard bounds. The budget cap and first-price clearing are
unchanged. This is sampled proportional control, not a full PID, sliding
window estimator or dual optimizer.

The fixed candidate grid contains static gain 0 and 12 combinations of
gain 64/256, update interval 10/25/50 requests, and maximum step
20,000/80,000 multiplier BPS (2x/8x). No holdout outcomes enter selection.
Candidates attaining at least 99% of cap take priority; if none attain it,
prefer greatest spend. Within that priority choose highest conversions,
then lowest weight changes, maximum step, and spend, then fixed grid order.
Gain 0 produces exactly the fixed policy. Report selected validation and
holdout metrics, exact held-weight checkpoints, and matched-spend gates
against fixed, original feedback, market quantile and scored surplus.

Executed independent policy-validation seed 704 and holdouts 821/822/823
using the prior gated CLI command with 10,000 requests per scenario,
training 42, calibration 101, selection 701/702. Each cap is tuned
independently before holdout. Identity calibration gate and conditional
market fingerprints remain unchanged. These are synthetic experiments.

| Cap (nano) | Seed | Original conversions | Stable conversions | Original utilization BPS | Stable utilization BPS | Original weight changes | Stable changes |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1,500,000,000 | 821 | 216 | 222 | 9993 | 9989 | 9991 | 0 |
| 1,500,000,000 | 822 | 219 | 239 | 9995 | 9995 | 9993 | 0 |
| 1,500,000,000 | 823 | 215 | 223 | 9992 | 9993 | 9993 | 0 |
| 3,000,000,000 | 821 | 360 | 368 | 9959 | 9956 | 9934 | 396 |
| 3,000,000,000 | 822 | 366 | 374 | 9985 | 9986 | 9943 | 390 |
| 3,000,000,000 | 823 | 378 | 374 | 9935 | 9925 | 9945 | 391 |
| 4,500,000,000 | 821 | 415 | 412 | 9976 | 9971 | 9739 | 195 |
| 4,500,000,000 | 822 | 421 | 420 | 9995 | 9990 | 9744 | 190 |
| 4,500,000,000 | 823 | 436 | 436 | 9956 | 9950 | 9743 | 196 |

Validation chose anchors 96x, 48x, 24x respectively, with static gain 0,
gain 64 / interval 25 / 2x max step, and gain 64 / interval 50 / 2x max
step. Maximum adjacent step in original feedback was 95x/47x/23x;
the bounded replay was 0x/2x/2x. All nine bounded runs attained 99% of the
cap, stayed within the canonical hard budget and within 1% realized spend
of original feedback and market quantile. Max prefix deficit was below
0.75% of total cap. Conversion changes versus feedback are mixed:
+6/+20/+8, +8/+8/-4, -3/-1/0. Fixed comparisons remain incomparable at
the two higher caps. This demonstrates reduced measured weight churn and
a bounded adjacent step, not mathematical closed-loop stability or general
conversion superiority. The five-stage ablation remains unchanged.

Repeated 3B seed 821 report byte-for-byte:
`a274917b2336bca999c1ef80a29876db6346db41bdf59aeaf9b454014ab79c42`.
No serving promotion, live traffic, real funds or source-ledger changes.

### Explicit stability acceptance audit (AD-ALG-009e)

Candidate ranking and clearing remain unchanged. Every validation candidate,
the selected validation result and the held-out evaluation now disclose
six independent acceptance conditions: reference and candidate each
attain at least 99% of cap, realized spend passes the existing 1% match
gate, candidate conversions retain at least 95% of the reference, and
both observed weight changes and maximum adjacent step strictly decrease.
`passed` is their conjunction. This is an **offline evidence gate**, not
an additional selection algorithm, and never authorizes serving. A
best-effort underdelivery fallback, zero budget, or tie with an already
static reference cannot pass. The validation assessment is frozen before
holdout generation; the evaluation assessment never changes selection.

New evaluation: train 42, calibration 101, gate selection 701/702,
policy validation 720, holdouts 831/832/833, 10,000 requests, 3B nano cap.
9/13 validation candidates passed the audit; the existing selector
chose one of them (48x anchor, gain 64, update interval 50, maximum step
20,000 BPS, deadband 5 BPS). The proportional reference also uses gain 64.

| Seed | Proportional / bounded conversions | Bounded spend (nano) | Bounded utilization BPS | Weight changes (reference / bounded) | Audit |
| --- | ---: | ---: | ---: | ---: | --- |
| 831 | 363 / 367 | 2983944334 | 9946 | 9944 / 196 | pass |
| 832 | 337 / 338 | 2994025527 | 9980 | 9939 / 199 | pass |
| 833 | 348 / 353 | 2994388272 | 9981 | 9944 / 197 | pass |

Maximum adjacent step fell from 470,000 to 20,000 BPS (47x to 2x),
but max prefix deficit increased from 15,567,984 / 18,504,517 /
19,694,954 to 23,287,711 / 22,092,254 / 20,977,743 nano respectively.
No overspend; all three paired conversion deltas are at comparable
realized spend, not statistically established uplift. No delayed charge,
traffic-drift or distributed control robustness is implied. Independent
reconstruction of each request's bounded multiplier and actual charge
tests each prefix, step/interval, checkpoint and aggregate evidence.
Repeated seed 831 with the additive audit fields reproduced byte-for-byte
SHA-256 `7b320bcecd40d2071ac725804c43baa62ae8b21ae3259915d872afc40bfe46c1`.
Earlier JSON hashes are historical before the additive audit fields.

### Projected windowed dual pacing candidate (AD-ALG-009f)

The gated offline report now has an additive `dual` section. The existing
fixed, proportional, stability and five-stage ablation reports and the
ungated contract are unchanged. This is a projected dual-inspired update,
not an optimality, convergence, regret or live-servability guarantee.

Start from the validation-selected fixed cost multiplier. For each **fully
settled** request block, calculate its target increment T and charged
spend increment S from the previous sampled prefix. With BPS scale 10,000:

```text
error = clip((S - T) / T, -1, 1)    # T == 0: no update
step  = sign(error) * min(2x, eta * max(abs(error) - 0.0005, 0))
lambda_next = clip(lambda_current + step, 1x, 128x)
```

All calculations use integer BPS (round toward zero). The signed block
error can become positive when a later block catches up an earlier
deficit even though the hard cumulative prefix cap is never exceeded.
Hold the multiplier between window boundaries; only completed blocks
update it. The independent replay owns all state; no impression/click/
conversion label, hidden market price, outstanding charge or future
request enters the controller. The original auction, spend accounting and
strict prefix cap remain authoritative. Zero-target windows advance the
sampled prefix but do not move the multiplier.

Validation grid fixed in advance: static zero step, plus 25/50/100-request
intervals × eta 20,000/80,000/320,000 BPS; deadband 5 BPS and maximum
adjacent step 20,000 BPS for all. Select by the bounded policy's existing
ranking (99% attainment, spend if underattaining, conversions, change
count, maximum step, spend, fixed grid order); freeze before generating
holdout. Report all 10 validation candidates, selected validation and
holdout, trace, weight bounds, utilization, CPA/ROAS and spend-gated
comparisons against all five existing policies. No gain claim is made
when spend is not comparable.

Reproduction (synthetic only; amounts are nano units):
```sh
for cap in 1500000000 3000000000 4500000000; do
  for seed in 831 832 833; do
    go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 \
      -requests 10000 -budget-nano "$cap" -market-validation-seed 101 \
      -market-eval-seed "$seed" -budget-weighted \
      -calibration-selection-seeds 701,702 -budget-policy-validation-seed 705
  done
done
```

The selected interval is 50 for all caps. The validation anchors are 96x,
48x, 24x; eta respectively 8x, 8x, 32x. Validation utilization is
9996/9955/9947 BPS and conversions 217/359/398. Each configuration is
identical across its three holdouts.

| Cap (B nano) | Seed | Dual spend (nano) | Dual utilization BPS | Conversions (bounded / dual) | Weight changes (bounded / dual) |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1.5 | 831 | 1498067817 | 9987 | 202 / 211 | 193 / 198 |
| 1.5 | 832 | 1499280523 | 9995 | 195 / 207 | 181 / 199 |
| 1.5 | 833 | 1499719532 | 9998 | 211 / 203 | 183 / 199 |
| 3.0 | 831 | 2968457022 | 9894 | 367 / 375 | 196 / 198 |
| 3.0 | 832 | 2995300761 | 9984 | 338 / 353 | 199 / 199 |
| 3.0 | 833 | 2992017291 | 9973 | 353 / 363 | 197 / 198 |
| 4.5 | 831 | 4495506699 | 9990 | 407 / 414 | 964 / 197 |
| 4.5 | 832 | 4499769565 | 9999 | 391 / 380 | 957 / 197 |
| 4.5 | 833 | 4499367360 | 9998 | 396 / 382 | 977 / 197 |

No overspend in all nine scenarios, each with 10,000 requests. All nine
dual/bounded comparisons satisfy the existing 1% realized-spend match.
The candidate attains 99% in eight of nine, with six positive and three
negative conversion deltas against bounded feedback. Compared with
bounded control, the 3B cases have larger max prefix deficits (dual
46,917,763/38,373,172/45,643,456 versus bounded
23,287,711/22,092,254/20,977,743 nano). At 4.5B, weight changes fall but
conversions fall on two of three holdouts. Against proportional feedback,
all nine spends match but the conversion deltas are mixed; versus fixed,
only the three 1.5B scenarios match and each has one fewer conversion.
We do **not** promote the dual policy: neither consistent gain nor
delivery/tracking robustness is established. The experiment is not an
A/B significance test, and the hard cap masks production overspend risk.
Delayed settlement, demand drift, multi-campaign coordination, and
distributed control remain separate acceptance problems.

Independent reconstruction of every settled prefix verifies the exact
signed update, bounds, schedule, aggregate and terminal checkpoint.
Zero-step output matches the fixed shadow-price policy (apart from the
strategy label). Repeated 3B/831 output is byte-for-byte identical:
SHA-256 `e9e2939d7f4ed791f6bcb4665595a8b68be3b9d732fbc360bd0b6279b94049ac`.
Older JSON hashes refer to reports before the new additive field.

## Frozen-policy nonstationary stress suite (AD-ALG-010a)

Opt in with `-budget-stress` in gated budget mode. The ordinary report is
unchanged (including selection and five-stage ablation), and the additive
`stress` report (`budget-stress/v1`) evaluates the same frozen scorer,
conditional market, anchor, proportional gain and bounded controller.
No stress outcome can influence fitting or selection. Every stressed
case reuses the canonical auction and actual-spend prefix cap with three
independent equal synthetic budgets (fixed, proportional, bounded).

The fixed suite uses the evaluation seed's exact fixtures and scores:

- Double all competitor offers in the second half of request order.
- Double all competitor offers in the first half, then restore ordinary prices.
- Stable-partition non-video requests before video requests; keep every
  fixture, prebid feature, score and latent outcome paired. This is a
  composition/order shift, **not** a wall-clock QPS burst.
- Delay the controller observation by 100 completed requests.
- Combine the late price shock with the same measurement delay.

Fixture and baseline digests identify the paired market/composition
transformation. Delay-only retains the identical fixture digest, because
it changes controller knowledge, not traffic. Report the lag that
distinguishes `observed_through_requests` and `observed_spend_nano` from
the actual canonical spend at every 250-request checkpoint and terminal
prefix, plus the maximum and terminal unobserved charge. The controller
at request i receives the spend through max(0,i-D) completed requests;
the admission constraint still sees all synthetic actual charges through
i. The terminal measurement gap is before a final observation drain,
not unsettled money. This is measurement staleness, not a simulation of
asynchronous financial settlement, reservations, distributed workers or
billable-event idempotency.

Reproduce:

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 \
  -requests 10000 -budget-nano 3000000000 \
  -market-validation-seed 101 -calibration-selection-seeds 701,702 \
  -budget-policy-validation-seed 721 -market-eval-seed 841 \
  -budget-weighted -budget-stress
```

Two independent policy-selection runs use the same train/calibration/gate
roles. Fresh validation 721 elected a 32x fixed anchor and gain 0 for both
controllers; keep this negative result, do not discard it. Independently,
the previous experiment's already-selected policy from validation 720
(48x anchor, gain 64, bounded interval 50/step 2x/deadband 5 BPS) is
stress-tested with disjoint fresh holdouts. No parameter retuning on
the stressed holdouts. Results are not a comparison across validation
seeds at matched traffic.

| Case | Static selection 721: bounded utilization (seeds 841–843) | Active selection 720: bounded utilization (seeds 844–846) | Active audit pass |
| --- | ---: | ---: | ---: |
| Ordinary stationary (not a stress case) | 99.87–99.96% | 99.71–99.87% | 3/3 |
| Market price up late | 53.91–54.28% | 61.00–61.55% | 0/3 |
| Market price up early | 55.64–57.07% | 99.72–99.88% | 3/3 |
| Video concentrated late | 99.97–99.99% | 99.97–99.99% | 3/3 |
| Feedback delay 100 | 99.87–99.96% | 99.97–99.99% | 3/3 |
| Combined late price and delay | 53.91–54.28% | 62.08–62.85% | 0/3 |

All 30 paired stress cases (90 policy replays, each 10,000 requests)
are within their hard budget. Static ties cannot strictly improve the
chatter audit (0/15 pass). The active controller passes 9/15. Late
competitor-price escalation remains an explicit failure: both controllers
underdeliver, and their late-price realized spend is not comparable.
The frozen historical price support and end-of-horizon constraints can
limit adaptation; this experiment does not isolate their contributions.

For the active selection the 100-request delayed bounded policy converts
213/209/199 vs its paired delayed proportional reference 191/187/182
(matched spend), yet the ordinary bounded policy converted 389/373/391
on those same traffic seeds. Near-full spend is not proof of robustness:
stale measurements can seriously degrade efficiency. The bounded
controller's maximum unobserved spend in delay-only runs was
35,655,261 / 37,313,274 / 40,647,755 nano. Combined late-price/delay
fails attainment and the bounded controller changes weight 24 times vs
proportional 1, so reduced chatter cannot be claimed. All bounded runs
respect the configured step and interval irrespective of assessment.

Final report with observed-prefix evidence reproduced byte-for-byte:
721/841 SHA-256 `23ed1fe466340339a042413ee155f16bcd2e0a6623f164d4386494b43326d1d6`;
720/844 SHA-256 `eee69ebb886962049ce8264034d80e829c90fecd92159274a36bedd862f569a4`.
No production rollout, live traffic or financial authority.

After integration with AD-ALG-009f, ordinary gated reports also include
the independently evaluated `dual` diagnostic. The stress suite still
uses only its three documented frozen policies. For validation seed 720 /
holdout 844 the prior stress report is identical after removing only the
additive `dual` field; the integrated full report SHA-256 is
`9c0e9b8cfdc0e97902ff0036c0c1162dcf8fac604e6d9c972bc71bd381a72af3`.
Without `-budget-stress`, the integrated 705/831 ordinary report is
byte-identical to the dual-only report above.

### Timestamp-aligned budget feedback (AD-ALG-010b)

The earlier delayed controller receives spend through request prefix
j = max(0, i-D), but compares it to the target through current prefix i.
This treats the unobserved interval as a spend deficit and can saturate
the multiplier at 1x even if actual spending is near target. The aligned
candidate instead uses the **same observed prefix** for target and spend:

```text
j = max(0, completed_requests - delay_requests)
observed_target = prefix_budget(total_budget, j, total_requests)
desired = proportional_weight(anchor, gain, observed_target, observed_spend)
weight = existing_bounded_update(current_request_index, desired)
```

No imputed or unobserved actual charges enter the controller. Update
schedule, anchor, gain, rate limit, deadband, frozen response model and
market are identical. The canonical actual-charge admission cap still
applies at current prefix i+1. With no observation yet the target is
zero and the controller stays at the anchor. This is timestamp alignment,
not a predictive state observer or asynchronous financial settlement.

In `-budget-stress` reports only, the two delayed cases now include
`delay_compensation` (`observed-prefix-target/v1`): the aligned
replay, same-transformed-traffic zero-lag summary, matched-spend
comparisons and an explicit audit. The observation trace additionally
records the exact historical target. The diagnostic reference and prior
stress assessments remain unchanged; the ordinary report retains the
upstream dual candidate. Historical stress JSON hashes predate the
dual and alignment fields.

The audit requires delayed, aligned and same-traffic zero-lag policies
each attain at least 99% cap; spend be comparable to both references;
aligned conversions strictly improve over delayed and retain >=95% of
zero-lag conversions. No selection or serving authority follows. More
weight changes than a saturated delayed controller can be expected;
the same hard update interval and maximum step still apply.

Executed the previous stress command with frozen policy-validation seed
720 and fresh independent holdouts 851/852/853 (10,000 requests each,
3B nano, 48x anchor, gain64, interval50, max step2x, deadband5 BPS);
also static reference validation 721 / fresh holdout 854. No tuning on
these outcomes.

| Delay-only seed | Raw delayed conversions | Aligned conversions | Zero-lag conversions | Aligned utilization | Audit |
| --- | ---: | ---: | ---: | ---: | --- |
| 851 | 210 | 393 | 397 | 99.41% | pass |
| 852 | 197 | 363 | 367 | 99.93% | pass |
| 853 | 183 | 324 | 325 | 99.32% | pass |
| 854 (gain 0) | 385 | 385 | 385 | 99.91% | fail (tie) |

All three active alignments pass the 1% spend gates against both
references and retain 98.9%–99.7% of zero-lag conversions. Changes
increase from 79–82 to 193–197; max adjacent step stays at 2x. This is
recovery of synthetic efficiency, not fewer changes or general stability.
In the combined late-price/delay case aligned utilization is only
61.07–61.33% (active seeds); no audit passes, because all three
references underdeliver. The same transformed zero-lag summary, not the
unshocked ordinary run, is used for that audit. Static gain0 is unchanged
and does not falsely pass. No budget overspend in any replay.

Tests independently reconstruct all observed targets, charges, updates
and trace checkpoints with lag 0, 1, 100 and the entire horizon; zero lag
equals ordinary bounded policy, zero observations equal fixed anchor.
The final seed 851 report repeated byte-for-byte:
SHA-256 `a1848a198b67d4ebfb82e8376973f4c7113f4361b8ec62dc10481bec5726d666`.
Market-support adaptation, unknown/variable delay, clock-based pacing,
distributed observations and actual billing remain separate work.

### AD-ALG-010c · Completed-market drift under delayed observation

The stress report now includes a separate `market_drift`
(`completed-market-drift/v1`) diagnostic for each case. The policy
uses the same bounded budget feedback and, when delayed, the same
observed-prefix target alignment. Only its market support changes.

**Observation authority:** the simulator's exchange emits the minimum
winning competitor threshold (floor and deterministic identity ties
included) after each auction clears, even for no-bid/lost requests.
This is a synthetic full-information exchange feed, not a market price
that every external DSP can see. The canonical evaluator calls the
observer after recording the completed decision; the proposal gets
only prebid features and the eligible historical prefix. Outcome labels,
the current competitor bids, and future fixtures never enter this policy.

Fixed before running the new holdouts: at decision index i, the visible
prefix ends at j=max(0,i-delay). Start with the frozen training CDF.
Every 250 completed requests, once j>=1000, group the last 1000 visible
thresholds by the existing placement/device/floor-band grid. Replace a
group's empirical quantile CDF only if at least 20 samples support it
and the median differs from its frozen median by **more than 20%**.
Otherwise the group uses the frozen CDF (including recovery and sparse
groups). No tuning on the held-out outcomes. The market and spend feeds
both obey the configured request delay in the combined case. The
actual-charge per-request prefix cap and first-price clearing are
unchanged. All changes are in the simulator, not trading or billing.

Each checkpoint records the decision prefix, visible prefix, window
start, group sample counts, frozen/recent medians, adaptation flags,
and active-market SHA-256. Checkpoints never include a terminal update
that could not have influenced a bid. Compare against the frozen
bounded policy (aligned frozen for delayed cases), not a weaker raw
delayed controller. Recovery of 99% cap attainment and retention of
95% conversions **at matched spend** are separate diagnostics; they
do not grant policy promotion or serving authority.

Reproduce with the same command above (10,000 requests, 3B nano,
training 42, calibration 101, calibration gate 701/702, policy
validation 720, holdouts 861/862/863; anchor 48x, gain64, interval50,
max step2x, deadband5 BPS). For the fixed 1000/250/20/20% configuration:

| Stress | Seed | Frozen utilization | Adaptive utilization | Frozen → adaptive conversions | Spend comparable? |
| --- | ---: | ---: | ---: | ---: | --- |
| Late price 2x | 861 | 62.08% | 99.98% | 211 → 281 | no |
| Late price 2x | 862 | 61.42% | 99.92% | 209 → 292 | no |
| Late price 2x | 863 | 60.83% | 99.85% | 187 → 255 | no |
| Early price 2x | 861 | 99.90% | 99.91% | 219 → 282 | yes |
| Early price 2x | 862 | 99.51% | 99.51% | 224 → 271 | yes |
| Early price 2x | 863 | 99.58% | 99.58% | 203 → 262 | yes |
| Late price 2x + delay100 | 861 | 61.75% | 99.97% | 203 → 280 | no |
| Late price 2x + delay100 | 862 | 61.28% | 99.90% | 210 → 289 | no |
| Late price 2x + delay100 | 863 | 61.05% | 99.87% | 180 → 252 | no |

Utilization is truncated to BPS in the report. All six late/combined
runs recover >=99% attainment, but their conversion counts must not
be interpreted as equal-spend improvement. All three early-shock
comparisons meet the 1% spend tolerance and retain >=95% conversions.
Video-last and delay-only controls trigger zero adapted group
checkpoints across the three seeds and have identical summaries to
their frozen references. This is encouraging but not a statistical
claim about false alarms or production uplift.

The complete expanded seed861 JSON repeated byte-for-byte:
SHA-256 `aaa8651d1544b679065591fff1f352122b8145b2bff3a5c52324a5d240e7d467`.
Tests cover delayed window visibility, recovery to frozen support,
sparse groups, unchanged training data, future-shock prefix invariance,
canonical per-request spend conservation, deterministic replay,
full-horizon missing observations and zero-cap CLI reporting.
Experiments are restricted to synthetic full-information fixtures.
Censored win/loss-only market estimation, long/variable delays,
statistical uncertainty and actual billing are future work.

### AD-ALG-010d · Censored market-scale estimation

`-budget-stress` also returns `censored_market`
(`censored-market-scale/v1`). This is an incremental diagnostic rather
than a new serving bidder. The canonical post-clear evaluator exposes
a separate typed own-bid observation: observable context, known floor,
own eligible submitted price, and focal win/loss. No competitor offers,
clearing price, other winner identity or response labels enter this
hook. Each completed request retains its position in the delay buffer;
no-bids, budget/pacing refusals and below-floor offers have zero eligible
price and contribute **no** likelihood sample. The simulation assumes
complete and unambiguous win/loss notices for eligible submitted bids.

The market estimator starts with the existing **full-information
synthetic training curves**, so only the online update is censored.
It does not train an arbitrary CDF from losses or assume the own
winning first-price bid equals the competitor threshold. Instead it
fits one common scale across the frozen conditional curves, keeping
their shape and group structure fixed. The price support at a scale
is multiplied by that scale (clamped to the group floor-band minimum
and synthetic price ceiling); 1x is exactly the original curve.

For a completed eligible bid b with known context g, the modeled
win probability is F_g(b) on the scaled curve, interpolated between
sampled empirical support points and clipped to [0.01, 0.99] for
likelihood scoring. A duplicate price uses its rightmost CDF value.
Wins contribute -log(p) and losses -log(1-p). All scale candidates
are scored on the **same** visible own bid/outcome pairs, not on
counterfactual outcomes. The prior grid is 0.5x, 0.75x, 1x, 1.25x,
1.5x, 1.75x, 2x, 2.25x, 2.5x. Start at 1x; every 250 requests
with a full trailing 1,000-request visible window and at least 50
eligible bids, choose the scale closest to 1x among candidates
within 0.005 nats/bid of the best mean log loss. Apply it only if
it improves frozen mean log loss by at least 0.02 nats/bid;
otherwise reset to 1x. Sparse windows also reset to 1x.
Near-optimal candidate bounds describe likelihood sensitivity,
**not** confidence intervals. All thresholds/grid were fixed before
the new holdouts. Delay masks own outcome and spend observations
identically; true clearing, the actual prefix cap, bounded budget
controller and scores remain unchanged.

Evidence includes eligible and winning sample counts, every assessed
grid score, the near-optimal scale range, selected scale and active
CDF digest at each visible-prefix checkpoint. The typed observation
boundary and tests ensure changing hidden thresholds without
changing own eligible bids/outcomes cannot change estimation.
The report compares separately to the same frozen/target-aligned
reference and the completed full-information diagnostic. Conversion
deltas are omitted when actual spend differs beyond 1%.

Run the previous command with the same frozen training42/calibration101/
gate701,702/policy720 (10,000 requests, 3B nano; anchor48x, gain64,
interval50, max step2x, deadband5), and fresh holdouts 871/872/873:

| Stress | Seed | Frozen utilization | Censored utilization | Full-info utilization | Frozen / censored / full-info conversions |
| --- | ---: | ---: | ---: | ---: | --- |
| Late price 2x | 871 | 61.33% | 99.95% | 99.93% | 189 / 262 / 262 |
| Late price 2x | 872 | 61.77% | 99.82% | 99.95% | 221 / 285 / 290 |
| Late price 2x | 873 | 61.91% | 99.89% | 99.91% | 187 / 240 / 246 |
| Early price 2x | 871 | 99.83% | 99.81% | 99.82% | 225 / 273 / 280 |
| Early price 2x | 872 | 99.69% | 99.68% | 99.68% | 226 / 260 / 262 |
| Early price 2x | 873 | 99.67% | 99.68% | 99.68% | 183 / 238 / 250 |
| Late price 2x + delay100 | 871 | 61.15% | 99.95% | 99.95% | 188 / 250 / 250 |
| Late price 2x + delay100 | 872 | 61.69% | 99.80% | 99.92% | 212 / 279 / 288 |
| Late price 2x + delay100 | 873 | 61.71% | 99.90% | 99.95% | 186 / 238 / 245 |

All six late/combined runs recover >=99% cap, but their conversions
are not comparable at matched spend against the underdelivering
frozen reference. All 15 runs (including early shock and both negative
controls) are within the existing 1% spend comparison tolerance of
the full-information diagnostic and retain >=95% of its realized
conversions. Early-shock comparisons to frozen are also matched-spend.
Video-last and delay-only controls never select a non-unit scale and
have identical summaries to frozen. The first non-unit selection in
each late/combined shock occurs at request prefix 5500; the visible
prefix is respectively 5500 and 5400, and the shock starts at 5000.
All 15 adaptive runs conserve the cap and keep the configured weight
step bound. These small, synthetic, pre-specified uniform shock
experiments are not statistical evidence of real uplift.

Full seed871 report repeated byte-for-byte; SHA-256
`b8fd2465ce5ebeb7a30cb65ca2ab426eaded8d0c72dfd305ad0658710b243c89`.
Tests cover exact admission-to-observation projection, monotone CDF
and duplicate support, known scale sensitivity, ambiguous all-loss
support, sparse fallback, delayed visible windows, hidden-price and
label invariance, independent canonical replay counts and prefix cap,
future-shock isolation, entire-horizon delay, zero-budget CLI, and
ordinary-vs-stress report isolation.

Scope limitations: the training prior still uses an exchange oracle;
a single multiplicative scale cannot represent nonuniform or shape
drift. No-bid traffic provides no price information, and unobserved
bid-price regions are not identified. No controlled exploration,
missing/ambiguous notices, real exchange protocol, billing, or serving
integration. A censored-only training prior and context-local shifts
with bounded exploration are separate experiments, not product gates.
