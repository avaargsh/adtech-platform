"""Screenshot evidence contract; no Docker or browser dependency."""
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch
import browser_evidence as evidence


class BrowserEvidenceTest(unittest.TestCase):
    def test_no_capture_without_opt_in(self):
        page = Mock()
        with patch.dict(os.environ, {"ADTECH_SCREENSHOT_DIR": ""}):
            evidence.capture(page, "initial")
        page.screenshot.assert_not_called()

    def test_capture_rejects_duplicate_and_unknown_state(self):
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, {"ADTECH_SCREENSHOT_DIR": tmp}):
            page = Mock()
            page.screenshot.side_effect = lambda **kwargs: Path(kwargs["path"]).write_bytes(b"fixture")
            evidence.capture(page, "consumed")
            evidence.capture(page, "recovered")
            with self.assertRaises(ValueError):
                evidence.capture(page, "consumed")
            with self.assertRaises(ValueError):
                evidence.capture(page, "../escape")
            self.assertEqual({p.name for p in Path(tmp).iterdir()}, {"consumed.png", "recovered.png"})

    def test_manifest_rejects_missing_or_invalid_image(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(FileNotFoundError):
                evidence.manifest(tmp)
            (Path(tmp) / "initial.png").write_bytes(b"not a png")
            with self.assertRaises(ValueError):
                evidence.manifest(tmp)
            self.assertFalse((Path(tmp) / "manifest.json").exists())


if __name__ == "__main__":
    unittest.main()
