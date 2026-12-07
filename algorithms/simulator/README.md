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
