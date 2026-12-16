import importlib.util
import io
from contextlib import redirect_stdout
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('delivery', ROOT / 'ops/preview/demo_delivery.py')
delivery = importlib.util.module_from_spec(spec)
spec.loader.exec_module(delivery)

class RecoveryTest(unittest.TestCase):
    def test_attempt_identity_is_visible_before_uncertain_authorize_failure(self):
        out = io.StringIO()
        def fail(*args, **kwargs):
            self.assertIn('Auction ID: demo-a / Impression ID: i', out.getvalue())
            raise subprocess.CalledProcessError(1, ['client', 'authorize-race'])
        with patch.object(delivery, 'new_auction', return_value='demo-a'), patch.object(delivery, 'require_env'), patch.object(delivery, 'compose', side_effect=fail), redirect_stdout(out):
            with self.assertRaises(subprocess.CalledProcessError):
                delivery.execute('run', 'adtech-demo-local')

if __name__ == '__main__': unittest.main()
