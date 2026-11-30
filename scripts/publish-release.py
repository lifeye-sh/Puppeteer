"""Puppeteer release coordinator. Python 3.10+, stdlib only; never shell=True."""
import argparse
import base64
import contextlib
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
REPO = 'https://github.com/lifeye-sh/Puppeteer'
COMPONENTS = {'server': ('backend/production.Dockerfile', 'backend'), 'web': ('deploy/production/frontend.Dockerfile', 'dist/production'), 'graphics': ('backend/graphics.Dockerfile', 'backend'), 'renderer': ('backend/renderer/Dockerfile', 'backend/renderer')}
STEPS = ['prepare', 'validate', 'build', 'images', 'metadata', 'github', 'release', 'index', 'verify']


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def run(args, cwd=ROOT, input=None, raw_stdout=False):
    executable = shutil.which(args[0])
    require(executable, 'Missing executable: ' + args[0])
    command = [executable, *args[1:]]
    if os.name == 'nt' and args[0] == 'npm':
        cli = Path(executable).parent / 'node_modules/npm/bin/npm-cli.js'
        require(cli.is_file(), 'Cannot locate npm CLI beside npm.cmd')
        command = [shutil.which('node'), str(cli), *args[1:]]
    p = subprocess.run(command, cwd=cwd, input=input, capture_output=True,
                       encoding=None if raw_stdout else 'utf-8', errors=None if raw_stdout else 'replace')
    # Do not print credential helpers, signing paths or arbitrary command output.
    require(p.returncode == 0, 'Command failed: ' + args[0] + ' ' + args[1] + ' (exit ' + str(p.returncode) + ')')
    return p.stdout if raw_stdout else p.stdout.strip()


def write_json(path, value):
    temporary = path.with_suffix('.tmp')
    with temporary.open('w', encoding='utf-8', newline='\n') as f:
        json.dump(value, f, ensure_ascii=False, indent=2)
        f.write('\n'); f.flush(); os.fsync(f.fileno())
    os.replace(temporary, path)


@contextlib.contextmanager
def lock(path):
    with path.open('a+b') as f:
        f.seek(0); f.write(b'1'); f.flush(); f.seek(0)
        try:
            if os.name == 'nt':
                import msvcrt
                msvcrt.locking(f.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl
                fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError:
            raise RuntimeError('Another release process holds the lock') from None
        try:
            yield
        finally:
            if os.name == 'nt':
                f.seek(0); msvcrt.locking(f.fileno(), msvcrt.LK_UNLCK, 1)
            else:
                fcntl.flock(f, fcntl.LOCK_UN)


def request(url, headers=None, data=None, method=None, missing=False):
    req = urllib.request.Request(url, data=data, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(req, timeout=90) as response:
            return response.read()
    except urllib.error.HTTPError as e:
        if missing and e.code == 404:
            return None
        raise RuntimeError('Remote request failed: HTTP ' + str(e.code)) from None


def registry(component, version):
    name = 'cloners/puppeteer-' + component
    token = json.loads(request('https://auth.docker.io/token?service=registry.docker.io&scope=repository:' + name + ':pull'))['token']
    headers = {'Authorization': 'Bearer ' + token, 'Accept': 'application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'}
    url = 'https://registry-1.docker.io/v2/' + name + '/manifests/'
    raw = request(url + version, headers, missing=True)
    if raw is None:
        return None
    digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
    manifest = json.loads(raw)
    if 'manifests' in manifest:
        candidates = [m for m in manifest['manifests'] if m.get('platform', {}).get('os') == 'linux' and m.get('platform', {}).get('architecture') == 'amd64']
        require(len(candidates) == 1, 'Ambiguous image platform')
        child = request(url + candidates[0]['digest'], headers)
        require('sha256:' + hashlib.sha256(child).hexdigest() == candidates[0]['digest'], 'Registry child digest mismatch')
        manifest = json.loads(child)
    return {'digest': digest, 'imageID': manifest['config']['digest']}


class Publisher:
    def __init__(self, args):
        self.args = args
        self.work = ROOT / 'backend/.local/releases' / args.version
        self.tree = self.work / 'source'
        self.path = self.work / 'state.json'
        self.state = json.loads(self.path.read_text(encoding='utf-8')) if self.path.exists() else {'version': args.version, 'minimum': args.min_source, 'steps': [], 'images': {}}
        require(self.state['version'] == args.version and self.state['minimum'] == args.min_source, 'Resume arguments differ from saved release')
        self.headers = {}

    def save(self):
        write_json(self.path, self.state)

    def git(self, *args):
        return run(['git', *args], self.tree)

    def api(self, path, data=None, method=None, missing=False):
        raw = request('https://api.github.com/repos/lifeye-sh/Puppeteer' + path, self.headers, json.dumps(data).encode() if data is not None else None, method, missing)
        return json.loads(raw) if raw else None

    def commit(self, message):
        self.git('add', '--all')
        if self.git('diff', '--cached', '--name-only'):
            self.git('commit', '-m', message)
        return self.git('rev-parse', 'HEAD')

    def preflight(self, persist=True):
        require(not run(['git', 'status', '--porcelain']), 'Commit or stash workspace changes before release')
        require(run(['git', 'remote', 'get-url', 'origin']).removesuffix('.git') == REPO, 'origin must be the Puppeteer repository')
        for name in ['node', 'npm', 'docker']:
            run([name, 'version'] if name == 'go' else [name, '--version'])
        run(['docker', 'info', '--format', '{{.OSType}}'])
        run(['docker', 'buildx', 'version'])
        require(self.args.signing_key.is_file(), 'Signing key file does not exist')
        require(not str(self.args.signing_key).lower().startswith(str(self.tree).lower() + os.sep), 'Signing key must be outside release checkout')
        key = json.loads(self.args.signing_key.read_text(encoding='utf-8'))
        private = base64.b64decode(key['privateKey'], validate=True)
        require(len(private) == 64, 'Invalid Ed25519 signing key')
        trust = json.loads((ROOT / 'backend/internal/platform/systemupdate/trust.json').read_text(encoding='utf-8'))
        require(base64.b64encode(private[32:]).decode() in trust.values(), 'Signing key does not match trusted public keys')
        credential = dict(line.split('=', 1) for line in run(['git', 'credential', 'fill'], input='protocol=https\nhost=github.com\n\n').splitlines() if '=' in line)
        self.headers = {'Authorization': 'Bearer ' + credential['password'], 'Accept': 'application/vnd.github+json', 'Content-Type': 'application/json'}
        require(self.api('')['permissions']['push'], 'GitHub push permission required')
        run(['git', 'fetch', 'origin', 'main'])
        if not self.path.exists():
            require(run(['git', 'rev-parse', 'HEAD']) == run(['git', 'rev-parse', 'origin/main']), 'Publish committed origin/main only')
            require(not run(['git', 'tag', '--list', self.args.version]), 'Local version tag already exists')
            require(not run(['git', 'ls-remote', 'origin', 'refs/tags/' + self.args.version]), 'Version tag already exists')
            require((ROOT / ('deploy/production/' + self.args.version + '.md')).is_file(), 'Write and commit release notes first')
            for c in COMPONENTS:
                require(registry(c, self.args.version) is None, 'Version image already exists: ' + c)
            current = (ROOT / 'VERSION').read_text(encoding='utf-8').strip()
            number = lambda v: tuple(map(int, v[4:].split('.')))
            require(current.startswith('beta') and number(self.args.version) > number(current), 'Target version must exceed current VERSION')
            require((ROOT / ('deploy/production/dockerhub-' + self.args.min_source + '.json')).is_file(), 'Minimum source must have a published image manifest')
            self.state['base'] = run(['git', 'rev-parse', 'HEAD'])
            if persist:
                self.save()

    def go(self, args, signing=False):
        image = 'golang:1.27.3-alpine@sha256:d200d2dd76b03a99b52651fd1325aff7dcd35422c35c01bac56571b0507f3deb'
        command = ['docker', 'run', '--rm', '--platform', 'linux/amd64', '-e', 'CGO_ENABLED=0', '-e', 'GOMAXPROCS=2', '-v', str(self.tree / 'backend') + ':/src', '-v', str(self.work) + ':/release', '-w', '/src']
        if signing:
            command += ['-v', str(self.args.signing_key) + ':/signing/key:ro', '-v', str(self.tree / 'deploy/production/updates') + ':/index']
        run([*command, image, 'go', *args])

    def prepare(self):
        if not self.tree.exists():
            run(['git', 'worktree', 'add', '--detach', str(self.tree), self.state['base']])
        run(['node', 'scripts/version.mjs', '--set', self.args.version], self.tree)
        for name in ['scripts/install.sh', 'scripts/upgrade.sh']:
            p = self.tree / name
            p.write_text(re.sub(r'^version=.*$', 'version=' + self.args.version, p.read_text(encoding='utf-8'), flags=re.M), encoding='utf-8', newline='\n')
        self.state['source'] = self.commit('Prepare ' + self.args.version + ' release')
        self.save()

    def validate(self):
        run(['npm', 'ci'], self.tree)
        run(['npm', 'run', 'release:frontend'], self.tree)
        run(['npm', 'run', 'verify:frontend'], self.tree)
        run(['node', '--experimental-strip-types', '--test', *[str(p.relative_to(self.tree)) for p in sorted((self.tree / 'tests').glob('*.test.mjs'))]], self.tree)
        run(['docker', 'run', '--rm', '--platform', 'linux/amd64', '--network', 'none', '-v', str(self.tree) + ':/src', '-w', '/src', 'python:3.11-slim', 'python', '-m', 'unittest', 'discover', '-s', 'tests', '-p', '*_test.py'])
        self.go(['test', './internal/platform/systemupdate', './internal/platform/hostupgrade', './internal/platform/deploytask'])

    def build(self):
        for c, (recipe, context) in COMPONENTS.items():
            if c in self.state['images']:
                continue
            ref = 'cloners/puppeteer-' + c + ':' + self.args.version
            metadata = self.work / (c + '-build.json')
            run(['docker', 'buildx', 'build', '--platform', 'linux/amd64', '--load', '--metadata-file', str(metadata), '--label', 'org.opencontainers.image.version=' + self.args.version, '--label', 'org.opencontainers.image.revision=' + self.state['source'], '-f', recipe, '-t', ref, context], self.tree)
            result = json.loads(metadata.read_text(encoding='utf-8'))
            config_digest = result.get('containerimage.config.digest')
            if not config_digest:
                # The containerd exporter reports only the OCI index in its metadata.
                # Resolve the exact platform manifest from the completed build record.
                build_ref = result.get('buildx.build.ref', '').split('/')[-1]
                require(re.fullmatch(r'[a-zA-Z0-9_-]+', build_ref), 'Build record unavailable: ' + c)
                manifest = run(['docker', 'buildx', 'history', 'inspect', 'attachment', '--platform', 'linux/amd64', '--type', 'application/vnd.oci.image.manifest.v1+json', build_ref], self.tree)
                config_digest = json.loads(manifest)['config']['digest']
            require(re.fullmatch(r'sha256:[0-9a-f]{64}', config_digest), 'Build did not report its image config digest: ' + c)
            image = json.loads(run(['docker', 'image', 'inspect', ref]))[0]
            require(image['Architecture'] == 'amd64' and image['Os'] == 'linux', 'Invalid image platform')
            self.state['images'][c] = {'imageID': image['Id'], 'configDigest': config_digest, 'reference': ref}
            self.save()

    def images(self):
        for c, image in self.state['images'].items():
            remote = registry(c, self.args.version)
            if remote is None:
                local = json.loads(run(['docker', 'image', 'inspect', image['reference']]))[0]
                require(local['Id'] == image['imageID'], 'Local image changed; refusing publish')
                run(['docker', 'push', image['reference']])
                remote = registry(c, self.args.version)
            require(remote and remote['imageID'] == image.get('configDigest', image['imageID']), 'Existing tag differs; refusing overwrite: ' + c)
            image['digest'] = remote['digest']; self.save()

    def metadata(self):
        meta = json.loads((self.tree / 'deploy/production/source-release.json').read_text(encoding='utf-8'))
        rows = [{'component': c, 'reference': i['reference'], 'digest': i['digest'], 'pinnedReference': 'cloners/puppeteer-' + c + '@' + i['digest']} for c, i in self.state['images'].items()]
        manifest = dict(product='Puppeteer', version=self.args.version, sourceCheckout=self.state['source'], platform='linux/amd64', schemaVersion=meta['schemaVersion'], capabilitiesRevision=meta['capabilitiesRevision'], images=rows)
        write_json(self.tree / ('deploy/production/dockerhub-' + self.args.version + '.json'), manifest)
        p = self.tree / 'scripts/install.sh'; s = p.read_text(encoding='utf-8')
        s = re.sub(r'^revision=.*$', 'revision=' + self.state['source'], s, flags=re.M)
        for row in rows:
            s, count = re.subn(r'^PUPPETEER_' + row['component'].upper() + '_IMAGE=.*$', 'PUPPETEER_' + row['component'].upper() + '_IMAGE=' + row['pinnedReference'], s, flags=re.M)
            require(count == 1, 'Installer image assignment missing')
        p.write_text(s, encoding='utf-8', newline='\n')
        run(['node', 'scripts/version.mjs', '--set', self.args.version], self.tree)
        run(['node', '--test', 'tests/release-metadata.test.mjs'], self.tree)
        self.state['releaseCommit'] = self.commit('Publish ' + self.args.version + ' image metadata')
        self.save()

    def github(self):
        tag = self.git('tag', '--list', self.args.version)
        if not tag:
            self.git('tag', '-a', self.args.version, self.state['releaseCommit'], '-m', 'Puppeteer ' + self.args.version)
        require(self.git('rev-parse', self.args.version + '^{}') == self.state['releaseCommit'], 'Local tag differs')
        self.git('push', '--atomic', 'origin', self.state['releaseCommit'] + ':refs/heads/main', 'refs/tags/' + self.args.version)

    def agent_assets(self):
        name = 'nt-agent-linux-amd64'
        image = self.state['images']['server']
        require(re.fullmatch(r'sha256:[0-9a-f]{64}', image['digest']), 'Server image digest required for Agent export')
        ref = 'cloners/puppeteer-server@' + image['digest']
        path = '/app/' + name
        command = ['docker', 'run', '--rm', '--platform', 'linux/amd64', '--network', 'none', '--read-only', '--entrypoint']
        require(run([*command, path, ref, '--version']) == self.args.version, 'Server image Agent version differs from release')
        size = int(run([*command, 'stat', ref, '-c', '%s', path]))
        require(0 < size <= 128 * 1024 * 1024, 'Agent size exceeds managed update limits')
        content = run([*command, '/bin/cat', ref, path], raw_stdout=True)
        require(len(content) == size, 'Incomplete Agent export from server image')
        checksum = hashlib.sha256(content).hexdigest() + '  ' + name + '\n'
        return [(name, content), (name + '.sha256', checksum.encode('ascii'))]

    def manual_assets(self):
        version = self.args.version
        base = 'puppeteer-' + version + '-manual'
        name = base + '-linux-amd64.tar.gz'
        tool = 'puppeteer-upgrade-queue'
        self.go(['build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w -buildid=', '-o', '/release/' + tool,
                 './cmd/' + tool])
        binary = (self.work / tool).read_bytes()
        # ELF64, little-endian, x86-64. Refuse to ship a binary for the build host.
        require(binary[:6] == b'\x7fELF\x02\x01' and binary[18:20] == b'\x3e\x00', 'Invalid Linux amd64 queue tool')
        script = (self.tree / 'scripts/upgrade.sh').read_text(encoding='utf-8')
        require(re.search(r'^version=' + re.escape(version) + r'$', script, re.M), 'Manual upgrade script version differs')
        instructions = (self.tree / 'scripts/manual-upgrade-README.txt').read_text(encoding='utf-8')
        instructions = instructions.replace('@VERSION@', version).replace('@MIN_SOURCE@', self.args.min_source)
        files = {'README.txt': instructions.encode('utf-8'), 'upgrade-puppeteer.sh': script.encode('utf-8'), tool: binary}
        sums = ''.join(hashlib.sha256(data).hexdigest() + '  ' + path + '\n' for path, data in files.items())
        files['SHA256SUMS'] = sums.encode('ascii')
        archive = io.BytesIO()
        # Fixed file order, ownership, modes and timestamps make retries byte-identical.
        with gzip.GzipFile(fileobj=archive, mode='wb', mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode='w', format=tarfile.USTAR_FORMAT) as bundle:
                for path, data in files.items():
                    entry = tarfile.TarInfo(base + '/' + path)
                    entry.size = len(data)
                    entry.mode = 0o755 if path in (tool, 'upgrade-puppeteer.sh') else 0o644
                    bundle.addfile(entry, io.BytesIO(data))
        content = archive.getvalue()
        checksum = (hashlib.sha256(content).hexdigest() + '  ' + name + '\n').encode('ascii')
        assets = [(name, content), (name + '.sha256', checksum)]
        for path, data in assets:
            (self.work / path).write_bytes(data)
        return assets

    def release(self):
        v = self.args.version
        body = (self.tree / ('deploy/production/' + v + '.md')).read_text(encoding='utf-8')
        from posixpath import normpath
        body = re.sub(r'\[([^\]]+)\]\(([^)]+)\)', lambda m: m[0] if '://' in m[2] or m[2].startswith('#') else '[' + m[1] + '](' + REPO + '/blob/' + v + '/' + normpath('deploy/production/' + m[2]) + ')', body)
        assets = [(name, (self.tree / path).read_bytes()) for name, path in [
            ('dockerhub-' + v + '.json', 'deploy/production/dockerhub-' + v + '.json'),
            ('install-puppeteer.sh', 'scripts/install.sh'), ('upgrade-puppeteer.sh', 'scripts/upgrade.sh')]]
        assets.extend(self.agent_assets())
        assets.extend(self.manual_assets())
        release = self.api('/releases/tags/' + v, missing=True)
        if release is None:
            release = self.api('/releases', dict(tag_name=v, target_commitish=self.state['releaseCommit'], name='Puppeteer ' + v, body=body, prerelease=True, draft=False, make_latest='false'))
        require(release['target_commitish'] == self.state['releaseCommit'] and release['body'] == body, 'Existing GitHub Release differs')
        remote = {a['name']: a for a in self.api('/releases/' + str(release['id']) + '/assets?per_page=100')}
        for name, content in assets:
            asset = remote.get(name)
            if asset is None:
                asset = json.loads(request(release['upload_url'].split('{')[0] + '?name=' + name,
                                           {**self.headers, 'Content-Type': 'application/octet-stream'}, content, 'POST'))
            require(asset.get('name') == name and asset.get('state') == 'uploaded'
                    and asset.get('size') == len(content)
                    and asset.get('digest') == 'sha256:' + hashlib.sha256(content).hexdigest(),
                    'Release asset name, state, size or digest differs: ' + name)
        self.state['publishedAt'] = release['published_at']; self.save()

    def index(self):
        path = self.tree / 'deploy/production/updates/index.json'
        if not self.state.get('indexCommit'):
            # Never replace a concurrently advanced feed/main branch.
            self.git('fetch', 'origin', 'main')
            require(self.git('rev-parse', 'origin/main') == self.state['releaseCommit'], 'main advanced; reconcile release before publishing index')
            prior = json.loads(base64.b64decode(json.loads(path.read_text(encoding='utf-8'))['payload']))
            require(not any(r['version'] == self.args.version for r in prior['releases']), 'Index already modified without completion record; reconcile manually')
            output = self.work / 'catalog.json'
            run(['node', 'scripts/prepare-update-index.mjs', '--version', self.args.version, '--min-source', self.args.min_source, '--sequence', str(prior['sequence'] + 1), '--published-at', self.state['publishedAt'], '--output', str(output)], self.tree)
            catalog = json.loads(output.read_text(encoding='utf-8'))
            catalog['releases'] += [r for r in prior['releases'] if r['version'] != self.args.version]
            write_json(output, catalog)
            self.go(['run', './cmd/puppeteer-release-index', 'sign', '--key', '/signing/key', '--input', '/release/catalog.json', '--output', '/index/index.json'], signing=True)
            verifier = self.tree / 'backend/.local/publish-verify/main.go'
            verifier.parent.mkdir(parents=True, exist_ok=True)
            verifier.write_text('package main\nimport("os";"time";"puppeteer/backend/internal/platform/systemupdate")\nfunc main(){b,e:=os.ReadFile("/index/index.json");if e!=nil{panic("index unavailable")};_,_,e=systemupdate.Verify(b,systemupdate.TrustedKeys(),time.Now(),0,"");if e!=nil{panic("index signature verification failed")}}\n', encoding='utf-8')
            self.go(['run', '.local/publish-verify/main.go'], signing=True)
            self.state['indexCommit'] = self.commit('Publish signed ' + self.args.version + ' update index'); self.save()
        self.git('push', 'origin', self.state['indexCommit'] + ':refs/heads/main')

    def verify(self):
        remote = self.api('/commits/main')['sha']
        require(remote == self.state['indexCommit'], 'Remote main differs from release result')
        # Verify exact committed bytes via GitHub Contents API, avoiding stale CDN caches.
        for path in ['deploy/production/updates/index.json', 'scripts/install.sh', 'scripts/upgrade.sh']:
            value = self.api('/contents/' + path + '?ref=' + remote)
            require(base64.b64decode(value['content']) == (self.tree / path).read_bytes(), 'Published content differs: ' + path)
        for c, i in self.state['images'].items():
            require(registry(c, self.args.version) == {'digest': i['digest'], 'imageID': i.get('configDigest', i['imageID'])}, 'Published image changed')

    def execute(self):
        self.work.mkdir(parents=True, exist_ok=True)
        with lock(self.work.parent / 'publish.lock'):
            self.preflight()
            require(not self.tree.exists() or self.git('rev-parse', 'HEAD') in [self.state.get(k) for k in ['base', 'source', 'releaseCommit', 'indexCommit']], 'Release checkout changed; manual reconciliation required')
            require(not self.tree.exists() or not self.git('status', '--porcelain'), 'Release checkout has uncommitted changes; inspect and reconcile before retry')
            for i, step in enumerate(STEPS, 1):
                if step in self.state['steps']:
                    continue
                print(f'[{i}/{len(STEPS)}] {step}', flush=True)
                getattr(self, step)()
                self.state['steps'].append(step); self.save()
            print('Published ' + REPO + '/releases/tag/' + self.args.version)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--version', required=True)
    p.add_argument('--min-source', required=True)
    p.add_argument('--signing-key', type=Path)
    p.add_argument('--check', action='store_true', help='Check prerequisites without creating a release or publishing')
    p.add_argument('--execute', action='store_true', help='Authorize GitHub and Docker publication; default prints plan only')
    args = p.parse_args()
    for v in [args.version, args.min_source]:
        require(re.fullmatch(r'beta(0|[1-9]\d*)\.(0|[1-9]\d*)', v), 'Only explicit betaMAJOR.MINOR releases are supported')
    number = lambda v: tuple(map(int, v[4:].split('.')))
    require(number(args.min_source) < number(args.version), 'Minimum source must precede target')
    require(not (args.check and args.execute), '--check and --execute are mutually exclusive')
    if not args.execute and not args.check:
        print(json.dumps({'version': args.version, 'minimum': args.min_source, 'steps': STEPS, 'publishes': False}, ensure_ascii=False, indent=2)); return
    require(args.signing_key, '--signing-key is required for execution')
    args.signing_key = args.signing_key.resolve()
    publisher = Publisher(args)
    if args.check:
        publisher.preflight(persist=False)
        print('Preflight passed; no release was published.')
    else:
        publisher.execute()


if __name__ == '__main__':
    try:
        main()
    except Exception as e:
        print('Release stopped: ' + str(e) if isinstance(e, RuntimeError) else 'Release stopped (' + type(e).__name__ + '); inspect local state and environment before resuming.', file=sys.stderr)
        sys.exit(1)
