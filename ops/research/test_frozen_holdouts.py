"""Contract tests for the fixed, non-billable holdout collection."""
import copy
import unittest

from frozen_holdouts import HOLDOUT_SEEDS, validate_holdouts


def fixtures():
    bundle = {"artifact": {"model_sha256": "model", "calibration_sha256": "cal"},
              "gate": {"gate_sha256": "gate", "selected": "identity"}}
    specs = (
        ("market-price-up-late", 20000, 5000, 10000, False, 0),
        ("market-price-up-early", 20000, 0, 5000, False, 0),
        ("video-concentrated-late", 10000, 0, 0, True, 0),
        ("feedback-delay-100", 10000, 0, 0, False, 100),
        ("combined-late-price-and-delay", 20000, 5000, 10000, False, 100),
    )
    reports = []
    for seed in HOLDOUT_SEEDS:
        def result(spend, conversions):
            return {"summary": {"spend_nano": spend, "remaining_nano": 100-spend,
                                "conversions": conversions}}
        cases = []
        for name, multiplier, start, end, video, delay in specs:
            baseline = result(60, 2)
            candidate = result(99, 4)
            spec = {"name": name, "market_multiplier_bps": multiplier,
                    "market_shock_start": start, "market_shock_end_exclusive": end,
                    "video_last": video, "feedback_delay_requests": delay}
            cases.append({"spec": spec, "scenario_sha256": f"{seed}-{name}",
                          "fixed": baseline, "bounded": {"feedback": {"result": baseline}},
                          "censored_market": {"adaptive": {"result": candidate}},
                          "market_drift": {"adaptive": {"result": candidate}}})
            if delay:
                cases[-1]["delay_compensation"] = {"aligned": {"feedback": {"result": baseline}}}
        reports.append({"version": "rtb-frozen-budget-replay/v1", "non_billable": True,
                        "model_sha256": "model", "calibration_sha256": "cal", "gate_sha256": "gate",
                        "method": "identity", "config": {"budget_nano": 100, "requests": 10000},
                        "decision": {"training": {"seed": 42}, "validation": {"seed": 703},
                                     "evaluation": {"seed": seed, "scenario_sha256": str(seed)},
                                     "conditional_market_sha256": "market",
                                     "validation_candidates": [], "selected_cost_weight_bps": 480000,
                                     "selected_validation": {},
                                     "feedback": {"selected_gain": 64, "validation_candidates": [], "selected_validation": {}},
                                     "stability": {"selected_config": {"gain": 64, "update_interval_requests": 100, "max_step_bps": 50, "deficit_deadband_bps": 10}, "validation_candidates": [], "selected_validation": {}},
                                     "dual": {"selected_config": {}, "validation_candidates": [], "selected_validation": {}},
                                     "stress": {"version": "budget-stress/v1",
                                                "baseline_scenario_sha256": str(seed),
                                                "frozen_anchor_bps": 480000,
                                                "frozen_proportional_gain": 64,
                                                "frozen_bounded_config": {"gain": 64, "update_interval_requests": 100, "max_step_bps": 50, "deficit_deadband_bps": 10},
                                                "cases": cases}}})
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

    def test_rejects_changed_stress_specification(self):
        bundle, reports = fixtures()
        for index, field, value in (
            (0, "market_multiplier_bps", 15000),
            (0, "market_shock_start", 4999),
            (1, "market_shock_end_exclusive", 4999),
            (2, "video_last", False),
            (2, "video_last", 1),
            (3, "feedback_delay_requests", 0),
            (4, "feedback_delay_requests", 99),
            (0, "unexpected", True),
        ):
            with self.subTest(index=index, field=field, value=value):
                bad = copy.deepcopy(reports)
                bad[1]["decision"]["stress"]["cases"][index]["spec"][field] = value
                with self.assertRaises(ValueError):
                    validate_holdouts(bundle, bad)
        bad = copy.deepcopy(reports)
        del bad[1]["decision"]["stress"]["cases"][3]["spec"]["feedback_delay_requests"]
        with self.assertRaises(ValueError):
            validate_holdouts(bundle, bad)

    def test_rejects_missing_or_unexpected_delay_compensation(self):
        bundle, reports = fixtures()
        bad = copy.deepcopy(reports)
        del bad[1]["decision"]["stress"]["cases"][3]["delay_compensation"]
        with self.assertRaises(ValueError):
            validate_holdouts(bundle, bad)
        bad = copy.deepcopy(reports)
        cases = bad[1]["decision"]["stress"]["cases"]
        cases[0]["delay_compensation"] = cases[3]["delay_compensation"]
        with self.assertRaises(ValueError):
            validate_holdouts(bundle, bad)

    def test_delayed_cases_use_aligned_reference(self):
        bundle, reports = fixtures()
        case = reports[0]["decision"]["stress"]["cases"][3]
        case["delay_compensation"]["aligned"]["feedback"]["result"] = {
            "summary": {"spend_nano": 99, "remaining_nano": 1, "conversions": 3}}
        row = validate_holdouts(bundle, reports)["comparisons"][3]
        self.assertFalse(row["vs_bounded"]["comparable"])
        self.assertTrue(row["vs_frozen_reference"]["comparable"])
        self.assertEqual(row["vs_frozen_reference"]["conversion_delta"], 1)

    def test_rejects_mismatched_frozen_stress_header(self):
        bundle, reports = fixtures()
        for field, value in (
            ("version", "budget-stress/v2"),
            ("baseline_scenario_sha256", "other"),
            ("frozen_anchor_bps", 480001),
            ("frozen_anchor_bps", 480000.0),
            ("frozen_proportional_gain", 65),
            ("frozen_bounded_config", {"gain": 64, "update_interval_requests": 100, "max_step_bps": 51, "deficit_deadband_bps": 10}),
            ("frozen_bounded_config", {"gain": 64.0, "update_interval_requests": 100, "max_step_bps": 50, "deficit_deadband_bps": 10}),
        ):
            with self.subTest(field=field, value=value):
                bad = copy.deepcopy(reports)
                bad[1]["decision"]["stress"][field] = value
                with self.assertRaisesRegex(ValueError, "frozen stress header"):
                    validate_holdouts(bundle, bad)
        for field in ("version", "baseline_scenario_sha256", "frozen_anchor_bps",
                      "frozen_proportional_gain", "frozen_bounded_config"):
            with self.subTest(missing=field):
                bad = copy.deepcopy(reports)
                del bad[1]["decision"]["stress"][field]
                with self.assertRaisesRegex(ValueError, "frozen stress header"):
                    validate_holdouts(bundle, bad)
