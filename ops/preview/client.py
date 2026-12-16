"""Synthetic client: runs only in the private DSP/policy network namespace."""
import hashlib
import hmac
import json
import math
import os
import sys
import threading
import time
import urllib.error
import urllib.request
import urllib.parse
from concurrent.futures import ThreadPoolExecutor

BATCH_SIZE = 8
BASE = "http://127.0.0.1:8080"
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def post(path, raw, headers=None):
    req = urllib.request.Request(BASE + path, data=raw, headers={
        "Content-Type": "application/json", **(headers or {})})
    try:
        with OPENER.open(req, timeout=12) as resp:
            return resp.status, json.loads(resp.read())
    except urllib.error.HTTPError as exc:
        return exc.code, None


def auction_request(aid):
    return json.dumps(dict(auction_id=aid, impression_id="i", currency="USD", floor=0)).encode()


def unavailable_auction(aid):
    status, _ = post("/v1/auction", auction_request(aid))
    # A connection failure, NO_FILL, or malformed request is not evidence
    # that the live policy process rejected a valid new auction.
    if status != 503:
        raise RuntimeError(f"expected unavailable auction, got HTTP {status}")


def expect_dsp_count(expected):
    # No gateway metrics or winner count proxy: read attempts directly in
    # the still-running mock DSP process.
    with OPENER.open("http://127.0.0.1:8081/metrics", timeout=3) as resp:
        if resp.status != 200:
            raise RuntimeError("mock DSP metrics unavailable")
        lines = resp.read().decode().splitlines()
    prefix = "adtech_mock_dsp_bid_requests_total "
    samples = [line[len(prefix):] for line in lines if line.startswith(prefix)]
    if samples != [str(expected)]:
        raise RuntimeError(f"unexpected mock DSP bid counter, expected {expected}")


def auction(aid):
    status, result = post("/v1/auction", auction_request(aid))
    if (status != 200 or not isinstance(result, dict)
            or result.get("status") != "DELIVERY_AUTHORIZED"
            or result.get("delivery_authorized") is not True
            or result.get("price_micro_cpm") != 101):
        raise RuntimeError(f"expected canonical synthetic authorization, HTTP {status}")
    grant = result.get("authorization_id")
    if not isinstance(grant, str) or not grant:
        raise RuntimeError("missing canonical grant")
    return grant


def parallel_batch(operation):
    # A fixed, bounded wave: every client starts from the same barrier.
    # No automatic retry, and any exception fails the whole batch.
    start = threading.Barrier(BATCH_SIZE, timeout=5)

    def invoke():
        start.wait()
        return operation()

    with ThreadPoolExecutor(max_workers=BATCH_SIZE) as pool:
        futures = [pool.submit(invoke) for _ in range(BATCH_SIZE)]
        return [future.result() for future in futures]


def concurrent_authorize(aid):
    grants = parallel_batch(lambda: auction(aid))
    if any(not isinstance(grant, str) or not grant for grant in grants) or len(set(grants)) != 1:
        raise RuntimeError("concurrent auctions did not return one canonical grant")
    return grants[0]


def signed(raw):
    stamp = str(int(time.time()))
    key = bytes.fromhex(os.environ["ADTECH_HMAC_HEX"])
    sig = hmac.new(key, ("adtech-impression-v1\nproducer\n" + stamp + "\n").encode() + raw, hashlib.sha256).hexdigest()
    return {"X-Adtech-Key-ID": "producer", "X-Adtech-Timestamp": stamp, "X-Adtech-Signature": sig}


def concurrent_bill(event):
    statuses = parallel_batch(lambda: post("/v1/impressions", event, signed(event))[0])
    if statuses != [200] * BATCH_SIZE:
        raise RuntimeError("concurrent signed billing did not return all HTTP 200")


# Fixed operator-only query names; never accept a URL or PromQL from the caller.
SHOWCASE_QUERIES = {
    "policy_up": 'up{job="policy"}',
    "reclaimer_up": 'up{job="reclaimer"}',
    "http_requests_per_second_5m": 'sum(rate(adtech_http_requests_total{job="policy"}[5m]) and on(job,instance) (up{job="policy"} == 1))',
    "http_5xx_per_second_5m": 'sum(rate(adtech_http_requests_total{job="policy",outcome="5xx"}[5m]) and on(job,instance) (up{job="policy"} == 1))',
    "http_p99_seconds_5m": 'histogram_quantile(0.99,sum by (le) (rate(adtech_http_request_duration_seconds_bucket{job="policy"}[5m]) and on(job,instance) (up{job="policy"} == 1)))',
    "policy_db_in_use_connections": 'sum(adtech_db_in_use_connections{job="policy"} and on(job,instance) (up{job="policy"} == 1))',
    "reclaimer_incomplete_per_second_5m": 'sum(rate(adtech_reclaim_sweeps_total{job="reclaimer",outcome="incomplete"}[5m]) and on(job,instance) (up{job="reclaimer"} == 1))',
    "reclaimer_last_success_timestamp_seconds": 'adtech_reclaim_last_success_timestamp_seconds{job="reclaimer"} and on(job,instance) (up{job="reclaimer"} == 1)',
}


def showcase_metric(name):
    query = SHOWCASE_QUERIES[name]
    url = "http://127.0.0.1:9090/api/v1/query?" + urllib.parse.urlencode({"query": query})
    try:
        with OPENER.open(url, timeout=3) as response:
            if response.status != 200:
                raise ValueError("query failed")
            raw = response.read(65537)
        if len(raw) > 65536:
            raise ValueError("response too large")
        payload = json.loads(raw)
        if payload["status"] != "success" or payload["data"]["resultType"] != "vector":
            raise ValueError("invalid query result")
        result = payload["data"]["result"]
        if not isinstance(result, list):
            raise ValueError("invalid vector")
        if not result:
            return {"status": "no_sample"}
        if len(result) != 1:
            raise ValueError("unexpected cardinality")
        stamp, value = result[0]["value"]
        if type(stamp) not in (int, float) or not math.isfinite(stamp) or stamp <= 0:
            raise ValueError("invalid evaluation time")
        if not isinstance(value, str) or not math.isfinite(float(value)) or float(value) < 0:
            raise ValueError("invalid sample")
        if name.endswith("_up") and float(value) not in (0, 1):
            raise ValueError("invalid target status")
        return {"status": "observed", "value": value, "evaluation_timestamp_seconds": stamp}
    except (OSError, ValueError, KeyError, TypeError, IndexError, OverflowError):
        return {"status": "unavailable"}


def showcase_metrics():
    # Independent instant queries; evaluation timestamps are not scrape times.
    names = tuple(SHOWCASE_QUERIES)
    with ThreadPoolExecutor(max_workers=4) as pool:
        results = list(pool.map(showcase_metric, names))
    return {"scope": "synthetic-preview", "source": "private-prometheus",
            "metrics": dict(zip(names, results))}


def main():
    phase = sys.argv[1]
    if phase == "ready":
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            try:
                for port in (8080, 8081):
                    with OPENER.open(f"http://127.0.0.1:{port}/healthz", timeout=2) as resp:
                        assert resp.status == 200
                return
            except (OSError, AssertionError):
                time.sleep(0.5)
        raise RuntimeError("private services not ready")
    if phase == "unavailable":
        unavailable_auction(sys.argv[2])
    elif phase == "dsp-count":
        expect_dsp_count(int(sys.argv[2]))
    elif phase == "authorize":
        aid = sys.argv[2] if len(sys.argv) == 3 else "paid"
        print(auction(aid))
    elif phase == "authorize-race":
        print(concurrent_authorize(sys.argv[2]))
    elif phase == "bill":
        grant, occurred = sys.argv[2:4]
        aid = sys.argv[4] if len(sys.argv) == 5 else "paid"
        if concurrent_authorize(aid) != grant:
            raise RuntimeError("historical replay changed the grant")
        event = json.dumps(dict(tenant_id="preview", auction_id=aid, impression_id="i",
            authorization_id=grant, event_id="event-" + aid, creative_id="creative",
            occurred_at=occurred), separators=(",", ":")).encode()
        if post("/v1/impressions", event)[0] != 401:
            raise RuntimeError("unsigned impression was not rejected")
        concurrent_bill(event)
        print(f"PASS: {BATCH_SIZE} concurrent exact auction replays and {BATCH_SIZE} signed impressions")
    elif phase == "metrics":
        with OPENER.open(BASE + "/metrics", timeout=3) as resp:
            assert resp.status == 200
            content = resp.read().decode()
        for sample in [
            f'adtech_http_requests_total{{route="auction",outcome="2xx"}} {BATCH_SIZE}',
            f'adtech_http_requests_total{{route="impression",outcome="2xx"}} {BATCH_SIZE}',
            'adtech_http_requests_total{route="impression",outcome="4xx"} 1',
            f'adtech_http_request_duration_seconds_count{{route="impression"}} {BATCH_SIZE + 1}',
        ]:
            assert sample in content.splitlines(), sample
        for pool in ("trader", "delivery", "billing"):
            assert f'adtech_db_open_connections{{pool="{pool}"}}' in content
        for secret in ("event-paid", "preview_trader", "authorization_id", "X-Adtech-Signature"):
            assert secret not in content
        print("PASS: process-local HTTP and database pool metrics after restart")
    elif phase == "worker-metrics":
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            with OPENER.open("http://127.0.0.1:9091/metrics", timeout=3) as resp:
                samples = dict(line.rsplit(" ", 1) for line in resp.read().decode().splitlines()
                               if line and not line.startswith("#"))
            if (float(samples['adtech_reclaim_candidates_total{outcome="released"}']) >= 2
                    and float(samples["adtech_reclaim_last_success_timestamp_seconds"]) > 0):
                assert float(samples['adtech_reclaim_sweeps_total{outcome="success"}']) >= 1
                assert float(samples['adtech_reclaim_candidates_total{outcome="listed"}']) >= 2
                print("PASS: worker reports both observed release outcomes")
                return
            time.sleep(0.5)
        raise RuntimeError("worker metrics did not observe completed release outcomes")
    elif phase == "prometheus":
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            try:
                with OPENER.open("http://127.0.0.1:9090/api/v1/targets", timeout=3) as resp:
                    targets = json.load(resp)["data"]["activeTargets"]
                healthy = {t["labels"]["job"] for t in targets if t["health"] == "up"}
                if healthy == {"policy", "reclaimer"}:
                    print("PASS: Prometheus reports both private scrape targets up")
                    return
            except (OSError, KeyError, ValueError):
                pass
            time.sleep(1)
        raise RuntimeError("Prometheus targets not healthy")
    elif phase == "showcase-metrics":
        if len(sys.argv) != 2:
            raise ValueError("showcase metrics accepts no query arguments")
        print(json.dumps(showcase_metrics(), sort_keys=True))
    elif phase == "expire":
        auction("expires")
    else:
        raise ValueError("unknown synthetic client phase")


if __name__ == "__main__":
    main()
