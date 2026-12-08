"""Preview migration integrity failures must reject before any SQL."""
import hashlib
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
        shutil.copyfile(ROOT / "migrations/SHA256SUMS", self.migrations / "SHA256SUMS")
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
                          .replace("/migrations", str(self.migrations))
                          .replace("/verify-migrations.sh", str(ROOT / "ops/preview/verify-migrations.sh")))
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
                         "0020_source_worker_lease_enforcement.sql")

    def test_missing_source_lease_enforcement_fails_before_sql(self):
        (self.migrations / "0020_source_worker_lease_enforcement.sql").unlink()
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"migration count mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_bootstrap_modified_fails_before_sql(self):
        self.modify_migration()
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"Canonical source schema17 mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_every_source_migration_integrity_before_sql(self):
        for migration in sorted(self.migrations.glob("*.sql")):
            with self.subTest(migration=migration.name):
                original = migration.read_bytes()
                try:
                    migration.write_bytes(original + b"\n-- drift\n")
                    result = self.bootstrap()
                    self.assertNotEqual(result.returncode, 0)
                    diagnostic = (b"Canonical source schema17 mismatch" if migration.name == MIGRATION
                                  else b"source migration checksum mismatch")
                    self.assertIn(diagnostic, result.stderr)
                    self.assertFalse(self.marker.exists())
                finally:
                    migration.write_bytes(original)

    def test_schema17_anchor_survives_matching_manifest_rewrite(self):
        self.modify_migration()
        manifest = self.migrations / "SHA256SUMS"
        digest = hashlib.sha256((self.migrations / MIGRATION).read_bytes()).hexdigest()
        manifest.write_text("\n".join(
            f"{digest}  {MIGRATION}" if line.endswith("  " + MIGRATION) else line
            for line in manifest.read_text().splitlines()) + "\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"Canonical source schema17 mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_missing_manifest_fails_before_sql(self):
        (self.migrations / "SHA256SUMS").unlink()
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum manifest", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_omission_fails_before_sql(self):
        manifest = self.migrations / "SHA256SUMS"
        manifest.write_text("\n".join(manifest.read_text().splitlines()[:-1]) + "\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum count mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_duplicate_fails_before_sql(self):
        manifest = self.migrations / "SHA256SUMS"
        lines = manifest.read_text().splitlines()
        lines[1] = lines[0]
        manifest.write_text("\n".join(lines) + "\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum entry", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_reordered_fails_before_sql(self):
        manifest = self.migrations / "SHA256SUMS"
        lines = manifest.read_text().splitlines()
        lines[0], lines[1] = lines[1], lines[0]
        manifest.write_text("\n".join(lines) + "\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum entry", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_path_traversal_fails_before_sql(self):
        manifest = self.migrations / "SHA256SUMS"
        lines = manifest.read_text().splitlines()
        lines[0] = lines[0].replace("  0001_", "  ../0001_")
        manifest.write_text("\n".join(lines) + "\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum entry", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_invalid_digest_fails_before_sql(self):
        manifest = self.migrations / "SHA256SUMS"
        lines = manifest.read_text().splitlines()
        lines[0] = "g" + lines[0][1:]
        manifest.write_text("\n".join(lines) + "\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum entry", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_nul_suffix_fails_before_sql(self):
        manifest = self.migrations / "SHA256SUMS"
        manifest.write_bytes(manifest.read_bytes().replace(b"\n", b"\x00\n", 1))
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"migration checksum", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_manifest_requires_final_newline(self):
        manifest = self.migrations / "SHA256SUMS"
        manifest.write_bytes(manifest.read_bytes()[:-1])
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"checksum manifest bytes", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_migration_symlink_fails_before_sql(self):
        migration = self.migrations / "0001_budget_reservation.sql"
        destination = self.root / migration.name
        migration.rename(destination)
        migration.symlink_to(destination)
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"invalid preview source migration file", result.stderr)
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



class PreviewConfigLeaseMigrationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.migrations = self.root / "config"
        shutil.copytree(ROOT / "migrations/config", self.migrations)
        self.marker = self.root / "sql-invoked"
        self.seed = self.root / "seed.sql"
        psql = self.root / "psql"
        psql.write_text('''#!/bin/sh
while [ "$#" -gt 0 ]; do
    if [ "$1" = "-f" ]; then
        shift
        printf '%s\\n' "${1##*/}" >> "$SQL_MARKER"
        exit 0
    fi
    shift
done
printf '%s\\n' seed >> "$SQL_MARKER"
cat > "$SEED_SQL"
''')
        psql.chmod(0o700)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}",
                        SQL_MARKER=str(self.marker), SEED_SQL=str(self.seed),
                        POSTGRES_USER="preview-fixture", POSTGRES_DB="preview-fixture")
        for name in ("WRITER", "READER", "PUBLISHER", "CONTROLLER",
                     "RUNTIME_WRITER", "RUNTIME_READER", "ACK", "ACTIVATOR"):
            self.env[f"ADTECH_{name}_PASSWORD"] = "0" * 64

    def bootstrap(self):
        script = self.root / "config-bootstrap.sh"
        script.write_text((ROOT / "ops/preview/config-bootstrap.sh").read_text()
                          .replace("/migrations/config", str(self.migrations))
                          .replace("/verify-migrations.sh", str(ROOT / "ops/preview/verify-migrations.sh")))
        return subprocess.run(["bash", str(script)], cwd=self.root, env=self.env,
                              input=b"", capture_output=True, timeout=15)

    def test_schema9_sequence_and_no_lease_identity(self):
        result = self.bootstrap()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.marker.read_text().splitlines(),
                         sorted(p.name for p in self.migrations.glob("*.sql")) + ["seed"])
        self.assertEqual(self.marker.read_text().splitlines()[-2],
                         "0009_worker_lease_evidence.sql")
        self.assertIn("schema_version=9", self.seed.read_text())
        self.assertNotIn("worker_lease_controller", self.seed.read_text())
        self.assertNotIn("worker_lease_reader", self.seed.read_text())
        self.assertNotIn("worker_lease_evidence", self.seed.read_text())

    def test_missing_lease_migration_fails_before_sql(self):
        (self.migrations / "0008_worker_incarnation_lease.sql").unlink()
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"migration count mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_competing_schema8_fails_before_sql(self):
        (self.migrations / "0008_worker_incarnation_lease.sql").rename(
            self.migrations / "0008_competing.sql")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"Missing required preview config migration", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_missing_evidence_migration_fails_before_sql(self):
        (self.migrations / "0009_worker_lease_evidence.sql").unlink()
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"migration count mismatch", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_every_config_migration_integrity_before_sql(self):
        for migration in sorted(self.migrations.glob("*.sql")):
            with self.subTest(migration=migration.name):
                original = migration.read_bytes()
                try:
                    migration.write_bytes(original + b"\n-- drift\n")
                    result = self.bootstrap()
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn(b"config migration checksum mismatch", result.stderr)
                    self.assertFalse(self.marker.exists())
                finally:
                    migration.write_bytes(original)

    def test_incomplete_credentials_fail_before_sql(self):
        self.env.pop("ADTECH_ACTIVATOR_PASSWORD")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"ADTECH_ACTIVATOR_PASSWORD", result.stderr)
        self.assertFalse(self.marker.exists())


class PreviewConsumerMigrationTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.migrations = self.root / "consumer"
        shutil.copytree(ROOT / "migrations/consumer", self.migrations)
        self.marker = self.root / "sql-invoked"
        psql = self.root / "psql"
        psql.write_text("""#!/bin/sh
printf '%s\n' invoked >> "$SQL_MARKER"
cat >/dev/null
""")
        psql.chmod(0o700)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}",
                        SQL_MARKER=str(self.marker), POSTGRES_USER="preview-fixture",
                        POSTGRES_DB="preview-fixture", ADTECH_INBOX_PASSWORD="0"*64)

    def bootstrap(self):
        script = self.root / "consumer-bootstrap.sh"
        script.write_text((ROOT / "ops/preview/consumer-bootstrap.sh").read_text()
                          .replace("/consumer", str(self.migrations))
                          .replace("/verify-migrations.sh", str(ROOT / "ops/preview/verify-migrations.sh")))
        return subprocess.run(["bash", str(script)], cwd=self.root, env=self.env,
                              input=b"", capture_output=True, timeout=15)

    def test_consumer_canonical_reaches_sql(self):
        result = self.bootstrap()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.marker.read_text().splitlines(), ["invoked", "invoked"])

    def test_modified_consumer_migration_fails_before_sql(self):
        migration = self.migrations / "0001_ledger_inbox.sql"
        migration.write_bytes(migration.read_bytes() + b"\n-- drift\n")
        result = self.bootstrap()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"consumer migration checksum mismatch", result.stderr)
        self.assertFalse(self.marker.exists())


if __name__ == "__main__":
    unittest.main()
