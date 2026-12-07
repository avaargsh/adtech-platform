#!/usr/bin/env python3
"""Real subprocesses + disposable PostgreSQL; synthetic spending only."""
import hashlib
import hmac
import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

from trading_process import BINARY, start, stop, processes, opener


def sql(query):
    return subprocess.check_output(
        ["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c", query],
        text=True, timeout=10,
    ).strip()


def post(base, path, raw, headers=None):
    req = urllib.request.Request(
        base + path, data=raw,
        headers={"Content-Type": "application/json", **(headers or {})},
    )
    try:
        with opener.open(req, timeout=12) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def signed(raw, secret):
    stamp = str(int(time.time()))
    sig = hmac.new(secret, ("adtech-impression-v1\nproducer\n" + stamp + "\n").encode() + raw, hashlib.sha256).hexdigest()
    return {"X-Adtech-Key-ID": "producer", "X-Adtech-Timestamp": stamp,
            "X-Adtech-Signature": sig}


def main():
    tenant = 'policy-process-post-lease' if '--post-lease' in sys.argv[2:] else 'policy-process'
    sql(f"INSERT INTO adtech_budget.account(tenant_id,campaign_id,currency,limit_nano) VALUES ('{tenant}','c','USD',101)")
    sql(f"INSERT INTO adtech_budget.delivery_policy(tenant_id,config_version,bidder_id,campaign_id,contract_version,publisher_id,creative_id,fee_bps,ttl_seconds) VALUES ('{tenant}','cfg','mock','c','v1','pub','creative',1500,300)")
    secret = os.urandom(32)
    os.environ.update(ADTECH_DEMO_TENANT=tenant, ADTECH_DEMO_CAMPAIGN="c",
                      ADTECH_DEMO_CONTRACT="v1", ADTECH_DEMO_CONFIG="cfg",
                      ADTECH_DEMO_CREATIVE="creative", ADTECH_DEMO_KEY_ID="producer",
                      ADTECH_DEMO_HMAC_HEX=secret.hex())
    with tempfile.TemporaryDirectory(prefix="policy-process-") as directory:
        try:
            dsp, endpoint = start(directory, "mock-dsp", "-price", "0.000101")
            proc, base = start(directory, "legacy-policy", "-dsp", endpoint + "/bid", "-timeout", "1s")
            raw = b'{"auction_id":"a","impression_id":"i","currency":"USD","floor":0}'
            status, data = post(base, "/v1/auction", raw)
            result = json.loads(data)
            assert status == 200 and result["status"] == "DELIVERY_AUTHORIZED"
            assert result["delivery_authorized"] is True and result["price_micro_cpm"] == 101
            grant = result["authorization_id"]
            # Actual process restart and DSP outage: persisted decision is authority.
            stop(proc)
            stop(dsp)
            proc, base = start(directory, "legacy-policy", "-dsp", endpoint + "/bid", "-timeout", "1s")
            status, data = post(base, "/v1/auction", raw)
            assert status == 200 and json.loads(data)["authorization_id"] == grant
            occurred = sql(f"SELECT to_char(issued_at AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US') FROM adtech_budget.delivery_authorization WHERE tenant_id='{tenant}'")
            whole, fraction = occurred.split(".")
            fraction = fraction.rstrip("0")
            occurred = whole + ("." + fraction if fraction else "") + "Z"
            event = json.dumps(dict(tenant_id=tenant, auction_id="a", impression_id="i",
                                    authorization_id=grant, event_id="e", creative_id="creative",
                                    occurred_at=occurred), separators=(",", ":")).encode()
            assert post(base, "/v1/impressions", event)[0] == 401
            assert sql(f"SELECT count(*) FROM adtech_budget.journal WHERE tenant_id='{tenant}'") == "0"
            assert post(base, "/v1/impressions", event, signed(event, secret))[0] == 200
            assert post(base, "/v1/impressions", event, signed(event, secret))[0] == 200
            assert sql(f"SELECT reserved_nano||':'||consumed_nano FROM adtech_budget.account WHERE tenant_id='{tenant}'") == "0:101"
            assert sql(f"SELECT publisher_id||':'||fee_nano||':'||publisher_nano FROM adtech_budget.journal WHERE tenant_id='{tenant}'") == "pub:15:86"
            for table in ("auction_decision", "candidate_binding", "delivery_authorization", "delivery_policy_binding", "impression_evidence", "journal", "billing_outbox"):
                assert sql(f"SELECT count(*) FROM adtech_budget.{table} WHERE tenant_id='{tenant}'") == "1"
            assert sql(f"SELECT count(*) FROM adtech_budget.reconciliation_violations") == "0"
            stop(proc)
            invalid = subprocess.run([BINARY,"-mode","legacy-policy","-listen","0.0.0.0:0"],
                                     capture_output=True,timeout=5)
            assert invalid.returncode != 0 and b"loopback" in invalid.stderr
            print("PASS: separate processes, restart with DSP offline, signed evidence, exact billing replay and reconciliation")
        finally:
            for proc, path in reversed(processes):
                if proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
                print(path.read_text())


if __name__ == "__main__":
    main()
