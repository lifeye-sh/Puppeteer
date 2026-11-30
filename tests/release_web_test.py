import http.client
import importlib.util
import json
from pathlib import Path
import tempfile
import threading
import time
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('release_web', Path(__file__).resolve().parents[1] / 'scripts/release-web.py')
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class WebTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        (self.root / 'VERSION').write_text('beta0.11', encoding='utf-8')
        self.root_patch = patch.object(m, 'ROOT', self.root)
        self.root_patch.start()
        self.server = m.make_server(0)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self):
        self.server.shutdown(); self.server.server_close(); self.thread.join()
        self.root_patch.stop(); self.temp.cleanup()

    def call(self, method='GET', path='/api/status', data=None, headers=None):
        h = {'Authorization': 'Bearer ' + self.server.token, 'Origin': 'http://' + self.server.address, 'Content-Type': 'application/json'}
        h.update(headers or {})
        c = http.client.HTTPConnection('127.0.0.1', self.server.server_port, timeout=3)
        c.request(method, path, json.dumps(data) if data is not None else None, h)
        r = c.getresponse(); status, raw = r.status, r.read(); c.close()
        return status, raw

    def payload(self, mode='check'):
        return dict(mode=mode, version='beta0.12', minimum='beta0.11', keyPath=str(self.root / 'key'), confirmed=True)

    def test_html_and_static_assets(self):
        for path, expected in [('/', b'Puppeteer'), ('/app.js', b'textContent'), ('/style.css', b'@media')]:
            status, raw = self.call(path=path)
            self.assertEqual(status, 200); self.assertIn(expected, raw)
        self.assertEqual(self.call(path='/../../VERSION')[0], 404)

    def test_auth_origin_and_host_guards(self):
        for headers, expected in [({'Authorization': ''}, 401), ({'Origin': 'https://evil.example'}, 403), ({'Host': 'evil.example'}, 403)]:
            with patch.object(self.server.console, 'start') as start:
                self.assertEqual(self.call('POST', '/api/jobs', self.payload(), headers)[0], expected)
                start.assert_not_called()
        self.assertEqual(self.call('POST', '/api/jobs', self.payload(), {'Origin': ''})[0], 403)

    def test_status_never_contains_token_or_key(self):
        status, raw = self.call()
        self.assertEqual(status, 200)
        self.assertNotIn(self.server.token.encode(), raw)
        self.assertNotIn(b'keyPath', raw)

    def test_execute_requires_check_and_matching_parameters(self):
        c = self.server.console
        self.assertEqual(self.call('POST', '/api/jobs', self.payload('execute'))[0], 400)
        c.approved = (('beta0.12', 'beta0.11', str(self.root / 'key')), time.monotonic())
        changed = self.payload('execute'); changed['version'] = 'beta0.13'
        self.assertEqual(self.call('POST', '/api/jobs', changed)[0], 400)
        c.approved = (c.approved[0], time.monotonic() - 601)
        self.assertEqual(self.call('POST', '/api/jobs', self.payload('execute'))[0], 400)

    def test_confirmed_execution_uses_worker_once(self):
        c = self.server.console
        c.approved = (('beta0.12', 'beta0.11', str(self.root / 'key')), time.monotonic())
        with patch.object(c, 'worker') as worker:
            self.assertEqual(self.call('POST', '/api/jobs', self.payload('execute'))[0], 202)
            self.assertEqual(self.call('POST', '/api/jobs', self.payload())[0], 400)
            for _ in range(30):
                if worker.called: break
                time.sleep(.01)
            worker.assert_called_once()

    def test_rejects_extra_fields_and_non_object(self):
        data = self.payload(); data['command'] = 'arbitrary'
        self.assertEqual(self.call('POST', '/api/jobs', data)[0], 400)
        self.assertEqual(self.call('POST', '/api/jobs', [1])[0], 400)


if __name__ == '__main__':
    unittest.main()
