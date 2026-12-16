"""Optional screenshots of asserted synthetic browser observations."""
import hashlib
import json
import os
from pathlib import Path
import subprocess

STATES = ("initial", "reserved", "consumed", "released", "unavailable", "recovered", "config-unavailable", "config-recovered")
CAMPAIGN_STATES = ("campaign-active", "campaign-diverged", "campaign-historical", "campaign-unavailable", "campaign-recovered")
ALL_STATES = STATES + CAMPAIGN_STATES


def capture(page, state, selector=None):
    destination = os.environ.get("ADTECH_SCREENSHOT_DIR")
    if not destination:
        return
    if state not in ALL_STATES:
        raise ValueError("unknown browser observation")
    root = Path(destination)
    root.mkdir(parents=True, exist_ok=True)
    path = root / (state + ".png")
    if path.exists():
        raise ValueError("duplicate browser observation")
    if selector is None:
        page.screenshot(path=str(path), full_page=True, animations="disabled", timeout=10000)
    else:
        page.locator(selector).screenshot(path=str(path), animations="disabled", timeout=10000)


def manifest(root):
    root = Path(root)
    images = []
    for state in ALL_STATES:
        path = root / (state + ".png")
        data = path.read_bytes()
        if not data.startswith(b"\x89PNG\r\n\x1a\n") or len(data) < 32:
            raise ValueError("missing or invalid PNG: " + state)
        images.append({"state": state, "file": path.name, "sha256": hashlib.sha256(data).hexdigest()})
    receipt = {"scope": "synthetic-preview", "checkout_sha": subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip(), "run_id": os.environ.get("GITHUB_RUN_ID", ""), "run_attempt": os.environ.get("GITHUB_RUN_ATTEMPT", ""), "images": images}
    (root / "manifest.json").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    manifest(os.environ["ADTECH_SCREENSHOT_DIR"])
