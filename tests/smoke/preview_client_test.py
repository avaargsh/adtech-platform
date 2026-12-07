"""Test the disposable smoke client's negative evidence checks without a DB."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch, MagicMock

spec = importlib.util.spec_from_file_location(
    "preview_client", Path(__file__).resolve().parents[2] / "ops/preview/client.py")
client = importlib.util.module_from_spec(spec)
spec.loader.exec_module(client)


class PreviewClientEvidenceTest(unittest.TestCase):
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


if __name__ == "__main__":
    unittest.main()
