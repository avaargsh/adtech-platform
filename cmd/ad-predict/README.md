# Offline CPU prediction CLI

```sh
go run ./cmd/ad-predict
go run ./cmd/ad-predict -mode artifact > model.json
go run ./cmd/ad-predict -mode score -artifact model.json -device mobile -placement feed -category grocery
go run ./cmd/ad-predict -mode benchmark -holdout-seeds 44,45,46 > benchmark.json
```

Benchmark mode trains LR once, fits Platt calibration on the validation split once, freezes both, and evaluates independent synthetic test streams. It reports per-seed raw/calibrated AUC, LogLoss, Brier and ECE plus mean, population standard deviation, minimum and maximum across holdouts. Default holdouts are 44,45,46. Seeds must be distinct from training/validation and each other. No best-seed selection or refitting occurs. Results are synthetic CPU experiments, not real traffic estimates or production bidding evidence.

Artifact mode emits canonical model JSON. Score mode reads a bounded artifact and scores pre-impression context. Structural validation is not authenticity verification. No production serving, auction, authorization or billing changes.
