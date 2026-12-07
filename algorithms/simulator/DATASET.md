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

Feature allowlist: floor_micro_cpm only. Request ID and split are metadata.
All labels and report metadata are excluded from model features. The oracle
pCTR/pCVR, competing bids, future outcomes and budget decisions are not
exported as features. The simulator independently samples the oracle
probabilities and floor, so this dataset does not establish learnable
predictive signal. It is a label plumbing and schema validation fixture only.

Next gate: a versioned observable context generator with a controlled
feature/response relationship, multiple seeds, positive-label coverage
checks and independent holdout; then a baseline predictive model. No actual
ad traffic, unbiased counterfactual inference or production billing is claimed.
