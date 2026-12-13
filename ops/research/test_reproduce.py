import hashlib
import json
from pathlib import Path
import tempfile
import unittest

from reproduce import collect
from test_frozen_holdouts import fixtures
from frozen_holdouts import HOLDOUT_SEEDS


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / "repo"
        self.root.mkdir()
        self.out = Path(self.temp.name) / "evidence"
        self.calls = []

    def runner(self, command, root):
        self.calls.append(command)
        if command[:2] == ("git", "status"):
            return b""
        if command[:2] == ("git", "rev-parse"):
            return b"abc123\n"
        if command == ("go", "version"):
            return b"go version fixture\n"
        if command[:3] == ("go", "run", "./cmd/openrtb-model-demo"):
            bundle, reports = fixtures()
            if command[3] == "export-frozen":
                return json.dumps(bundle).encode()
            seed = int(command[command.index("-evaluation-seed")+1])
            return json.dumps(reports[HOLDOUT_SEEDS.index(seed)]).encode()
        return b'{"synthetic":true}\n'

    def test_collect_hashes_and_provenance(self):
        result = collect(self.root, self.out, self.runner)
        self.assertEqual(result, json.loads((self.out / "manifest.json").read_text()))
        self.assertEqual(result["commit"], "abc123")
        self.assertEqual(len(result["artifacts"]), 9)
        self.assertEqual(len(json.loads((self.out / "frozen-holdouts.json").read_text())["comparisons"]), 15)
        self.assertEqual(result["artifacts"][-1]["derived_from"], ["frozen-bundle.json"] + [f"frozen-stress-{seed}.json" for seed in HOLDOUT_SEEDS])
        for artifact in result["artifacts"]:
            self.assertEqual(artifact["sha256"], hashlib.sha256((self.out / artifact["file"]).read_bytes()).hexdigest())
        self.assertIn(str(self.out / "rtb.json"), result["artifacts"][2]["command"])
        self.assertEqual(result["artifacts"][0]["sha256"], result["artifacts"][1]["sha256"])

    def test_replay_mismatch_fails_without_manifest(self):
        def runner(command, root):
            data = self.runner(command, root)
            return b'{"different":true}' if len(self.calls) == 5 else data
        with self.assertRaisesRegex(ValueError, "byte-identical"):
            collect(self.root, self.out, runner)
        self.assertFalse((self.out / "manifest.json").exists())

    def test_dirty_checkout_rejected_before_output(self):
        with self.assertRaisesRegex(ValueError, "clean checkout"):
            collect(self.root, self.out, lambda *_: b" M README.md")
        self.assertFalse(self.out.exists())

    def test_existing_output_not_overwritten(self):
        self.out.mkdir()
        (self.out / "manifest.json").write_text("keep")
        with self.assertRaises(FileExistsError):
            collect(self.root, self.out, self.runner)
        self.assertEqual((self.out / "manifest.json").read_text(), "keep")

    def test_invalid_json_fails_without_manifest(self):
        def runner(command, root):
            data = self.runner(command, root)
            return b'[]' if len(self.calls) == 4 else data
        with self.assertRaisesRegex(ValueError, "JSON object"):
            collect(self.root, self.out, runner)
        self.assertFalse((self.out / "manifest.json").exists())

    def test_output_inside_checkout_rejected(self):
        with self.assertRaisesRegex(ValueError, "outside"):
            collect(self.root, self.root / "output", self.runner)
        self.assertEqual(self.calls, [])

    def test_checkout_change_prevents_manifest(self):
        def runner(command, root):
            data = self.runner(command, root)
            return b"newcommit" if command[:2] == ("git", "rev-parse") and self.calls.count(command) == 2 else data
        with self.assertRaisesRegex(ValueError, "changed"):
            collect(self.root, self.out, runner)
        self.assertFalse((self.out / "manifest.json").exists())


if __name__ == "__main__":
    unittest.main()
