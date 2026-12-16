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

    def test_campaign_capture_uses_selected_section_and_rejects_duplicate(self):
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, {"ADTECH_SCREENSHOT_DIR": tmp}):
            page = Mock()
            section = page.locator.return_value
            section.screenshot.side_effect = lambda **kwargs: Path(kwargs["path"]).write_bytes(b"fixture")
            evidence.capture(page, "campaign-diverged", "section[aria-labelledby=campaign-title]")
            page.locator.assert_called_once_with("section[aria-labelledby=campaign-title]")
            section.screenshot.assert_called_once()
            page.screenshot.assert_not_called()
            with self.assertRaises(ValueError):
                evidence.capture(page, "campaign-diverged")

    def test_manifest_requires_campaign_images(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            image = b"\x89PNG\r\n\x1a\n" + b"x"*32
            for state in evidence.STATES:
                (root / (state+".png")).write_bytes(image)
            with self.assertRaises(FileNotFoundError):
                evidence.manifest(root)
            for state in evidence.CAMPAIGN_STATES:
                (root / (state+".png")).write_bytes(image)
            with patch.object(evidence.subprocess, "check_output", return_value="test-checkout\n"):
                evidence.manifest(root)
            import json
            receipt=json.loads((root/"manifest.json").read_text())
            self.assertEqual([entry["state"] for entry in receipt["images"]], list(evidence.ALL_STATES))
            self.assertEqual(len(receipt["images"]), 13)
            self.assertEqual({entry["state"] for entry in receipt["images"] if entry["state"].startswith("config-")}, {"config-unavailable", "config-recovered"})
            (root / "config-recovered.png").unlink()
            with self.assertRaises(FileNotFoundError):
                evidence.manifest(root)
            self.assertTrue(all(len(entry["sha256"])==64 for entry in receipt["images"]))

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
