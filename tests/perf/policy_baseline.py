#!/usr/bin/env python3
"""Bounded legacy-policy regression benchmark; disposable PostgreSQL only.

Measure client-observed HTTP latency (including new TCP connection), no
billing traffic. Compare fresh authorization and exact durable replay with
DSP offline. Not an open-loop load generator or production SLO.
"""
import concurrent.futures
import http.client
import json
import math
import os
import platform
import statistics
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "smoke"))
from trading_process import start, stop, processes
from policy_process import sql

PRICE = 101
N = 32
CONCURRENCY = (1, 4, 8)
TENANT = "policy-perf-baseline"


def nearest_rank(values, p):
    return sorted(values)[math.ceil(len(values) * p) - 1]


def request(base, aid):
    target = urlsplit(base)
    raw = json.dumps({"auction_id": aid, "impression_id": "i",
                      "currency": "USD", "floor": 0}, separators=(",", ":"))
    started = time.perf_counter_ns()
    conn = http.client.HTTPConnection(target.hostname, target.port, timeout=5)
    try:
        conn.request("POST", "/v1/auction", raw,
                     {"Content-Type": "application/json"})
        response = conn.getresponse()
        status = response.status
        payload = response.read()
        elapsed = (time.perf_counter_ns() - started) / 1_000_000
        data = json.loads(payload)
        ok = (status == 200 and data.get("status") == "DELIVERY_AUTHORIZED"
              and data.get("delivery_authorized") is True
              and data.get("auction_id") == aid
              and data.get("impression_id") == "i"
              and data.get("price_micro_cpm") == PRICE
              and bool(data.get("authorization_id")))
        return {"id": aid, "ms": elapsed, "status": status,
                "grant": data.get("authorization_id"), "ok": ok}
    except (OSError, ValueError, http.client.HTTPException) as exc:
        return {"id": aid, "ms": (time.perf_counter_ns()-started)/1_000_000,
                "status": 0, "grant": None, "ok": False,
                "error": type(exc).__name__}
    finally:
        conn.close()


def phase(base, phase_name, concurrency, ids, expected=None):
    start_ns = time.perf_counter_ns()
    with concurrent.futures.ThreadPoolExecutor(max_workers=concurrency) as pool:
        results = list(pool.map(lambda aid: request(base, aid), ids))
    seconds = (time.perf_counter_ns() - start_ns) / 1_000_000_000
    if expected is not None:
        for row in results:
            row["ok"] = row["ok"] and row["grant"] == expected[row["id"]]
    times = [row["ms"] for row in results]
    successful = sum(row["ok"] for row in results)
    metrics = {
        "phase": phase_name, "concurrency": concurrency, "requests": len(ids),
        "successful": successful, "failed": len(ids)-successful,
        "elapsed_s": seconds, "attempts_per_s": len(ids)/seconds,
        "successful_per_s": successful/seconds,
        "latency_ms_all_attempts": {
            "min": min(times), "mean": statistics.mean(times),
            "p50": nearest_rank(times, .50), "p95": nearest_rank(times, .95),
            "p99": nearest_rank(times, .99), "max": max(times)},
        "http_status_counts": {str(s): sum(row["status"] == s for row in results)
                               for s in sorted({row["status"] for row in results})},
    }
    print(json.dumps(metrics, sort_keys=True), flush=True)
    return metrics, results


def main():
    if len(sys.argv) != 3 or os.environ.get("ADTECH_PERF_DISPOSABLE_DB") != "1":
        raise SystemExit("usage: ADTECH_PERF_DISPOSABLE_DB=1 policy_baseline.py BINARY OUTPUT.json")
    output = Path(sys.argv[2])
    # Fixed fixture identity, never overwrite or reset existing financial rows.
    assert sql("SELECT count(*) FROM adtech_budget.reservation_lease") != ""
    count = N * len(CONCURRENCY) + 1  # one unmeasured warmup
    sql(f"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('{TENANT}','c','USD',{count*PRICE})")
    sql(f"INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('{TENANT}','cfg','mock','c','v1','pub','creative',1500,300)")
    os.environ.update(ADTECH_DEMO_TENANT=TENANT, ADTECH_DEMO_CAMPAIGN="c",
                      ADTECH_DEMO_CONTRACT="v1", ADTECH_DEMO_CONFIG="cfg",
                      ADTECH_DEMO_CREATIVE="creative", ADTECH_DEMO_KEY_ID="perf",
                      ADTECH_DEMO_HMAC_HEX=os.urandom(32).hex())
    report = {"schema_version": 1, "scope": "synthetic_loopback_closed_loop",
              "commit": os.environ.get("GITHUB_SHA", "unknown"),
              "platform": platform.platform(), "cpu_count": os.cpu_count(),
              "postgres": sql("SHOW server_version"), "requests_per_phase": N,
              "price_nano": PRICE, "warmup_requests_excluded": 1,
              "connection_model": "new HTTP TCP connection per request",
              "phases": [], "invariants_passed": False}
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="policy-perf-") as directory:
        try:
            dsp, endpoint = start(directory, "mock-dsp", "-price", "0.000101")
            proc, base = start(directory, "legacy-policy", "-dsp", endpoint+"/bid",
                               "-timeout", "1s", "-admission", "16", "-fanout", "16")
            warmup = request(base, "warmup")
            assert warmup["ok"], warmup
            expected = {}
            for c in CONCURRENCY:
                ids = [f"c{c}-{i}" for i in range(N)]
                metrics, rows = phase(base, "fresh", c, ids)
                report["phases"].append(metrics)
                assert all(row["ok"] for row in rows), rows
                expected.update({row["id"]: row["grant"] for row in rows})
            stop(dsp)
            for c in CONCURRENCY:
                ids = [f"c{c}-{i}" for i in range(N)]
                metrics, rows = phase(base, "replay_dsp_offline", c, ids, expected)
                report["phases"].append(metrics)
                assert all(row["ok"] for row in rows), rows
            for table in ("auction_decision", "reservation", "candidate_binding",
                          "reservation_lease", "delivery_authorization", "delivery_policy_binding"):
                assert sql(f"SELECT count(*) FROM adtech_budget.{table} WHERE tenant_id='{TENANT}'") == str(count), table
            for table in ("impression_evidence", "journal", "billing_outbox"):
                assert sql(f"SELECT count(*) FROM adtech_budget.{table} WHERE tenant_id='{TENANT}'") == "0", table
            assert sql(f"SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='{TENANT}'") == f"{count*PRICE}:0"
            assert sql(f"SELECT count(*) FROM adtech_budget.reservation WHERE tenant_id='{TENANT}' AND state='reserved'") == str(count)
            assert sql("SELECT count(*) FROM adtech_budget.reconciliation_violations") == "0"
            report["invariants_passed"] = True
            report["persisted_reservations"] = count
            report["reserved_nano"] = count*PRICE
            stop(proc)
        finally:
            output.write_text(json.dumps(report, indent=2, sort_keys=True)+"\n")
            for proc, path in reversed(processes):
                if proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
                print(path.read_text())


if __name__ == "__main__":
    main()
