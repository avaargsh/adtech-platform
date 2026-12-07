# Observable synthetic response benchmark (ad-context/v1)

A separate fully observed impression fixture for supervised-model plumbing.
Unlike rtb-dataset/v1, there is no auction selection, real delivery, or spend.
Only device, placement and category are model features; ID, split, seed,
summary counts and labels are not features. Oracle probabilities are not
exported. Click is observed on every row; conditional conversion is null
when no click occurred. Conversion is the joint impression-level outcome.

Default seeds 42/43/44 generate 6000/2000/2000 rows in train/validation/test.
Each split uses a separate deterministic PCG stream. Seeds must differ and
each split must contain 1000–10000 rows and both classes for CTR and
conditional CVR. These are separate synthetic draws, not a temporal holdout
or evidence of independence in real advertising traffic. Do not reuse
holdout seeds for model selection.

The response mechanism is deliberately strong and simplified. The observed
signal is engineered to exercise training and evaluation, not to estimate
real advertising rates or model quality. Keep this fixture separate from
auction-observed data; do not combine labels across these source contracts.

Go 1.23+:
```sh
go test -count=1 ./algorithms/contextdata
```

Call Generate(DefaultConfig()) from Go and serialize the returned Dataset.
A separate export CLI and baseline training evaluator are follow-up work.

Before consuming an imported typed dataset, call `Validate(ds)`. It checks
version, ordered split/seed/cardinality, canonical row identity, categorical
vocabulary, nullable conditional-label consistency, recomputed counts and
positive/negative coverage in each split. This is structural validation,
not authentication of dataset provenance or a guarantee of model quality.
