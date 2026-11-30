"""Release guards are exercised with fake remotes; never publishes artifacts."""
import argparse
import contextlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('publisher', Path(__file__).resolve().parents[1] / 'scripts/publish-release.py')
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.patcher = patch.object(m, 'ROOT', self.root)
        self.patcher.start(); self.addCleanup(self.patcher.stop)
        self.args = argparse.Namespace(version='beta0.12', min_source='beta0.11', signing_key=self.root / 'key')
        self.p = m.Publisher(self.args)
        self.p.work.mkdir(parents=True)

    def test_atomic_state_roundtrip_and_changed_arguments_rejected(self):
        self.p.state['steps'] = ['prepare']; self.p.save()
        self.assertEqual(m.Publisher(self.args).state['steps'], ['prepare'])
        self.args.min_source = 'beta0.10'
        with self.assertRaisesRegex(RuntimeError, 'arguments differ'):
            m.Publisher(self.args)
        self.assertFalse(self.p.path.with_suffix('.tmp').exists())

    def test_lock_excludes_concurrent_publish(self):
        with m.lock(self.root / 'lock'):
            with self.assertRaises(RuntimeError):
                with m.lock(self.root / 'lock'):
                    self.fail('double lock')
        with m.lock(self.root / 'lock'):
            pass

    def test_existing_matching_image_resumes_without_push(self):
        self.p.state['images'] = {'server': {'imageID': 'sha256:one', 'reference': 'repo:tag'}}
        with patch.object(m, 'registry', return_value={'imageID': 'sha256:one', 'digest': 'sha256:manifest'}), patch.object(m, 'run') as command:
            self.p.images(); command.assert_not_called()
        self.assertEqual(self.p.state['images']['server']['digest'], 'sha256:manifest')

    def test_foreign_existing_tag_is_never_overwritten(self):
        self.p.state['images'] = {'server': {'imageID': 'sha256:ours', 'reference': 'repo:tag'}}
        with patch.object(m, 'registry', return_value={'imageID': 'sha256:foreign', 'digest': 'sha256:manifest'}), patch.object(m, 'run') as command:
            with self.assertRaisesRegex(RuntimeError, 'refusing overwrite'):
                self.p.images()
            command.assert_not_called()

    def test_changed_local_image_is_never_pushed(self):
        self.p.state['images'] = {'server': {'imageID': 'original', 'reference': 'repo:tag'}}
        with patch.object(m, 'registry', return_value=None), patch.object(m, 'run', return_value='[{"Id":"changed"}]') as command:
            with self.assertRaisesRegex(RuntimeError, 'Local image changed'):
                self.p.images()
            self.assertEqual(command.call_count, 1)

    def test_partial_push_can_resume_without_republishing_success(self):
        self.p.state['images'] = {c: {'imageID': c, 'reference': c + ':tag'} for c in ['server', 'web']}
        remote = {'server': {'imageID': 'server', 'digest': 'server-digest'}}
        pushed = []
        def command(args, *unused, **kwargs):
            if args[1] == 'image':
                return json.dumps([{'Id': args[-1].split(':')[0]}])
            c = args[-1].split(':')[0]; pushed.append(c)
            remote[c] = {'imageID': c, 'digest': c + '-digest'}
            return ''
        with patch.object(m, 'registry', side_effect=lambda c, v: remote.get(c)), patch.object(m, 'run', side_effect=command):
            self.p.images(); self.p.images()
        self.assertEqual(pushed, ['web'])

    def test_phase_order_and_resume(self):
        calls = []
        self.p.preflight = lambda: None
        for step in m.STEPS:
            setattr(self.p, step, lambda step=step: calls.append(step))
        with contextlib.redirect_stdout(io.StringIO()):
            self.p.execute(); self.p.execute()
        self.assertEqual(calls, m.STEPS)
        self.assertLess(calls.index('release'), calls.index('index'))

    def test_failed_phase_not_marked_complete(self):
        self.p.preflight = lambda: None
        self.p.prepare = lambda: None
        self.p.validate = lambda: (_ for _ in ()).throw(RuntimeError('test failure'))
        with contextlib.redirect_stdout(io.StringIO()), self.assertRaisesRegex(RuntimeError, 'test failure'):
            self.p.execute()
        self.assertEqual(json.loads(self.p.path.read_text())['steps'], ['prepare'])

    def test_dry_plan_has_no_side_effects(self):
        with patch('sys.argv', ['publish-release.py', '--version', 'beta0.12', '--min-source', 'beta0.11']), patch.object(m.Publisher, 'execute') as execute, contextlib.redirect_stdout(io.StringIO()) as out:
            m.main()
        execute.assert_not_called()
        self.assertFalse(json.loads(out.getvalue())['publishes'])

    def test_reject_path_and_backward_versions_before_execution(self):
        for version, minimum in [('beta0.11/../../file', 'beta0.10'), ('beta0.11', 'beta0.12'), ('beta0.11', 'beta0.11')]:
            with self.subTest(version=version), patch('sys.argv', ['publish-release.py', '--version', version, '--min-source', minimum]), self.assertRaises(RuntimeError):
                m.main()


if __name__ == '__main__':
    unittest.main()
