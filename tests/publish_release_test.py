"""Release guards are exercised with fake remotes; never publishes artifacts."""
import argparse
import contextlib
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import tarfile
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

    def test_registry_config_matches_with_containerd_index_as_local_id(self):
        # containerd can expose a manifest/index ID for local inspection while the
        # registry returns the config digest for the selected platform.
        self.p.state['images'] = {'server': {'imageID': 'sha256:index', 'configDigest': 'sha256:config', 'reference': 'repo:tag'}}
        with patch.object(m, 'registry', return_value={'imageID': 'sha256:config', 'digest': 'sha256:manifest'}), patch.object(m, 'run') as command:
            self.p.images()
            command.assert_not_called()
        self.assertEqual(self.p.state['images']['server']['digest'], 'sha256:manifest')

    def test_build_reads_platform_config_from_containerd_record(self):
        self.p.state['source'] = 'a' * 40
        config_digest = 'sha256:' + 'b' * 64

        def docker(args, cwd=None):
            if args[1:3] == ['buildx', 'build']:
                metadata = Path(args[args.index('--metadata-file') + 1])
                metadata.write_text(json.dumps({'buildx.build.ref': 'desktop/linux/build123'}))
                return ''
            if args[1] == 'image':
                return json.dumps([{'Architecture': 'amd64', 'Os': 'linux', 'Id': 'local-index'}])
            self.assertEqual(args[1:5], ['buildx', 'history', 'inspect', 'attachment'])
            self.assertIn('linux/amd64', args)
            self.assertEqual(args[-1], 'build123')
            return json.dumps({'config': {'digest': config_digest}})

        with patch.object(m, 'COMPONENTS', {'server': ('Dockerfile', '.')}), patch.object(m, 'run', side_effect=docker):
            self.p.build()
        self.assertEqual(self.p.state['images']['server']['configDigest'], config_digest)
        self.assertEqual(self.p.state['images']['server']['imageID'], 'local-index')

    def test_different_remote_config_is_never_overwritten(self):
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

    def test_agent_export_matches_bytes_from_pinned_server(self):
        digest = 'sha256:' + 'a' * 64
        self.p.state['images']['server'] = {'digest': digest}
        name = 'nt-agent-linux-amd64'
        binary = b'\x7fELF\x00\xff\r\n'
        with patch.object(m, 'run', side_effect=[self.args.version, str(len(binary)), binary]) as command:
            assets = dict(self.p.agent_assets())
        for call in command.call_args_list:
            self.assertIn('cloners/puppeteer-server@' + digest, call.args[0])
        self.assertEqual(command.call_args_list[-1].kwargs, {'raw_stdout': True})
        self.assertEqual(assets[name], binary)
        self.assertEqual(assets[name + '.sha256'], (hashlib.sha256(binary).hexdigest() + '  ' + name + '\n').encode())

    def test_agent_export_refuses_version_size_and_partial_copy(self):
        self.p.state['images']['server'] = {'digest': 'sha256:' + 'a' * 64}
        for outputs, message in [
            (['older'], 'version'),
            ([self.args.version, '0'], 'size'),
            ([self.args.version, str((128 << 20) + 1)], 'size'),
            ([self.args.version, '3', b'ab'], 'Incomplete'),
        ]:
            with self.subTest(outputs=outputs), patch.object(m, 'run', side_effect=outputs), self.assertRaisesRegex(RuntimeError, message):
                self.p.agent_assets()

    def test_manual_package_can_be_verified_and_reproduced(self):
        scripts = self.p.tree / 'scripts'
        scripts.mkdir(parents=True)
        (scripts / 'upgrade.sh').write_text('version=' + self.args.version + '\n', encoding='utf-8')
        (scripts / 'manual-upgrade-README.txt').write_text('@MIN_SOURCE@ -> @VERSION@\n', encoding='utf-8')
        tool = 'puppeteer-upgrade-queue'
        (self.p.work / tool).write_bytes(b'\x7fELF\x02\x01' + bytes(12) + b'\x3e\x00')
        with patch.object(self.p, 'go') as build:
            assets = dict(self.p.manual_assets())
            self.assertEqual(assets, dict(self.p.manual_assets()))
            self.assertIn('./cmd/' + tool, build.call_args.args[0])
        base = 'puppeteer-' + self.args.version + '-manual'
        name = base + '-linux-amd64.tar.gz'
        self.assertEqual(assets[name + '.sha256'], (hashlib.sha256(assets[name]).hexdigest() + '  ' + name + '\n').encode())
        with tarfile.open(fileobj=io.BytesIO(assets[name]), mode='r:gz') as bundle:
            files = {m.name.removeprefix(base + '/'): bundle.extractfile(m).read() for m in bundle.getmembers()}
            self.assertEqual(set(files), {tool, 'README.txt', 'upgrade-puppeteer.sh', 'SHA256SUMS'})
            self.assertEqual(bundle.getmember(base + '/' + tool).mode, 0o755)
            self.assertIn(self.args.min_source + ' -> ' + self.args.version, files['README.txt'].decode())
            for line in files['SHA256SUMS'].decode().splitlines():
                digest, path = line.split('  ')
                self.assertEqual(digest, hashlib.sha256(files[path]).hexdigest())
        self.assertTrue((self.p.work / name).read_bytes() == assets[name])

    def test_release_resumes_asset_upload_and_checks_remote_length_and_digest(self):
        version = self.args.version
        self.p.state['releaseCommit'] = 'release-commit'
        files = {'deploy/production/' + version + '.md': 'notes', 'deploy/production/dockerhub-' + version + '.json': '{}',
                 'scripts/install.sh': 'install', 'scripts/upgrade.sh': 'upgrade'}
        for name, content in files.items():
            path = self.p.tree / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content, encoding='utf-8')
        release = {'id': 1, 'target_commitish': 'release-commit', 'body': 'notes',
                   'upload_url': 'https://uploads.github.com/test{?name,label}', 'published_at': 'test'}
        remote = {}
        def api(path, **unused):
            return release if path.startswith('/releases/tags/') else list(remote.values())
        def upload(url, headers, content, method):
            name = url.split('?name=')[1]
            self.assertNotIn(name, remote)
            asset = dict(name=name, state='uploaded', size=len(content), digest='sha256:' + hashlib.sha256(content).hexdigest())
            remote[name] = asset
            return json.dumps(asset).encode()
        binary = 'nt-agent-linux-amd64'
        kit = 'puppeteer-' + version + '-manual-linux-amd64.tar.gz'
        with patch.object(self.p, 'api', side_effect=api), patch.object(self.p, 'agent_assets', return_value=[(binary, b'agent'), (binary + '.sha256', b'hash')]), patch.object(self.p, 'manual_assets', return_value=[(kit, b'kit'), (kit + '.sha256', b'hash')]), patch.object(m, 'request', side_effect=upload) as post:
            self.p.release()
            self.assertEqual(len(remote), 7)
            self.assertIn(binary + '.sha256', remote)
            self.assertIn(kit + '.sha256', remote)
            del remote[binary]
            post.reset_mock()
            self.p.release()
            self.assertEqual(post.call_count, 1)
            self.p.release()
            self.assertEqual(post.call_count, 1)
            for field, value in [('size', 0), ('digest', 'bad')]:
                with self.subTest(field=field), patch.dict(remote[binary], {field: value}), self.assertRaisesRegex(RuntimeError, binary):
                    self.p.release()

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
