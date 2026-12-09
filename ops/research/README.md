# Reproduce offline research evidence

This is a developer-facing evidence bundle for the existing synthetic Go
research commands, not a new bidding policy, serving mode or financial
authority. It requires a clean checkout, Go 1.23+, Git and Python 3.9+.
Run from the repository root:

```sh
python3 -B -m unittest discover -s ops/research -p 'test_*.py' -v
python3 -B ops/research/reproduce.py /tmp/adtech-research-$(date +%s)
```

Use a new directory outside the repository; its parent must exist. The
collector refuses an existing output directory and records a manifest only
after successful execution, JSON-object parsing, byte-identical replay and
a final clean-checkout/HEAD check. On failure, partial artifacts can remain;
without manifest.json they are incomplete. This is not cryptographically
authenticated provenance or protection against concurrent transient edits.

| File | Purpose |
| --- | --- |
| rtb.json | Fixed-seed synthetic paired RTB scenario |
| replay.json | Exact repeated execution, required to match |
| calibration-gate.json | Independent calibration selection and holdout diagnostics |
| budget-feedback.json | Frozen gated shadow-price and causal prefix-feedback experiment |
| manifest.json | Commit, Go version, command arguments, SHA-256 of each file |

The commands reuse the documented flags in
[the prediction CLI](../../cmd/ad-predict/README.md) and
[the simulator](../../algorithms/simulator/README.md). Read report coverage,
calibration violations, spend comparability and negative results before
interpreting conversion counts. A manifest is a collection-success marker,
not an algorithm promotion gate, a signature, or proof of commercial lift.
The collector's unit tests use a fake subprocess runner and validate
orchestration only; they do not establish that the Go experiments ran.

For the separate synthetic transaction lifecycle and PostgreSQL acceptance,
use [the product README](../../README.md) and its disposable Compose runbook.
Do not combine offline conversion metrics with production throughput or
claim external OpenRTB compatibility, real traffic or actual revenue.
