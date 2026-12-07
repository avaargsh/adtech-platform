"""Synthetic client: runs only in the private DSP/policy network namespace."""
import hashlib
import hmac
import json
import os
import sys
import time
import urllib.error
import urllib.request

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
    assert status == 200 and result["status"] == "DELIVERY_AUTHORIZED", (status, result)
    assert result["delivery_authorized"] is True and result["price_micro_cpm"] == 101
    return result["authorization_id"]


def signed(raw):
    stamp = str(int(time.time()))
    key = bytes.fromhex(os.environ["ADTECH_HMAC_HEX"])
    sig = hmac.new(key, ("adtech-impression-v1\nproducer\n" + stamp + "\n").encode() + raw, hashlib.sha256).hexdigest()
    return {"X-Adtech-Key-ID": "producer", "X-Adtech-Timestamp": stamp, "X-Adtech-Signature": sig}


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
    elif phase == "bill":
        grant, occurred = sys.argv[2:4]
        aid = sys.argv[4] if len(sys.argv) == 5 else "paid"
        assert auction(aid) == grant
        event = json.dumps(dict(tenant_id="preview", auction_id=aid, impression_id="i",
            authorization_id=grant, event_id="event-" + aid, creative_id="creative",
            occurred_at=occurred), separators=(",", ":")).encode()
        assert post("/v1/impressions", event)[0] == 401
        assert post("/v1/impressions", event, signed(event))[0] == 200
        assert post("/v1/impressions", event, signed(event))[0] == 200
        print("PASS: restart replay and signed billing")
    elif phase == "metrics":
        with OPENER.open(BASE + "/metrics", timeout=3) as resp:
            assert resp.status == 200
            content = resp.read().decode()
        for sample in [
            'adtech_http_requests_total{route="auction",outcome="2xx"} 1',
            'adtech_http_requests_total{route="impression",outcome="2xx"} 2',
            'adtech_http_requests_total{route="impression",outcome="4xx"} 1',
            'adtech_http_request_duration_seconds_count{route="impression"} 3',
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
    elif phase == "expire":
        auction("expires")
    else:
        raise ValueError("unknown synthetic client phase")


if __name__ == "__main__":
    main()
