# Frozen synthetic RTB calibration bundle (AD-ML-004a)

This is the first delivery slice of issue #170. It does not activate the
selection gate in the existing model-backed DSP or alter the Platt-only CLI.

- FitFrozenRTBBundle uses the existing response artifact fit and decision
  gate selection; 2–8 distinct selection seeds disjoint from training and
  calibration. No final evaluation seed or market experiment is accepted.
- The versioned canonical JSON bundles the response artifact and its frozen
  decision gate, including model, calibration and gate SHA256 identities.
  Each source is bounded to 20,000 rows; serialized bundles to 1 MiB.
- DecodeFrozenRTBBundle rejects incompatible, tampered, duplicate or
  noncanonical JSON, duplicate selection source digests and inconsistent
  gate choices, including choices with recomputed gate fingerprints.
- NewFrozenRTBScorer checks the bundle at construction, privately copies
  calibration maps and exposes typed prebid scoring with the chosen method,
  raw and selected probabilities, joint probability and conservative BPS.
  The scorer is immutable after construction; no fitting, selection or
  fingerprint recomputation in Score.
- Existing gate selection and gateProbability are reused. The selected
  identity method is distinguished from Platt and isotonic. The tests compare
  the exact quantized scores with the existing offline gate scorer.

Fingerprints detect internal inconsistency but are not signatures or
authorization. The source evidence is synthetic. Subsequent delivery
must bind actual selected scorer output to the existing bid policy and
decision evidence, add explicit bundle export/load to the synthetic CLI,
and exercise it in process-level CI. No live network, financial authority,
database or production deployment change is made by this slice.
