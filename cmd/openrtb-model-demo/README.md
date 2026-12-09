# Synthetic model auction evidence CLI

Run explicit offline artifact export, then load it for inference and auction.
The fixed synthetic train seed is 42, calibration seed 101, 10,000 rows per
source; the existing fitting API uses its training prefix and distinct
calibration source. Export is not part of bid execution.

```sh
go run ./cmd/openrtb-model-demo export > model.json
go run ./cmd/openrtb-model-demo run -artifact model.json -sample
go run ./cmd/openrtb-model-demo run -artifact model.json -sample -fixed-bid-micro-cpm 3000000
go run ./cmd/openrtb-model-demo run -artifact model.json -sample -remaining-nano 0
```

Use the existing banner-only USD request profile; without -sample read
one bounded request from stdin. The trusted synthetic device defaults to
mobile. The model file is a bounded regular local file and must decode
as the canonical RTB artifact. Legacy or tampered artifacts are rejected;
fingerprints check consistency, not authenticity. No fallback to fixed
bidding on bad artifacts.

The versioned record contains the actual proposal captured inside the
model bidder, its model and calibration digests, typed features, calibrated
scores, policy inputs, reason, response status and decoded quote (null for
204), alongside the separately cleared auction result. A fixed competitor
may win even when the model has an eligible quote. Exactly one model DSP
is required for evidence. Missing evidence or a timed-out auction fails
closed without a report. No recomputation is used for evidence. The
request-local buffered recorder does not block late bidders or share
state between requests.

The real executable CI step exports, loads and replays the artifact,
compares byte-identical evidence in the fixed deterministic sample,
tests fixed winner, budget/floor no-bid, and rejects tampered, legacy and
invalid-feature inputs. Actual numeric results are available only after
execution. This is the Platt baseline, not a selected calibration gate,
production deployment, financial authorization or throughput benchmark.
The existing fixed-price openrtb-demo remains unchanged.

## Frozen selection gate mode (AD-ML-004b)

```sh
go run ./cmd/openrtb-model-demo export-frozen > bundle.json
go run ./cmd/openrtb-model-demo run-frozen -artifact bundle.json -sample
go run ./cmd/openrtb-model-demo run-frozen -artifact bundle.json -sample -fixed-bid-micro-cpm 3000000
```

The explicit frozen export uses the same bounded synthetic training and
calibration seeds as the base export, plus independent selection seeds
701 and 702. It reuses the existing offline conservative selection gate.
The bundle is loaded and validated before fixture admission, and the
immutable scorer is snapshotted into the model DSP. No selection, fitting
or artifact fingerprint recomputation occurs during a frozen bid.

The existing proposal/response codec and evidence recorder are reused.
Frozen proposals add `gate_sha256` and `calibration_method`; base Platt
proposals omit both. The calibration SHA256 identifies the underlying
artifact's Platt calibration, not necessarily the method selected by the
gate. The gate digest binds the selected method and its maps. Raw and
selected probabilities are recorded, with calibrated=false for identity.
Bid policy consumes the exact conservative basis points emitted by the
scorer. No independent decision recomputation for evidence.

The run and run-frozen modes reject each other's artifact formats; neither
falls back on invalid inputs. All existing fixed and Platt CLI semantics
remain unchanged. This is synthetic, non-billable evidence, not activation
authorization. The actual selected method, results and performance are
not claimed until tests run; paired frozen scorer performance is a later
separate experiment.
