"""Verify fail-closed journal/inbox comparison without a database."""
import os
from pathlib import Path
import re
import subprocess
import unittest

SCRIPT = Path(__file__).resolve().with_name("compose_preview.sh")


class JournalInboxContractTest(unittest.TestCase):
    def invoke(self, source='[{"currency":"USD"}]', downstream='[{"currency":"USD"}]',
               source_rc=0, downstream_rc=0):
        match = re.search(r"^assert_inbox_matches_journal\(\)\{\n.*?^\}",
                          SCRIPT.read_text(), re.M | re.S)
        self.assertIsNotNone(match, "journal/inbox helper missing")
        code = '''sql(){ printf '%s' "$SRC"; return "$SRC_RC"; }
inbox(){ printf '%s' "$DST"; return "$DST_RC"; }
''' + match.group(0) + "\nassert_inbox_matches_journal phase 1"
        return subprocess.run(["bash", "-euo", "pipefail", "-c", code],
                              env=dict(os.environ, SRC=source, DST=downstream,
                                       SRC_RC=str(source_rc), DST_RC=str(downstream_rc)),
                              capture_output=True, text=True, timeout=10)

    def test_equal(self):
        result = self.invoke()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("PASS: complete journal/inbox payload equality", result.stdout)

    def test_mismatch(self):
        for field in ("currency", "auction_id", "fee_bps", "contract_version"):
            with self.subTest(field=field):
                result = self.invoke(source='[{"%s":"a"}]' % field,
                                     downstream='[{"%s":"b"}]' % field)
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn("PASS:", result.stdout)

    def test_empty(self):
        for source, downstream in (("", ""), ("null", "null"), ("[]", "")):
            with self.subTest(source=source, downstream=downstream):
                result = self.invoke(source, downstream)
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn("PASS:", result.stdout)

    def test_query_failure(self):
        for source_rc, downstream_rc in ((1, 0), (0, 1)):
            with self.subTest(source_rc=source_rc, downstream_rc=downstream_rc):
                result = self.invoke(source_rc=source_rc, downstream_rc=downstream_rc)
                self.assertNotEqual(result.returncode, 0)
                self.assertNotIn("PASS:", result.stdout)


if __name__ == "__main__":
    unittest.main()
