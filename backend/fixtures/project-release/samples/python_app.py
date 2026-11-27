import json
from http.server import BaseHTTPRequestHandler, HTTPServer
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        raw=json.dumps({"runtime":"python","version":"v1","scope":"container-sample"}).encode()
        self.send_response(200 if self.path=="/health" else 404);self.send_header("Content-Type","application/json");self.send_header("Content-Length",str(len(raw)));self.end_headers();self.wfile.write(raw)
    def log_message(self,*args): pass
HTTPServer(("0.0.0.0",8080),Handler).serve_forever()
