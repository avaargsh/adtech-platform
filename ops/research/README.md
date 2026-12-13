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
| frozen-bundle.json | One frozen response model and calibration gate |
| frozen-stress-{811,812,813}.json | Raw five-scenario stress evidence for each fixed holdout seed |
| frozen-holdouts.json | Derived 15 paired comparisons, model/policy identity and per-strategy budget utilization |
| manifest.json | Commit, Go version, command arguments or derived inputs, SHA-256 of each file |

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

## Frozen pacing holdouts

Freeze training 42, calibration 101, calibration selection 701/702 and policy selection
703; evaluate 811/812/813 without changing policy parameters or selecting on outcomes.
Seed 801 is prior exploratory evidence and is not part of this suite. The collector
checks artifact identities, repeated policy selection, distinct scenarios, exact case
coverage and budget conservation. It reports censored-market comparisons against
raw bounded, delay-aligned (when present), and full-information references separately.
The existing simulator's 1% spend-comparability rule is mirrored in the derived
summary; unmatched spend has a null conversion delta. These are synthetic research
holdouts, not external data or an independently approved release policy. Do not tune
on these results and then reuse these seeds as an untouched test set. No promotion
verdict is emitted; the existing release gate is unchanged.

## Market trace diagnostics

After a successful collection, run the read-only diagnostic against each raw
frozen stress report, writing outputs separately from the original evidence
bundle (do not change its manifest). For example, with `EVIDENCE` pointing to
the completed collector directory and `DIAGNOSTICS` to a new directory:

```sh
mkdir "$DIAGNOSTICS"
for seed in 811 812 813; do
  python3 -B ops/research/market_trace.py "$EVIDENCE/frozen-stress-${seed}.json" > "$DIAGNOSTICS/market-trace-${seed}.json" || exit 1
done
```

Hosted CI runs the same CLI on the three freshly collected Go stress reports
and uploads a separate `offline-market-trace-diagnostics` artifact only after
successful execution. Use the original `offline-research-evidence` artifact
from the same workflow run for source hashes and commit attribution. First
exact target hit and final uninterrupted matching suffix are distinct; neither
proves future convergence, a causal conversion effect, or model eligibility.
These reports are synthetic diagnostics only, not a release verdict.
