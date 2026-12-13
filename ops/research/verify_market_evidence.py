"""Verify collected synthetic market evidence offline; never authorize release."""
import argparse
import hashlib
import json
from pathlib import Path
import re

from frozen_holdouts import HOLDOUT_SEEDS, validate_holdouts
from market_trace import report

MAX_FILE_BYTES = 32 * 1024 * 1024
SOURCES = tuple(f"frozen-stress-{seed}.json" for seed in HOLDOUT_SEEDS)
PAYLOADS = {"rtb.json", "replay.json", "calibration-gate.json", "budget-feedback.json",
            "frozen-bundle.json", "frozen-holdouts.json", *SOURCES}


def read(directory, name):
    path = directory / name
    if path.is_symlink() or not path.is_file():
        raise ValueError(f"missing or unsupported evidence file: {name}")
    with path.open("rb") as stream:
        data = stream.read(MAX_FILE_BYTES + 1)
    if len(data) > MAX_FILE_BYTES:
        raise ValueError(f"evidence file exceeds bound: {name}")
    return data


def digest(data):
    return hashlib.sha256(data).hexdigest()


def encoded(value):
    return (json.dumps(value, sort_keys=True, indent=2) + "\n").encode()


def object_json(data):
    def unique(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError("duplicate JSON key")
            result[key] = value
        return result
    def invalid_constant(value):
        raise ValueError(f"invalid JSON constant: {value}")
    obj = json.loads(data, object_pairs_hook=unique, parse_constant=invalid_constant)
    if not isinstance(obj, dict):
        raise ValueError("expected JSON object")
    return obj


def verify(evidence, diagnostics, expected_commit, expected_manifest_sha256):
    evidence, diagnostics = Path(evidence), Path(diagnostics)
    if not re.fullmatch(r"[0-9a-f]{40}", expected_commit):
        raise ValueError("invalid expected commit")
    if not re.fullmatch(r"[0-9a-f]{64}", expected_manifest_sha256):
        raise ValueError("invalid expected manifest digest")
    if {p.name for p in evidence.iterdir()} != PAYLOADS | {"manifest.json"}:
        raise ValueError("unexpected or missing evidence files")
    raw_manifest = read(evidence, "manifest.json")
    if digest(raw_manifest) != expected_manifest_sha256:
        raise ValueError("manifest digest mismatch")
    manifest = object_json(raw_manifest)
    if (manifest.get("schema") != "offline-research-evidence/v1"
            or manifest.get("scope") != "synthetic-offline-only"
            or manifest.get("commit") != expected_commit):
        raise ValueError("manifest scope or commit mismatch")
    entries = manifest.get("artifacts")
    if not isinstance(entries, list) or len(entries) != len(PAYLOADS):
        raise ValueError("incomplete manifest")
    hashes, raw = {}, {}
    for entry in entries:
        if not isinstance(entry, dict):
            raise ValueError("invalid manifest entry")
        name = entry.get("file")
        if not isinstance(name, str) or name not in PAYLOADS or name in hashes:
            raise ValueError("unexpected or duplicate manifest payload")
        sha = entry.get("sha256")
        if not isinstance(sha, str) or not re.fullmatch(r"[0-9a-f]{64}", sha):
            raise ValueError("invalid payload digest")
        if name == "frozen-holdouts.json" and entry.get("derived_from") != ["frozen-bundle.json", *SOURCES]:
            raise ValueError("unexpected summary sources")
        data = read(evidence, name)
        if digest(data) != sha:
            raise ValueError(f"payload digest mismatch: {name}")
        hashes[name], raw[name] = sha, data
    if hashes.keys() != PAYLOADS:
        raise ValueError("incomplete payload coverage")
    if raw["rtb.json"] != raw["replay.json"]:
        raise ValueError("RTB replay mismatch")
    bundle = object_json(raw["frozen-bundle.json"])
    reports = [object_json(raw[name]) for name in SOURCES]
    summary = validate_holdouts(bundle, reports)
    if raw["frozen-holdouts.json"] != encoded(summary):
        raise ValueError("holdout summary differs from recomputation")
    expected_names = {f"market-trace-{s}.json" for s in HOLDOUT_SEEDS}
    if {p.name for p in diagnostics.iterdir()} != expected_names:
        raise ValueError("unexpected or missing diagnostic files")
    records = []
    for seed, name, source in zip(HOLDOUT_SEEDS, SOURCES, reports):
        filename = f"market-trace-{seed}.json"
        output = read(diagnostics, filename)
        if output != encoded(report(source)):
            raise ValueError(f"diagnostic differs from recomputation: {filename}")
        records.append({"evaluation_seed": seed, "source": name, "source_sha256": hashes[name],
                        "file": filename, "sha256": digest(output)})
    return {"schema": "offline-market-evidence-verification/v1", "non_billable": True,
            "scope": "synthetic-offline-only", "commit": expected_commit,
            "manifest_sha256": expected_manifest_sha256, "payload_count": len(hashes),
            "scenario_count": len(summary["comparisons"]), "diagnostics": records}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("evidence", type=Path)
    parser.add_argument("diagnostics", type=Path)
    parser.add_argument("--expected-commit", required=True)
    parser.add_argument("--expected-manifest-sha256", required=True)
    args = parser.parse_args()
    try:
        result = verify(args.evidence, args.diagnostics, args.expected_commit,
                        args.expected_manifest_sha256)
    except (OSError, ValueError, KeyError, TypeError) as exc:
        parser.exit(1, f"verification failed: {exc}\n")
    print(json.dumps(result, sort_keys=True, indent=2))
