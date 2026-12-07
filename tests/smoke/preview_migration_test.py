"""Preflight must reject a changed canonical source migration before any SQL."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
MIGRATION = "0017_source_auction_admission.sql"


class PreviewMigrationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.migrations = self.root / "migrations"
        self.migrations.mkdir()
        for migration in (ROOT / "migrations").glob("*.sql"):
            shutil.copyfile(migration, self.migrations / migration.name)
        self.marker = self.root / "sql-invoked"
        psql = self.root / "psql"
        # No real credentials or SQL execution: any invocation leaves evidence.
        psql.write_text('''#!/bin/sh
migration=seed
while [ "$#" -gt 0 ]; do
    if [ "$1" = "-f" ]; then
        shift
        migration=${1##*/}
        break
    fi
    shift
done
printf '%s\\n' "$migration" >> "$SQL_MARKER"
cat >/dev/null
exit "${SQL_EXIT:-0}"
''')
        psql.chmod(0o700)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}",
                        SQL_MARKER=str(self.marker), POSTGRES_USER="preview-fixture",
                        POSTGRES_DB="preview-fixture")
        for name in ("TRADER", "DELIVERY", "BILLING", "RECLAIMER", "OUTBOX",
                     "HISTORY", "INSTALLER", "VERIFIER", "PROJECTOR", "AUDITOR"):
            self.env[f"ADTECH_{name}_PASSWORD"] = "0" * 64

    def modify_migration(self):
        with (self.migrations / MIGRATION).open("ab") as f:
            f.write(b"\n-- changed canonical migration fixture\n")

    def bootstrap(self):
        # Adapt only the container mount path in a disposable copy. Everything
        # else is the actual product bootstrap, including its ordering.
        script = self.root / "bootstrap.sh"
        script.write_text((ROOT / "ops/preview/bootstrap.sh").read_text()
                          .replace("/migrations/", f"{self.migrations}/"))
        return subprocess.run(["bash", str(script)], cwd=self.root, env=self.env,
                              input=b"", capture_output=True, timeout=15)

    def upgrade(self):
        # The normal upgrade gate should reach SQL only for the canonical file.
        return subprocess.run(["bash", str(ROOT / "tests/postgres/schema17_upgrade_preservation.sh")],
                              cwd=self.root, env=dict(self.env, SQL_EXIT="77"),
                              input=b"", capture_output=True, timeout=15)

    def test_bootstrap_canonical_reaches_sql(self):
        result = self.bootstrap()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.marker.read_text().splitlines(),
                         sorted(p.name for p in self.migrations.glob("*.sql")) + ["seed"])
        self.assertEqual(self.marker.read_text().splitlines()[-2],
                         "0018_auction_admission_resolution.sql")

    def test_bootstrap_modified_fails_before_sql(self):
        self.modify_migration()
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"Canonical source schema17 mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_upgrade_canonical_reaches_sql(self):
        result = self.upgrade()
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertTrue(self.marker.exists())

    def test_upgrade_modified_fails_before_sql(self):
        self.modify_migration()
        result = self.upgrade()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"Canonical source schema17 mismatch", result.stderr)
        self.assertFalse(self.marker.exists())


if __name__ == "__main__":
    unittest.main()
