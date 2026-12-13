"""Collect reproducible offline RTB evidence; never contact the serving stack."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess

from frozen_holdouts import HOLDOUT_SEEDS, POLICY_SEED, validate_holdouts

BASE = ("go", "run", "./cmd/rtb-sim", "-scenario-version", "rtb-sim/v2",
        "-seed", "42", "-requests", "10000")
REPLAY = BASE + ("-fixed-bid-micro-cpm", "850000", "-budget-nano", "30000000000")
GATE = ("go", "run", "./cmd/ad-predict", "-mode", "rtb-calibration-gate",
        "-rtb-source", "{source}", "-rtb-strategy", "fixed-v1",
        "-selection-seeds", "501,502", "-holdout-seeds", "601,602,603")
BUDGET = BASE + ("-budget-nano", "3000000000", "-market-validation-seed", "101",
                 "-market-eval-seed", "804", "-budget-weighted",
                 "-calibration-selection-seeds", "701,702",
                 "-budget-policy-validation-seed", "703")


def execute(command, root):
    return subprocess.check_output(command, cwd=root)


def collect(root, output, runner=execute):
    root, output = Path(root).resolve(), Path(output).resolve()
    if output.is_relative_to(root):
        raise ValueError("output must be outside the repository")
    if runner(("git", "status", "--porcelain"), root).strip():
        raise ValueError("require a clean checkout for commit attribution")
    commit = runner(("git", "rev-parse", "HEAD"), root).decode().strip()
    go_version = runner(("go", "version"), root).decode().strip()
    output.mkdir(exist_ok=False)
    manifest = {"schema": "offline-research-evidence/v1", "commit": commit,
                "go_version": go_version, "scope": "synthetic-offline-only",
                "artifacts": []}
    jobs = (("rtb.json", REPLAY), ("replay.json", REPLAY),
            ("calibration-gate.json", tuple(str(output / "rtb.json") if x == "{source}" else x for x in GATE)),
            ("budget-feedback.json", BUDGET),
            ("frozen-bundle.json", ("go", "run", "./cmd/openrtb-model-demo", "export-frozen"))) + tuple(
                (f"frozen-stress-{seed}.json", ("go", "run", "./cmd/openrtb-model-demo", "budget-frozen",
                 "-artifact", str(output / "frozen-bundle.json"), "-stress", "-policy-seed", str(POLICY_SEED),
                 "-evaluation-seed", str(seed))) for seed in HOLDOUT_SEEDS)
    for name, command in jobs:
        data = runner(command, root)
        if not isinstance(json.loads(data), dict):
            raise ValueError(f"{name}: expected a JSON object")
        (output / name).write_bytes(data)
        manifest["artifacts"].append({"file": name, "command": list(command),
                                      "sha256": hashlib.sha256(data).hexdigest()})
        if name == "replay.json" and data != (output / "rtb.json").read_bytes():
            raise ValueError("RTB replay is not byte-identical")
    bundle = json.loads((output / "frozen-bundle.json").read_bytes())
    sources = [f"frozen-stress-{seed}.json" for seed in HOLDOUT_SEEDS]
    reports = [json.loads((output / name).read_bytes()) for name in sources]
    summary = validate_holdouts(bundle, reports)
    data = (json.dumps(summary, sort_keys=True, indent=2) + "\n").encode("utf-8")
    (output / "frozen-holdouts.json").write_bytes(data)
    manifest["artifacts"].append({"file": "frozen-holdouts.json",
                                  "derived_from": ["frozen-bundle.json"] + sources,
                                  "sha256": hashlib.sha256(data).hexdigest()})
    if runner(("git", "rev-parse", "HEAD"), root).decode().strip() != commit or runner(("git", "status", "--porcelain"), root).strip():
        raise ValueError("checkout changed during collection")
    temporary = output / "manifest.json.tmp"
    temporary.write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    temporary.replace(output / "manifest.json")
    return manifest


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="new directory outside the checkout")
    args = parser.parse_args()
    collect(Path(__file__).resolve().parents[2], args.output)
