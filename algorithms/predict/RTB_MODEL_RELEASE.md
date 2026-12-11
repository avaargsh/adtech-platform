# Offline frozen model release evidence

AD-ML-006a, proposed policy `rtb-stability-review/v1`.

The release compiler accepts a frozen bundle, a complete budget stress
report, and an independently supplied policy configuration with independent
policy and evaluation seeds. It reproduces the report using the existing
frozen scorer and simulator. It verifies the entire canonical report, not
just summary fields. The exact bundle and report bytes are bound to the
manifest by SHA-256. Restore requires the expected manifest identity and
policy from outside the artifact, recompiles the report, and checks the
exact canonical manifest bytes.

This is an offline research gate. Its explicit proposed policy assesses
the bounded stability controller, not the dual controller or a different
candidate policy. Ordinary evaluation must satisfy the existing stability
assessment and matched-spend nonnegative conversion comparison against
proportional feedback. Every one of the five stress cases must have a
matched-spend comparison against static weighted pacing and a nonnegative
conversion delta. Missing or incomparable comparisons are HOLD. All six
checks must pass for ELIGIBLE_FOR_REVIEW; neither status activates a model.

No response retraining or calibration reselection occurs. Existing policy
tuning is replayed deterministically before held-out evaluation. Exact
byte binding does not authenticate the model author or establish approval.
The policy version is proposed for review; no business acceptance
threshold, production rollout, registry mutation, worker ACK or serving
authorization is inferred. The accepted #175 stress data is expected to
produce HOLD under this policy. CLI and runtime preparation/activation
integration are subsequent separate steps. Existing financial authority
and publication contracts remain untouched.
