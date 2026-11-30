"""Loopback-only web console for the release coordinator (Python 3.10+)."""
import argparse
from collections import deque
import hmac
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import threading
import time
import webbrowser

ROOT = Path(__file__).resolve().parents[1]
WEB = Path(__file__).resolve().parent / 'release-web'
VERSION = re.compile(r'beta(0|[1-9]\d*)\.(0|[1-9]\d*)\Z')


class Console:
    def __init__(self):
        self.mutex = threading.Lock()
        self.job = None
        self.logs = deque(maxlen=200)
        self.approved = None

    def snapshot(self):
        with self.mutex:
            job = dict(self.job) if self.job else None
            logs = list(self.logs)
        history = []
        directory = ROOT / 'backend/.local/releases'
        if directory.exists():
            for folder in directory.iterdir():
                if not VERSION.fullmatch(folder.name) or folder.is_symlink():
                    continue
                path = folder / 'state.json'
                if not path.is_file() or path.is_symlink() or path.stat().st_size > 1024 * 1024:
                    continue
                try:
                    state = json.loads(path.read_text(encoding='utf-8'))
                    history.append({'version': folder.name, 'minimum': state.get('minimum'), 'steps': state.get('steps', []), 'updated': path.stat().st_mtime})
                except (ValueError, OSError):
                    history.append({'version': folder.name, 'error': '发布记录不可读取，请核查本机状态文件', 'updated': path.stat().st_mtime})
        history.sort(key=lambda x: x['updated'], reverse=True)
        return {'job': job, 'logs': logs, 'history': history[:30], 'currentVersion': (ROOT / 'VERSION').read_text(encoding='utf-8').strip()}

    def start(self, data):
        if set(data) - {'mode', 'version', 'minimum', 'keyPath', 'confirmed'}:
            raise ValueError('请求包含不支持的字段')
        mode, version, minimum, key = (data.get(k) for k in ['mode', 'version', 'minimum', 'keyPath'])
        if mode not in ['check', 'execute'] or not all(isinstance(x, str) for x in [version, minimum, key]):
            raise ValueError('请填写版本、最低来源和本机私钥路径')
        if not VERSION.fullmatch(version) or not VERSION.fullmatch(minimum):
            raise ValueError('版本格式须为 beta主版本.次版本')
        if tuple(map(int, version[4:].split('.'))) <= tuple(map(int, minimum[4:].split('.'))):
            raise ValueError('目标版本必须高于最低来源版本')
        if not key.strip() or len(key) > 4096 or '\x00' in key:
            raise ValueError('私钥路径无效')
        key = str(Path(key).expanduser().resolve())
        fingerprint = (version, minimum, key)
        with self.mutex:
            if self.job and self.job['status'] == 'running':
                raise ValueError('已有任务正在运行，请等待完成')
            if mode == 'execute' and (data.get('confirmed') is not True or not self.approved or self.approved[0] != fingerprint or time.monotonic() - self.approved[1] > 600):
                raise ValueError('请先通过同一组参数的预检，并明确确认发布；预检有效期为 10 分钟')
            self.approved = None
            self.logs.clear()
            self.job = {'id': secrets.token_hex(8), 'mode': mode, 'version': version, 'minimum': minimum, 'status': 'running', 'started': time.time(), 'stage': 'preflight'}
            threading.Thread(target=self.worker, args=(fingerprint, mode), daemon=True).start()
            return self.job['id']

    def worker(self, fingerprint, mode):
        version, minimum, key = fingerprint
        command = [sys.executable, '-u', str(ROOT / 'scripts/publish-release.py'), '--version', version, '--min-source', minimum, '--signing-key', key, '--' + mode]
        result = -1
        try:
            process = subprocess.Popen(command, cwd=ROOT, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, encoding='utf-8', errors='replace', env={**os.environ, 'PYTHONUTF8': '1', 'GIT_TERMINAL_PROMPT': '0'}, creationflags=subprocess.CREATE_NO_WINDOW if os.name == 'nt' else 0)
            for line in process.stdout:
                line = line.strip().replace(key, '[私钥路径]')[:2000]
                line = line.replace('Commit or stash workspace changes before release', '工作区有未提交修改，请先提交或暂存后重新预检')
                with self.mutex:
                    self.logs.append(line)
                    match = re.match(r'\[\d+/\d+\] (\w+)', line)
                    if match:
                        self.job['stage'] = match[1]
            result = process.wait()
            process.stdout.close()
        except Exception:
            with self.mutex:
                self.logs.append('无法运行发布进程，请检查 Python、文件权限及发布工具是否存在')
        finally:
            with self.mutex:
                self.job.update(status='succeeded' if result == 0 else 'failed', finished=time.time(), exitCode=result)
                if result == 0 and mode == 'check':
                    self.approved = (fingerprint, time.monotonic())


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def respond(self, status, value, kind='application/json; charset=utf-8'):
        raw = json.dumps(value, ensure_ascii=False).encode() if kind.startswith('application/json') else value
        self.send_response(status)
        for key, val in {'Content-Type': kind, 'Content-Length': str(len(raw)), 'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Content-Security-Policy': "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"}.items():
            self.send_header(key, val)
        self.end_headers()
        self.wfile.write(raw)

    def guard(self, api=False):
        if self.headers.get('Host') != self.server.address:
            self.respond(403, {'error': 'Host 不匹配'}); return False
        origin = self.headers.get('Origin')
        if origin and origin != 'http://' + self.server.address:
            self.respond(403, {'error': '不接受其他网站的请求'}); return False
        if api and not hmac.compare_digest(self.headers.get('Authorization', ''), 'Bearer ' + self.server.token):
            self.respond(401, {'error': '请使用启动时提供的专用链接打开页面'}); return False
        return True

    def do_GET(self):
        if not self.guard(self.path.startswith('/api/')):
            return
        if self.path == '/api/status':
            self.respond(200, self.server.console.snapshot()); return
        files = {'/favicon.svg': ('favicon.svg', 'image/svg+xml'), '/': ('index.html', 'text/html; charset=utf-8'), '/app.js': ('app.js', 'text/javascript; charset=utf-8'), '/style.css': ('style.css', 'text/css; charset=utf-8')}
        if self.path not in files:
            self.respond(404, {'error': '不存在的入口'}); return
        name, kind = files[self.path]
        self.respond(200, (WEB / name).read_bytes(), kind)

    def do_POST(self):
        if not self.guard(True):
            return
        if self.headers.get('Origin') != 'http://' + self.server.address:
            self.respond(403, {'error': '缺少本机页面来源'}); return
        if self.path != '/api/jobs':
            self.respond(404, {'error': '不存在的入口'}); return
        try:
            size = int(self.headers.get('Content-Length', '0'))
            if not 0 < size <= 8192 or self.headers.get_content_type() != 'application/json':
                raise ValueError('请求格式无效')
            data = json.loads(self.rfile.read(size))
            if not isinstance(data, dict):
                raise ValueError('请求格式无效')
            self.respond(202, {'id': self.server.console.start(data)})
        except (ValueError, TypeError):
            self.respond(400, {'error': str(sys.exc_info()[1])[:300]})


def make_server(port=18761):
    server = ThreadingHTTPServer(('127.0.0.1', port), Handler)
    server.address = '127.0.0.1:' + str(server.server_port)
    server.token = secrets.token_urlsafe(32)
    server.console = Console()
    return server


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--port', type=int, default=18761)
    parser.add_argument('--no-browser', action='store_true')
    args = parser.parse_args()
    server = make_server(args.port)
    url = 'http://' + server.address + '/#token=' + server.token
    print('Puppeteer 发布控制台（仅本机访问）：' + url, flush=True)
    print('关闭页面不会停止任务；请在发布结束后再关闭此进程。', flush=True)
    if not args.no_browser:
        webbrowser.open(url)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == '__main__':
    main()
