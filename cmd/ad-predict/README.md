# Offline CPU prediction CLI

```sh
go run ./cmd/ad-predict
go run ./cmd/ad-predict -mode artifact > model.json
go run ./cmd/ad-predict -mode score -artifact model.json -device mobile -placement feed -category grocery
go run ./cmd/ad-predict -mode benchmark -holdout-seeds 44,45,46 > benchmark.json
```

Benchmark mode trains LR once, fits Platt calibration on the validation split once, freezes both, and evaluates independent synthetic test streams. It reports per-seed raw/calibrated AUC, LogLoss, Brier and ECE plus mean, population standard deviation, minimum and maximum across holdouts. Default holdouts are 44,45,46. Seeds must be distinct from training/validation and each other. No best-seed selection or refitting occurs. Results are synthetic CPU experiments, not real traffic estimates or production bidding evidence.

Artifact mode emits canonical model JSON. Score mode reads a bounded artifact and scores pre-impression context. Structural validation is not authenticity verification. No production serving, auction, authorization or billing changes.

### Calibrated model-driven bid proposal

Export a validation-calibrated model artifact, then produce a bounded offline
bid proposal for one candidate:

```sh
go run ./cmd/ad-predict -mode calibrated-artifact > calibrated-model.json
go run ./cmd/ad-predict -mode propose -artifact calibrated-model.json \
  -candidate-id ad-001 -device mobile -placement feed -category grocery \
  -conversion-value-nano 1000000000 -max-bid-micro-cpm 1000000000 \
  -remaining-nano 1000000000 -floor-micro-cpm 0 -shading-bps 8500
```

The proposal uses Platt-calibrated pCTR and conditional pCVR, rounds both down
to basis points, computes impression-level conversion value, applies the
expected-value shading discount, then enforces the cap, floor and supplied
budget snapshot. It does not reserve funds, clear an auction, or authorize
production spending. All monetary values use the repository's synthetic
integer nano-currency and micro-CPM units; no currency conversion is performed.

### Train and evaluate LR on the canonical RTB dataset

The fully observed context fixture remains a CPU regression benchmark. For
auction-observed labels, generate a v2 paired report and replay-verify it:

```sh
go run ./cmd/rtb-sim -scenario-version rtb-sim/v2 -seed 42 -requests 10000 \
  -fixed-bid-micro-cpm 850000 -budget-nano 30000000000 > rtb.json
go run ./cmd/ad-predict -mode rtb-report -rtb-source rtb.json \
  -rtb-strategy fixed-v1 > rtb-lr.json
```

The RTB report has a separate version (`rtb-lr/v1`) and feature schema
(`rtb-context-and-floor/v1`), with weights ordered as intercept, mobile,
native, video and floor CPM (micro-CPM / 1,000,000). Desktop and banner
are reference categories. It shares the original LR optimizer and metrics
but is **not** a legacy context model artifact and cannot be used in the
existing score/propose modes. Source and scenario digests link the evaluation
to the canonical replay; one strategy is selected, never pooled.

Only the ordered 60% training split fits model weights and constant
comparators; validation and test each use the following 20% of requests.
CTR and joint conversion are measured on observed impressions only; conditional
CVR is measured on clicked impressions only. A lost auction has no label,
not a negative label. The report includes observed coverage, AUC, LogLoss,
Brier and ECE against constant train prevalence; one-class or empty samples
fail explicitly. Splits are by synthetic request order, not independent
holdout seeds or production event time. Selection bias remains; results are
synthetic offline diagnostics rather than estimates of counterfactual profit,
real traffic, or deployment readiness.

### Validation-only Platt calibration with independent RTB holdouts

```sh
go run ./cmd/ad-predict -mode rtb-benchmark -rtb-source rtb.json \
  -rtb-strategy fixed-v1 -holdout-seeds 43,44,45 > rtb-benchmark.json
```

The benchmark (`rtb-frozen-holdouts/v1`) verifies the same source report,
fits LR on observed labels in its train split, and fits Platt on the
validation split only. The source test partition enters neither fitting
nor evaluation. Both weights and calibration are frozen before generating
2–8 explicitly supplied independent seeds. Each seed uses the source's
configuration (except seed) and the same selected behavior strategy.
All its observed impressions/clicks are evaluated; its internal split
summaries are coverage records, not fitting partitions.

Per-seed raw, calibrated and train-prevalence comparisons include AUC,
LogLoss, Brier and ECE for CTR, conditional CVR and joint conversion.
Joint calibrated probability is the product of the two calibrated
conditional probabilities. Aggregates report equal-weight per-seed mean,
population standard deviation and min/max; they are not pooled estimates.
Duplicate/source seeds, replay mismatch, empty and one-class fitting or
evaluation observations fail explicitly. The model, calibration parameters,
sample counts, scenario/source digests and policy are recorded. This
benchmark is not a deployment artifact, and calibration is not guaranteed
to improve any particular metric. Synthetic observed-policy results do
not establish counterfactual performance, efficacy or production serving.

### Conservative calibration selection gate

```sh
go run ./cmd/ad-predict -mode rtb-calibration-gate -rtb-source rtb.json \
  -rtb-strategy fixed-v1 -selection-seeds 501,502 \
  -holdout-seeds 601,602,603 > rtb-calibration-gate.json
```

The gate (`rtb-calibration-gate/v1`) trains LR on source train and fits
Platt and weighted pool-adjacent-violators isotonic maps on source validation
only. Isotonic groups tied probabilities, uses upper-endpoint steps, extends
endpoint blocks, and clips to [1e-6, 1-1e-6] by contract. Source test rows
do not fit or select models.

Selection and final evaluation each require 2–8 distinct seeds; neither
may overlap the fitting seed or each other. All three candidates (identity,
Platt, isotonic) are compared on every selection scenario. Choose a single
calibration method for the CTR/CVR pair. A non-identity candidate must have
no worsening LogLoss, Brier or ECE on **any** selection seed or task,
including joint conversion, and strictly improve the equal-weight mean
LogLoss across seed/task pairs. Among eligible candidates, maximize that
improvement (ties prefer Platt). Otherwise retain identity. AUC is reported
but not a gate criterion.

Only the frozen selected method and identity are evaluated on independent
final scenarios; these results cannot change the choice. Both record
source/scenario digests, observed coverage, metrics and equal-weight
per-seed aggregates. This diagnostic is not an artifact or production
promotion grant. No repeated retuning on final seeds, no causal inference,
real-money or real-traffic evidence.
