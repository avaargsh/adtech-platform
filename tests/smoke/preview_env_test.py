"""Check that a disposable preview receives one complete, private .env."""
import os
from pathlib import Path
import re
import stat
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[2] / "ops/preview/init-env.sh"


class PreviewEnvironmentTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}")

    def openssl_fixture(self, body):
        executable = self.root / "openssl"
        executable.write_text("#!/bin/sh\n" + body)
        executable.chmod(0o700)

    def invoke(self):
        return subprocess.run(["sh", str(SCRIPT)], cwd=self.root,
                              env=self.env, capture_output=True, timeout=20)

    def assert_complete(self):
        target = self.root / ".env"
        lines = target.read_text().splitlines()
        self.assertEqual(len(lines), 23)
        self.assertEqual(len({line.split("=", 1)[0] for line in lines}), 23)
        self.assertTrue(all(re.fullmatch(r"ADTECH_[A-Z_]+=[a-f0-9]{64}", line)
                            for line in lines), "malformed preview credential file")
        self.assertEqual(stat.S_IMODE(target.stat().st_mode), 0o600)
        self.assertEqual(list(self.root.glob(".env.tmp.*")), [])
        return target.read_bytes()

    def test_generator_failure_leaves_no_file_and_allows_retry(self):
        self.openssl_fixture("""if [ -e generated ]; then exit 7; fi
touch generated
printf '%064d\n' 0
""")
        self.assertNotEqual(self.invoke().returncode, 0)
        self.assertFalse((self.root / ".env").exists())
        self.assertEqual(list(self.root.glob(".env.tmp.*")), [])
        self.openssl_fixture("printf '%064d\\n' 0\n")
        self.assertEqual(self.invoke().returncode, 0)
        self.assert_complete()

    def test_nonhex_output_is_rejected_without_publication(self):
        self.openssl_fixture("printf '%064d\\n' 0 | tr 0 z\n")
        result = self.invoke()
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.root / ".env").exists())
        self.assertNotIn(b"zzzz", result.stderr)
        self.assertEqual(list(self.root.glob(".env.tmp.*")), [])

    def test_repeat_preserves_the_original(self):
        self.openssl_fixture("printf '%064d\\n' 0\n")
        self.assertEqual(self.invoke().returncode, 0)
        original = self.assert_complete()
        self.openssl_fixture("printf '%064d\\n' 1\n")
        self.assertNotEqual(self.invoke().returncode, 0)
        self.assertTrue(self.assert_complete() == original,
                        "retry replaced the original credential file")

    def test_concurrent_initialization_has_one_complete_winner(self):
        self.openssl_fixture("sleep 0.01\nprintf '%064d\\n' 0\n")
        procs = [subprocess.Popen(["sh", str(SCRIPT)], cwd=self.root, env=self.env,
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                 for _ in range(2)]
        codes = []
        try:
            for proc in procs:
                proc.communicate(timeout=20)
                codes.append(proc.returncode)
        finally:
            for proc in procs:
                if proc.poll() is None:
                    proc.kill()
                    proc.communicate()
        self.assertEqual(sorted(codes), [0, 1])
        self.assert_complete()
