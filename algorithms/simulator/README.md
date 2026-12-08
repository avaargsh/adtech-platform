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
