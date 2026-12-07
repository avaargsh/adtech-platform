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
