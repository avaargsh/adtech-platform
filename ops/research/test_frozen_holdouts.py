"""Contract tests for the fixed, non-billable holdout collection."""
import copy
import unittest

from frozen_holdouts import HOLDOUT_SEEDS, validate_holdouts


def fixtures():
    bundle = {"artifact": {"model_sha256": "model", "calibration_sha256": "cal"},
              "gate": {"gate_sha256": "gate", "selected": "identity"}}
    names = ("market-price-up-late", "market-price-up-early", "video-concentrated-late",
             "feedback-delay-100", "combined-late-price-and-delay")
    reports = []
    for seed in HOLDOUT_SEEDS:
        def result(spend, conversions):
            return {"summary": {"spend_nano": spend, "remaining_nano": 100-spend,
                                "conversions": conversions}}
        cases = []
        for name in names:
            baseline = result(60, 2)
            candidate = result(99, 4)
            cases.append({"spec": {"name": name}, "scenario_sha256": f"{seed}-{name}",
                          "fixed": baseline, "bounded": {"feedback": {"result": baseline}},
                          "censored_market": {"adaptive": {"result": candidate}},
                          "market_drift": {"adaptive": {"result": candidate}}})
        reports.append({"version": "rtb-frozen-budget-replay/v1", "non_billable": True,
                        "model_sha256": "model", "calibration_sha256": "cal", "gate_sha256": "gate",
                        "method": "identity", "config": {"budget_nano": 100},
                        "decision": {"training": {"seed": 42}, "validation": {"seed": 703},
                                     "evaluation": {"seed": seed, "scenario_sha256": str(seed)},
                                     "conditional_market_sha256": "market",
                                     "validation_candidates": [], "selected_cost_weight_bps": 480000,
                                     "selected_validation": {},
                                     "feedback": {"selected_gain": 64, "validation_candidates": [], "selected_validation": {}},
                                     "stability": {"selected_config": {}, "validation_candidates": [], "selected_validation": {}},
                                     "dual": {"selected_config": {}, "validation_candidates": [], "selected_validation": {}},
                                     "stress": {"cases": cases}}})
    return bundle, reports


class FrozenHoldoutTests(unittest.TestCase):
    def test_reports_all_fifteen_without_claiming_unmatched_uplift(self):
        bundle, reports = fixtures()
        summary = validate_holdouts(bundle, reports)
        self.assertEqual(len(summary["comparisons"]), 15)
        self.assertTrue(summary["non_billable"])
        for row in summary["comparisons"]:
            self.assertFalse(row["vs_bounded"]["comparable"])
            self.assertIsNone(row["vs_bounded"]["conversion_delta"])

    def test_rejects_missing_or_repeated_holdout(self):
        bundle, reports = fixtures()
        for bad in (reports[:-1], [reports[0], reports[0], reports[2]]):
            with self.assertRaises(ValueError):
                validate_holdouts(bundle, bad)

    def test_rejects_changed_policy_and_artifact(self):
        bundle, reports = fixtures()
        for field, value in (("selected_cost_weight_bps", 10), ("conditional_market_sha256", "changed")):
            bad = copy.deepcopy(reports)
            bad[1]["decision"][field] = value
            with self.assertRaises(ValueError):
                validate_holdouts(bundle, bad)
        reports[1]["model_sha256"] = "other"
        with self.assertRaises(ValueError):
            validate_holdouts(bundle, reports)

    def test_rejects_missing_case_and_overspend(self):
        bundle, reports = fixtures()
        bad = copy.deepcopy(reports)
        bad[0]["decision"]["stress"]["cases"].pop()
        with self.assertRaises(ValueError):
            validate_holdouts(bundle, bad)
        reports[0]["decision"]["stress"]["cases"][0]["censored_market"]["adaptive"]["result"]["summary"]["spend_nano"] = 101
        with self.assertRaises(ValueError):
            validate_holdouts(bundle, reports)

    def test_matched_spend_preserves_signed_delta(self):
        bundle, reports = fixtures()
        c = reports[0]["decision"]["stress"]["cases"][0]
        c["censored_market"]["adaptive"]["result"]["summary"] = {"spend_nano": 60, "remaining_nano": 40, "conversions": 1}
        row = validate_holdouts(bundle, reports)["comparisons"][0]
        self.assertTrue(row["vs_bounded"]["comparable"])
        self.assertEqual(row["vs_bounded"]["conversion_delta"], -1)
