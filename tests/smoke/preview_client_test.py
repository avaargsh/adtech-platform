"""Test the disposable smoke client's negative evidence checks without a DB."""
import importlib.util
import threading
import unittest
from pathlib import Path
from unittest.mock import MagicMock, patch

spec = importlib.util.spec_from_file_location(
    "preview_client", Path(__file__).resolve().parents[2] / "ops/preview/client.py")
client = importlib.util.module_from_spec(spec)
spec.loader.exec_module(client)


class PreviewClientEvidenceTest(unittest.TestCase):
    def test_showcase_metrics_distinguishes_zero_absent_and_invalid(self):
        response = MagicMock()
        response.status = 200
        response.__enter__.return_value = response
        def payload(result):
            return client.json.dumps({"status": "success", "data": {
                "resultType": "vector", "result": result}}).encode()
        sample = {"metric": {}, "value": [1700000000, "0"]}
        with patch.object(client.OPENER, "open", return_value=response) as get:
            response.read.return_value = payload([sample])
            self.assertEqual(client.showcase_metric("policy_up"), {
                "status": "observed", "value": "0", "evaluation_timestamp_seconds": 1700000000})
            self.assertEqual(get.call_args.kwargs, {"timeout": 3})
            self.assertTrue(get.call_args.args[0].startswith("http://127.0.0.1:9090/api/v1/query?"))
            response.read.return_value = payload([])
            self.assertEqual(client.showcase_metric("policy_up"), {"status": "no_sample"})
            for raw in (payload([sample, sample]), payload([{"value": [1700000000, "NaN"]}]),
                        payload([{"value": [1700000000, "-1"]}]), b"not json", b"x" * 65537):
                response.read.return_value = raw
                self.assertEqual(client.showcase_metric("policy_up"), {"status": "unavailable"})
            get.reset_mock()
            with self.assertRaises(KeyError):
                client.showcase_metric("arbitrary_query")
            get.assert_not_called()
        with patch.object(client.OPENER, "open", side_effect=OSError("private error")):
            self.assertEqual(client.showcase_metric("policy_up"), {"status": "unavailable"})

    def test_showcase_report_contains_only_fixed_queries(self):
        with patch.object(client, "showcase_metric", return_value={"status": "no_sample"}) as query:
            report = client.showcase_metrics()
        self.assertEqual(report["scope"], "synthetic-preview")
        self.assertEqual(set(report["metrics"]), set(client.SHOWCASE_QUERIES))
        self.assertEqual(query.call_count, len(client.SHOWCASE_QUERIES))

    def test_unavailable_requires_http_503_for_valid_request(self):
        with patch.object(client, "post", return_value=(503, None)) as post:
            client.unavailable_auction("gap")
            post.assert_called_once_with("/v1/auction", client.auction_request("gap"))

        for status in (200, 400, 401, 404, 409, 500):
            with self.subTest(status=status), patch.object(client, "post", return_value=(status, None)):
                with self.assertRaises(RuntimeError):
                    client.unavailable_auction("gap")

        with patch.object(client, "post", side_effect=OSError("connection refused")):
            with self.assertRaises(OSError):
                client.unavailable_auction("gap")

    def test_dsp_count_requires_one_exact_sample(self):
        response = MagicMock()
        response.status = 200
        response.__enter__.return_value = response
        with patch.object(client.OPENER, "open", return_value=response) as get:
            response.read.return_value = (
                b"# TYPE adtech_mock_dsp_bid_requests_total counter\n"
                b"adtech_mock_dsp_bid_requests_total 0\n")
            client.expect_dsp_count(0)
            get.assert_called_once_with("http://127.0.0.1:8081/metrics", timeout=3)
            for raw in (
                b"",
                b"adtech_mock_dsp_bid_requests_total 1\n",
                b"adtech_mock_dsp_bid_requests_total 0\nadtech_mock_dsp_bid_requests_total 0\n",
                b"other_metric 0\n",
            ):
                with self.subTest(raw=raw):
                    response.read.return_value = raw
                    with self.assertRaises(RuntimeError):
                        client.expect_dsp_count(0)
            response.status = 503
            response.read.return_value = b"adtech_mock_dsp_bid_requests_total 0\n"
            with self.assertRaises(RuntimeError):
                client.expect_dsp_count(0)

    def test_authorize_requires_canonical_success_and_nonempty_grant(self):
        good = {"status": "DELIVERY_AUTHORIZED", "delivery_authorized": True,
                "price_micro_cpm": 101, "authorization_id": "grant-a"}
        with patch.object(client, "post", return_value=(200, good)):
            self.assertEqual(client.auction("paid"), "grant-a")
        for status, result in ((503, None), (200, None),
                               (200, {**good, "authorization_id": ""}),
                               (200, {**good, "delivery_authorized": False}),
                               (200, {**good, "price_micro_cpm": 102})):
            with self.subTest(status=status, result=result), patch.object(
                    client, "post", return_value=(status, result)):
                with self.assertRaises(RuntimeError):
                    client.auction("paid")

    def test_parallel_batch_starts_all_eight_workers(self):
        # The second barrier is reached only when eight operations overlap.
        overlap = threading.Barrier(8, timeout=5)
        self.assertEqual(client.parallel_batch(lambda: overlap.wait() >= 0), [True] * 8)

    def test_concurrent_authorization_requires_single_nonempty_grant(self):
        with patch.object(client, "auction", return_value="grant-a") as authorize:
            self.assertEqual(client.concurrent_authorize("paid"), "grant-a")
            self.assertEqual(authorize.call_count, 8)
            self.assertTrue(all(c.args == ("paid",) for c in authorize.call_args_list))
        for grants in (["grant-a"] * 7 + ["grant-b"], [""] * 8):
            with self.subTest(grants=grants), patch.object(client, "auction", side_effect=grants):
                with self.assertRaises(RuntimeError):
                    client.concurrent_authorize("paid")
        with patch.object(client, "auction", side_effect=OSError("connection lost")):
            with self.assertRaises(OSError):
                client.concurrent_authorize("paid")

    def test_concurrent_signed_impressions_require_every_success(self):
        raw = b'{"event_id":"same"}'
        with patch.object(client, "signed", return_value={"signed": "test"}), patch.object(
                client, "post", return_value=(200, None)) as post:
            client.concurrent_bill(raw)
            self.assertEqual(post.call_count, 8)
            self.assertTrue(all(c.args == ("/v1/impressions", raw, {"signed": "test"})
                                for c in post.call_args_list))
        for status in (401, 409, 503):
            with self.subTest(status=status), patch.object(client, "signed", return_value={}), patch.object(
                    client, "post", side_effect=[(200, None)] * 7 + [(status, None)]):
                with self.assertRaises(RuntimeError):
                    client.concurrent_bill(raw)


if __name__ == "__main__":
    unittest.main()
