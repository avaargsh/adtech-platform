import hashlib
import json
from pathlib import Path
import tempfile
import unittest

from frozen_holdouts import HOLDOUT_SEEDS, validate_holdouts
from market_trace import report
from test_frozen_holdouts import fixtures
from verify_market_evidence import verify

COMMIT = "a" * 40


def encoded(value):
    return (json.dumps(value, sort_keys=True, indent=2) + "\n").encode()


def digest(data):
    return hashlib.sha256(data).hexdigest()


class MarketEvidenceTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.evidence = Path(tmp.name) / "evidence"
        self.diagnostics = Path(tmp.name) / "diagnostics"
        self.evidence.mkdir()
        self.diagnostics.mkdir()
        bundle, reports = fixtures()
        payloads = {"rtb.json": {}, "replay.json": {}, "calibration-gate.json": {},
                    "budget-feedback.json": {}, "frozen-bundle.json": bundle}
        self.sources = [f"frozen-stress-{s}.json" for s in HOLDOUT_SEEDS]
        for seed, raw, name in zip(HOLDOUT_SEEDS, reports, self.sources):
            for case in raw["decision"]["stress"]["cases"]:
                case["censored_market"]["config"] = {
                    "window_requests": 10000, "update_interval_requests": 250,
                    "observation_delay_requests": case["spec"]["feedback_delay_requests"],
                    "min_eligible_bids": 1, "scale_grid_bps": [10000, 20000]}
                case["censored_market"]["trace"] = None
            payloads[name] = raw
            (self.diagnostics / f"market-trace-{seed}.json").write_bytes(encoded(report(raw)))
        payloads["frozen-holdouts.json"] = validate_holdouts(bundle, reports)
        self.manifest = {"schema": "offline-research-evidence/v1", "commit": COMMIT,
                         "scope": "synthetic-offline-only", "go_version": "go version fixture",
                         "artifacts": []}
        for name, obj in payloads.items():
            data = encoded(obj)
            (self.evidence / name).write_bytes(data)
            entry = {"file": name, "sha256": digest(data)}
            if name == "frozen-holdouts.json":
                entry["derived_from"] = ["frozen-bundle.json"] + self.sources
            self.manifest["artifacts"].append(entry)
        self.write_manifest()

    def write_manifest(self):
        data = encoded(self.manifest)
        (self.evidence / "manifest.json").write_bytes(data)
        self.expected = digest(data)

    def check(self):
        return verify(self.evidence, self.diagnostics, COMMIT, self.expected)

    def test_complete_bundle(self):
        result = self.check()
        self.assertEqual(result["commit"], COMMIT)
        self.assertEqual(result["payload_count"], 9)
        self.assertEqual(result["scenario_count"], 15)
        self.assertEqual(len(result["diagnostics"]), 3)
        self.assertTrue(result["non_billable"])
        self.assertEqual(result["scope"], "synthetic-offline-only")

    def test_expected_identity_is_required(self):
        for commit, sha in (("b"*40, self.expected), (COMMIT, "0"*64)):
            with self.subTest(commit=commit, sha=sha), self.assertRaises(ValueError):
                verify(self.evidence, self.diagnostics, commit, sha)

    def test_tampered_payload(self):
        (self.evidence / "rtb.json").write_bytes(b"{}")
        with self.assertRaisesRegex(ValueError, "digest"):
            self.check()

    def test_duplicate_or_unexpected_manifest_entry(self):
        original = list(self.manifest["artifacts"])
        for entries in (original + [original[0]], original[:-1],
                        original[:-1] + [{"file": "../escape.json", "sha256": "0"*64}]):
            self.manifest["artifacts"] = entries
            self.write_manifest()
            with self.assertRaises(ValueError):
                self.check()

    def test_swapped_diagnostics(self):
        a = self.diagnostics / "market-trace-811.json"
        b = self.diagnostics / "market-trace-812.json"
        a.write_bytes(b.read_bytes())
        with self.assertRaisesRegex(ValueError, "diagnostic"):
            self.check()

    def test_rehashed_false_summary_is_not_valid(self):
        name = "frozen-holdouts.json"
        path = self.evidence / name
        summary = json.loads(path.read_bytes())
        summary["comparisons"][0]["censored"]["conversions"] += 1
        data = encoded(summary)
        path.write_bytes(data)
        next(e for e in self.manifest["artifacts"] if e["file"] == name)["sha256"] = digest(data)
        self.write_manifest()
        with self.assertRaisesRegex(ValueError, "summary"):
            self.check()

    def test_rejects_unlisted_evidence_directory_entries(self):
        for kind in ("file", "directory", "symlink"):
            with self.subTest(kind=kind):
                extra = self.evidence / "unlisted"
                if kind == "file":
                    extra.write_text("{}")
                elif kind == "directory":
                    extra.mkdir()
                else:
                    extra.symlink_to("rtb.json")
                try:
                    with self.assertRaisesRegex(ValueError, "unexpected or missing evidence files"):
                        self.check()
                finally:
                    if kind == "directory":
                        extra.rmdir()
                    else:
                        extra.unlink()
        self.assertEqual(self.check()["payload_count"], 9)
