"""Fixed synthetic holdout reporting; never selects or promotes a policy."""

import json

HOLDOUT_SEEDS = (811, 812, 813)
POLICY_SEED = 703
def stress_specs(requests):
    # Mirror simulator.budgetStressSpecs, not just its display names.
    if type(requests) is not int or not 5 <= requests <= 10000:
        raise ValueError("invalid request count")
    fields = ("name", "market_multiplier_bps", "market_shock_start",
              "market_shock_end_exclusive", "video_last", "feedback_delay_requests")
    return tuple(dict(zip(fields, spec)) for spec in (
        ("market-price-up-late", 20000, requests // 2, requests, False, 0),
        ("market-price-up-early", 20000, 0, requests // 2, False, 0),
        ("video-concentrated-late", 10000, 0, 0, True, 0),
        ("feedback-delay-100", 10000, 0, 0, False, 100),
        ("combined-late-price-and-delay", 20000, requests // 2, requests, False, 100),
    ))


def summary(result, budget):
    s = result["summary"]
    spend, remaining, conversions = (s[k] for k in ("spend_nano", "remaining_nano", "conversions"))
    if any(type(v) is not int or v < 0 for v in (spend, remaining, conversions)):
        raise ValueError("invalid summary")
    if spend + remaining != budget:
        raise ValueError("budget conservation")
    return {"spend_nano": spend, "conversions": conversions,
            "utilization_bps": spend * 10000 // budget}


def comparison(reference, candidate):
    # Mirror simulator.compareSpendAgainst, including the nonzero-spend rule.
    a, b = reference["spend_nano"], candidate["spend_nano"]
    tolerance = max(a, b) // 100
    comparable = min(a, b) > 0 and abs(b-a) <= tolerance
    return {"comparable": comparable, "spend_delta_nano": b-a,
            "tolerance_nano": tolerance,
            "conversion_delta": candidate["conversions"] - reference["conversions"] if comparable else None}


def policy(decision):
    fields = ("conditional_market_sha256", "validation_candidates",
              "selected_cost_weight_bps", "selected_validation")
    out = {k: decision[k] for k in fields}
    for name, key in (("feedback", "selected_gain"), ("stability", "selected_config"),
                      ("dual", "selected_config")):
        out[name] = {k: decision[name][k] for k in (key, "validation_candidates", "selected_validation")}
    return out


def validate_holdouts(bundle, reports):
    if len(reports) != len(HOLDOUT_SEEDS):
        raise ValueError("incomplete holdout suite")
    identity = {"model_sha256": bundle["artifact"]["model_sha256"],
                "calibration_sha256": bundle["artifact"]["calibration_sha256"],
                "gate_sha256": bundle["gate"]["gate_sha256"],
                "method": bundle["gate"]["selected"]}
    first_policy = policy(reports[0]["decision"])
    config = reports[0]["config"]
    budget = config["budget_nano"]
    if type(budget) is not int or budget <= 0:
        raise ValueError("invalid budget")
    specs = stress_specs(config.get("requests"))
    scenarios, stress_scenarios, rows = set(), set(), []
    for seed, report in zip(HOLDOUT_SEEDS, reports):
        if report["version"] != "rtb-frozen-budget-replay/v1" or report["non_billable"] is not True:
            raise ValueError("wrong replay scope")
        if any(report[k] != v for k, v in identity.items()) or report["config"] != config:
            raise ValueError("artifact or configuration changed")
        d = report["decision"]
        if d["training"]["seed"] != 42 or d["validation"]["seed"] != POLICY_SEED or d["evaluation"]["seed"] != seed:
            raise ValueError("incorrect holdout seed")
        scenario = d["evaluation"]["scenario_sha256"]
        if not scenario or scenario in scenarios or policy(d) != first_policy:
            raise ValueError("duplicate scenario or changed policy")
        scenarios.add(scenario)
        stress = d["stress"]
        expected_header = {"version": "budget-stress/v1",
                           "baseline_scenario_sha256": scenario,
                           "frozen_anchor_bps": first_policy["selected_cost_weight_bps"],
                           "frozen_proportional_gain": first_policy["feedback"]["selected_gain"],
                           "frozen_bounded_config": first_policy["stability"]["selected_config"]}
        # Compare JSON representations to distinguish numbers from booleans
        # and floats, even within the nested controller configuration.
        actual_header = {k: stress.get(k) for k in expected_header}
        if json.dumps(actual_header, sort_keys=True) != json.dumps(expected_header, sort_keys=True):
            raise ValueError("mismatched frozen stress header")
        cases = stress["cases"]
        if len(cases) != len(specs):
            raise ValueError("missing or duplicate stress case")
        for case, expected in zip(cases, specs):
            actual = case.get("spec")
            if (not isinstance(actual, dict) or actual.keys() != expected.keys()
                    or any(type(actual[k]) is not type(v) or actual[k] != v
                           for k, v in expected.items())):
                raise ValueError("unexpected stress specification")
            delayed = expected["feedback_delay_requests"] > 0
            if delayed != ("delay_compensation" in case) or (
                    delayed and not isinstance(case["delay_compensation"], dict)):
                raise ValueError("unexpected delay compensation")
            digest = case["scenario_sha256"]
            # Different stress specifications may intentionally share identical
            # fixtures (e.g. delay changes observations only). Do not reject that.
            key = (case["spec"]["name"], digest)
            if not digest or key in stress_scenarios:
                raise ValueError("duplicate stress fixture across seeds")
            stress_scenarios.add(key)
            fixed = summary(case["fixed"], budget)
            bounded = summary(case["bounded"]["feedback"]["result"], budget)
            censored = summary(case["censored_market"]["adaptive"]["result"], budget)
            full = summary(case["market_drift"]["adaptive"]["result"], budget)
            aligned = None
            if delayed:
                aligned = summary(case["delay_compensation"]["aligned"]["feedback"]["result"], budget)
            reference = aligned if aligned is not None else bounded
            rows.append({"evaluation_seed": seed, "scenario": case["spec"]["name"],
                         "scenario_sha256": digest, "fixed": fixed, "bounded": bounded,
                         "censored": censored, "full_information": full, "delay_aligned": aligned,
                         "vs_bounded": comparison(bounded, censored),
                         "vs_frozen_reference": comparison(reference, censored),
                         "vs_full_information": comparison(full, censored)})
    return {"schema": "frozen-pacing-holdouts/v1", "non_billable": True,
            "scope": "synthetic-offline-only", "policy_seed": POLICY_SEED,
            "holdout_seeds": list(HOLDOUT_SEEDS), "identity": identity,
            "comparisons": rows}
