"""Operator wrapper unit tests; subprocess doubles, not database acceptance."""
import importlib.util
from pathlib import Path
import unittest
import tempfile
from unittest.mock import patch, call

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('delivery', ROOT / 'ops/preview/demo_delivery.py')
delivery = importlib.util.module_from_spec(spec)
spec.loader.exec_module(delivery)

class DeliveryTest(unittest.TestCase):
    def test_wrapper_uses_complete_showcase_overlay_for_all_commands(self):
        with patch.object(delivery, 'invoke', return_value='') as run:
            delivery.compose('adtech-demo-local', 'stop', 'console')
            run.assert_called_once_with(
                ['docker', 'compose', '--project-name', 'adtech-demo-local',
                 '--env-file', str(delivery.ENV), '-f', 'compose.yaml',
                 '-f', 'compose.console.yaml', '-f', 'compose.campaign.yaml',
                 'stop', 'console'], capture=False)

    def test_project_boundaries(self):
        for bad in ('', 'prod', 'adtech-demo-', 'adtech-demo-a/b', 'adtech-demo-A', 'adtech-demo-'+'x'*80):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                delivery.project_name('up', bad)
        self.assertEqual(delivery.project_name('up', 'adtech-demo-local'), 'adtech-demo-local')
        with self.assertRaises(ValueError):
            delivery.project_name('test', 'adtech-demo-local')
        self.assertEqual(delivery.project_name('test', 'adtech-preview-test-evidence-local'), 'adtech-preview-test-evidence-local')

    def test_timestamp_canonicalization(self):
        self.assertEqual(delivery.canonical_timestamp('2026-12-16T13:00:00.120000+00:00'), '2026-12-16T13:00:00.12Z')
        self.assertEqual(delivery.canonical_timestamp('2026-12-16T21:00:00+08:00'), '2026-12-16T13:00:00Z')
        for bad in ('2026-12-16T13:00:00', '2026-12-16T13:00:00.1234567Z', 'bad'):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                delivery.canonical_timestamp(bad)

    def test_fresh_up_refuses_existing_resources(self):
        with patch.object(delivery, 'invoke', return_value='existing') as run:
            with self.assertRaises(ValueError):
                delivery.fresh('adtech-demo-local')
            self.assertEqual(run.call_count, 1)

    def test_fresh_checks_all_resource_types(self):
        with patch.object(delivery, 'invoke', return_value='') as run:
            delivery.fresh('adtech-demo-local')
            self.assertEqual(run.call_count, 3)
            self.assertTrue(all('label=com.docker.compose.project=adtech-demo-local' in c.args[0] for c in run.call_args_list))

    def test_checkout_owner_binding(self):
        with tempfile.TemporaryDirectory() as tmp:
            env, owner = Path(tmp)/".env", Path(tmp)/".adtech-demo-project"
            env.write_text("test-only\n"); env.chmod(0o600)
            owner.write_text("adtech-demo-local\n"); owner.chmod(0o600)
            with patch.object(delivery, "ENV", env), patch.object(delivery, "OWNER", owner):
                delivery.require_env("adtech-demo-local")
                with self.assertRaises(ValueError): delivery.require_env("adtech-demo-other")
                owner.chmod(0o644)
                with self.assertRaises(ValueError): delivery.require_env("adtech-demo-local")

    def test_stop_includes_profile_console_and_never_removes_volumes(self):
        with patch.object(delivery, 'compose') as compose, patch.object(delivery, 'require_env'):
            delivery.execute('down', 'adtech-demo-local')
            compose.assert_called_once_with('adtech-demo-local', 'stop', 'console', 'policy', 'reclaimer', 'config', 'dsp', 'db')

    def test_run_uses_existing_signed_client_and_exact_query(self):
        snapshot = {'scope':'synthetic-preview','tenant_id':'preview','found':True,'auction_id':'demo-a','impression_id':'i','reservation':{'state':'reserved'},'authorization':{'issued_at':'2026-12-16T13:00:00.100000+00:00'}}
        with patch.object(delivery, 'compose', side_effect=['12345678-1234-1234-1234-123456789abc', None]) as compose, patch.object(delivery,'read_trade',return_value=snapshot), patch.object(delivery,'new_auction',return_value='demo-a'), patch.object(delivery,'require_env'):
            delivery.execute('run','adtech-demo-local')
            self.assertEqual(compose.call_args_list, [call('adtech-demo-local','run','--rm','-T','--no-deps','client','authorize-race','demo-a',capture=True),call('adtech-demo-local','run','--rm','-T','--no-deps','client','bill','12345678-1234-1234-1234-123456789abc','2026-12-16T13:00:00.1Z','demo-a')])

    def test_run_rejects_mismatched_snapshot(self):
        snapshot = {'scope':'synthetic-preview','tenant_id':'preview','found':True,'auction_id':'other','impression_id':'i','reservation':{'state':'reserved'},'authorization':{'issued_at':'2026-12-16T13:00:00Z'}}
        with patch.object(delivery,'compose',return_value='12345678-1234-1234-1234-123456789abc') as compose, patch.object(delivery,'read_trade',return_value=snapshot), patch.object(delivery,'new_auction',return_value='demo-a'), patch.object(delivery,'require_env'):
            with self.assertRaises(ValueError): delivery.execute('run','adtech-demo-local')
            self.assertEqual(compose.call_count,1)

if __name__ == '__main__': unittest.main()
