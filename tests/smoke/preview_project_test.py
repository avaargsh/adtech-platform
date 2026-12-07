"""A disposable Compose smoke must fail closed before any build or cleanup."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[2] / "tests/smoke/compose_preview.sh"
INVENTORY = ("containers", "volumes", "networks")


class PreviewProjectTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.log = self.root / "docker.calls"
        docker = self.root / "docker"
        docker.write_text("""#!/bin/sh
printf '%s\\n' "$*" >> "$DOCKER_CALLS"
case "$1 $2" in
    'ps -aq') kind=containers ;;
    'volume ls') kind=volumes ;;
    'network ls') kind=networks ;;
    'compose build') exit 37 ;;
    'compose '*) exit 0 ;;
    *) exit 99 ;;
esac
case "$kind" in
    "$FAIL_INVENTORY") exit 41 ;;
    "$EXISTING_INVENTORY") printf 'existing-id\\n' ;;
esac
""")
        docker.chmod(0o700)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}",
                        DOCKER_CALLS=str(self.log),
                        COMPOSE_PROJECT_NAME="adtech-preview-test-fixture",
                        FAIL_INVENTORY="", EXISTING_INVENTORY="")

    def invoke(self, **overrides):
        self.log.unlink(missing_ok=True)
        result = subprocess.run(["bash", str(SCRIPT)], cwd=self.root,
                                env=dict(self.env, **overrides),
                                capture_output=True, text=True, timeout=10)
        calls = self.log.read_text().splitlines() if self.log.exists() else []
        return result, calls

    def assert_no_compose(self, calls):
        self.assertFalse(any(call.startswith("compose ") for call in calls), calls)

    def test_failed_inventory_never_builds_or_cleans_up(self):
        for kind in INVENTORY:
            with self.subTest(kind=kind):
                result, calls = self.invoke(FAIL_INVENTORY=kind)
                self.assertNotEqual(result.returncode, 0)
                self.assert_no_compose(calls)
                self.assertIn(f"{kind} inventory failed", result.stderr)

    def test_existing_resources_never_build_or_clean_up(self):
        for kind in INVENTORY:
            with self.subTest(kind=kind):
                result, calls = self.invoke(EXISTING_INVENTORY=kind)
                self.assertNotEqual(result.returncode, 0)
                self.assert_no_compose(calls)
                self.assertIn("Refusing existing Compose project", result.stderr)

    def test_non_disposable_project_never_calls_docker(self):
        result, calls = self.invoke(COMPOSE_PROJECT_NAME="adtech-production")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(calls, [])

    def test_verified_empty_project_allows_build_and_failure_cleanup(self):
        result, calls = self.invoke()
        self.assertEqual(result.returncode, 37)
        self.assertEqual([call.split()[0] for call in calls[:3]],
                         ["ps", "volume", "network"])
        self.assertIn("compose build dsp", calls)
        self.assertTrue(any(" down -v --remove-orphans" in call for call in calls), calls)


if __name__ == "__main__":
    unittest.main()
