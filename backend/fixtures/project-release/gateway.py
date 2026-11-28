"""Fixed-destination TCP gateway; only this container has a host-facing network."""
import selectors
import socket
import socketserver
import threading
from http.server import BaseHTTPRequestHandler,HTTPServer

TARGETS={8080:('jenkins-real',8080),8081:('github',8080),8082:('windows',8080),8083:('linux',8080),8084:('jenkins',8080),8085:('python-app',8080),8086:('node-app',8080),8087:('go-app',8080),5432:('postgres',5432)}
SLOTS=threading.BoundedSemaphore(48)
class Forward(socketserver.BaseRequestHandler):
    def handle(self):
        if not SLOTS.acquire(False):return
        try:
            with socket.create_connection(TARGETS[self.server.server_address[1]],timeout=5) as upstream, selectors.DefaultSelector() as poll:
                upstream.settimeout(10);self.request.settimeout(10)
                poll.register(self.request,selectors.EVENT_READ,upstream);poll.register(upstream,selectors.EVENT_READ,self.request)
                while True:
                    events=poll.select(60)
                    if not events:return
                    for event,_ in events:
                        data=event.fileobj.recv(65536)
                        if not data:return
                        event.data.sendall(data)
        except OSError:pass
        finally:SLOTS.release()
class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address=True
    daemon_threads=True
class Health(BaseHTTPRequestHandler):
    def do_GET(self):
        body=b'{"scope":"fixed-destination-lab-gateway"}'
        self.send_response(200);self.send_header('Content-Length',str(len(body)));self.end_headers();self.wfile.write(body)
    def log_message(self,*args):pass
for port in TARGETS:
    server=Server(('0.0.0.0',port),Forward)
    threading.Thread(target=server.serve_forever,daemon=True).start()
HTTPServer(('0.0.0.0',9000),Health).serve_forever()
