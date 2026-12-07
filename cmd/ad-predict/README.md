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
