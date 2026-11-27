"""Sample read-only catalog API. Run with Python 3 and no additional dependencies."""
import hmac
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer

BOOKS = [{"title": "沿河散步", "shelf": "旅行"}, {"title": "庭院四季", "shelf": "自然"}]


class Catalog(BaseHTTPRequestHandler):
    def do_GET(self):
        status = 200
        if self.path == "/health":
            response = {"status": "ok"}
        elif self.path == "/catalog":
            response = {"books": BOOKS}
        elif self.path == "/preview":
            token = os.getenv("CATALOG_PREVIEW_TOKEN", "")
            supplied = self.headers.get("Authorization", "")
            if token and hmac.compare_digest(supplied.encode(), ("Bearer " + token).encode()):
                response = {"stage": os.getenv("SHOP_STAGE"), "unpublished": [{"title": "海边的灯塔"}]}
            else:
                status, response = 403, {"error": "preview access required"}
        else:
            status, response = 404, {"error": "not found"}
        data = json.dumps(response, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", 8086), Catalog).serve_forever()

