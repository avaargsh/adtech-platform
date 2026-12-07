#!/usr/bin/env python3
"""Run the compiled demo as two independent OS processes (synthetic only)."""
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

BINARY = str(Path(sys.argv[1]).resolve())
processes = []
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def get(url, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"})
    with opener.open(req, timeout=3) as response:
        return response.status, response.read()


def start(directory, mode, *args):
    log_path = Path(directory) / (mode + ".log")
    with log_path.open("wb") as log:
        proc = subprocess.Popen(
            [BINARY, "-mode", mode, "-listen", "127.0.0.1:0", *args],
            stdout=log, stderr=log,
        )
    processes.append((proc, log_path))
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            raise RuntimeError(f"{mode} exited: {proc.returncode}")
        match = re.search(r"listening on (127\.0\.0\.1:\d+);", log_path.read_text())
        if match:
            base = "http://" + match.group(1)
            try:
                status, body = get(base + "/healthz")
                if status == 200 and body == b"ok\n":
                    return proc, base
            except OSError:
                pass
        time.sleep(0.05)
    raise RuntimeError(f"{mode} readiness timeout")


def stop(proc):
    proc.send_signal(signal.SIGTERM)
    if proc.wait(timeout=10) != 0:
        raise RuntimeError(f"nonzero shutdown: {proc.returncode}")


def auction(base, aid, floor):
    status, body = get(base + "/v1/auction", {
        "auction_id": aid, "impression_id": "i", "currency": "USD", "floor": floor,
    })
    result = json.loads(body)
    assert status == 200 and result["auction_id"] == aid
    assert result["impression_id"] == "i" and result["currency"] == "USD"
    assert result["delivery_authorized"] is False
    return result


def main():
    # The default product binary must not dispatch to the historical,
    # preceding-schema financial serving mode, even with a valid loopback.
    legacy = subprocess.run(
        [BINARY, "-mode", "legacy-policy", "-listen", "127.0.0.1:0"],
        capture_output=True, timeout=5,
    )
    assert legacy.returncode != 0 and b'unknown mode "legacy-policy"' in legacy.stderr, legacy.stderr
    print("PASS: prior-schema policy is absent from the product CLI")
    with tempfile.TemporaryDirectory(prefix="adtech-smoke-") as directory:
        try:
            dsp, endpoint = start(directory, "mock-dsp", "-price", "1.234567")
            gateway, base = start(directory, "gateway", "-dsp", endpoint + "/bid", "-timeout", "1s")
            win = auction(base, "win", 0.1)
            assert win["status"] == "CANDIDATE" and win["price_micro_cpm"] == 1234567
            assert win["bidder_id"] == "mock" and win["timed_out"] is False
            assert auction(base, "floor", 2)["status"] == "NO_FILL"
            stop(dsp)
            assert auction(base, "offline", 0.1)["status"] == "NO_FILL"
            stop(gateway)
            invalid = subprocess.run(
                [BINARY, "-mode", "gateway", "-listen", "0.0.0.0:0"],
                capture_output=True, timeout=5,
            )
            assert invalid.returncode != 0 and b"loopback" in invalid.stderr
            print("PASS: independent processes, exact quote, no-fill, DSP offline, SIGTERM, loopback restriction")
        finally:
            for proc, path in reversed(processes):
                if proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
                print(f"--- {path.name} ---")
                print(path.read_text())


if __name__ == "__main__":
    main()
