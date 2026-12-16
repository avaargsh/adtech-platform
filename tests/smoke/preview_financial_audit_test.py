"""Shell-level fail-closed checks; real SQL runs in Compose, not here."""
import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "tests/smoke/compose_preview.sh"


class PreviewFinancialAuditTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.log = self.root / "calls"
        (self.root / "ops/sql").mkdir(parents=True)
        (self.root / "ops/sql/policy_evidence_reconciliation.sql").write_text("SELECT 1;\n")
        docker = self.root / "docker"
        docker.write_text('''#!/bin/sh
printf '%s\\n' "$@" > "$AUDIT_CALLS"
cat > "$AUDIT_STDIN"
printf '%s' "$AUDIT_OUTPUT"
exit "$AUDIT_EXIT"
''')
        docker.chmod(0o700)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}",
                        AUDIT_CALLS=str(self.log), AUDIT_STDIN=str(self.root / "stdin"),
                        AUDIT_OUTPUT="", AUDIT_EXIT="0")
        match = re.search(r"^assert_policy_evidence_clean\(\)\{\n.*?^\}",
                          SCRIPT.read_text(), re.M | re.S)
        self.assertIsNotNone(match, "audit helper missing")
        self.helper = match.group(0)

    def invoke(self, **overrides):
        return subprocess.run(["bash", "-euo", "pipefail", "-c",
                               self.helper + "\nassert_policy_evidence_clean test-phase"],
                              cwd=self.root, env=dict(self.env, **overrides),
                              capture_output=True, text=True, timeout=10)

    def test_clean_uses_restricted_login_and_read_only_transaction(self):
        result = self.invoke()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("PASS: independent policy evidence reconciliation (test-phase)", result.stdout)
        calls = self.log.read_text()
        self.assertIn("-U preview_auditor", calls)
        self.assertIn("BEGIN READ ONLY", calls)
        self.assertIn("ON_ERROR_STOP=1", calls)
        self.assertNotIn("SET LOCAL ROLE", calls)
        self.assertEqual((self.root / "stdin").read_text(), "SELECT 1;\n")

    def test_query_failure_is_not_clean(self):
        result = self.invoke(AUDIT_EXIT="42")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Policy evidence audit failed: test-phase", result.stderr)
        self.assertNotIn("PASS:", result.stdout)

    def test_nonempty_findings_are_not_clean(self):
        result = self.invoke(AUDIT_OUTPUT="EVIDENCE_JOURNAL_MISMATCH|preview|a|i|e\n")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("EVIDENCE_JOURNAL_MISMATCH", result.stderr)
        self.assertNotIn("PASS:", result.stdout)

    def test_missing_sql_is_not_clean(self):
        (self.root / "ops/sql/policy_evidence_reconciliation.sql").unlink()
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn("PASS:", result.stdout)
        self.assertFalse(self.log.exists())


if __name__ == "__main__":
    unittest.main()
