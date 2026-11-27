"""Isolated PDR test doubles. Never a production runner or platform attestation."""
import hashlib
import hmac
import io
import json
import os
from pathlib import Path
import re
import socket
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit
import zipfile

ROLE = os.environ.get("PDR_ROLE", "windows")
TOKEN = Path(os.environ.get("PDR_TOKEN_FILE", "/run/secrets/lab-token")).read_text().strip()
STATE = Path(os.environ.get("PDR_STATE", "/state/state.json"))
LOCK = threading.RLock()
COMMIT = "1111111111111111111111111111111111111111"
NAME = re.compile(r"[a-z][a-z0-9-]{0,31}\Z")
REQUEST = re.compile(r"[0-9a-f-]{36}\Z")
FAULTS = {"none", "permission-denied", "file-locked", "health-failed", "timeout-before", "response-lost"}

def archive():
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as z:
        info = zipfile.ZipInfo("sample/index.html", (2026, 1, 1, 0, 0, 0))
        z.writestr(info, b"<h1>PDR fixture v1</h1>\n")
    return out.getvalue()

ARTIFACT = archive()
ARTIFACT_SHA = hashlib.sha256(ARTIFACT).hexdigest()

def load():
    if STATE.exists():
        return json.loads(STATE.read_text())
    return {"resources": {}, "requests": {}, "faults": {}, "builds": {}}

def save(state):
    STATE.parent.mkdir(parents=True, exist_ok=True)
    tmp = STATE.with_suffix(".tmp")
    with tmp.open("w") as f:
        json.dump(state, f, sort_keys=True)
        f.flush()
        os.fsync(f.fileno())
    tmp.replace(STATE)

class Handler(BaseHTTPRequestHandler):
    server_version = "PDR-SIMULATION/1"
    def log_message(self, *_):
        pass  # No headers, query strings, credentials or request bodies in logs.

    def send(self, status, body=None, content_type="application/json", headers=None):
        raw = body if isinstance(body, bytes) else json.dumps(body or {}).encode()
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(raw)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-PDR-Simulation", "true")
        for k, v in (headers or {}).items(): self.send_header(k, v)
        self.end_headers()
        self.wfile.write(raw)

    def authorized(self):
        return hmac.compare_digest(self.headers.get("Authorization", ""), "Bearer " + TOKEN)

    def body(self):
        if self.headers.get("Transfer-Encoding"): raise ValueError("unsupported framing")
        length = int(self.headers.get("Content-Length", "0"))
        if not 0 < length <= 16384: raise ValueError("invalid length")
        result = json.loads(self.rfile.read(length))
        if not isinstance(result, dict): raise ValueError("object required")
        return result

    def do_GET(self):
        path = urlsplit(self.path).path
        if path == "/health":
            return self.send(200, {"ok": True, "role": ROLE, "scope": "simulation-only", "runtimeOS": "linux", "simulated": True})
        if not self.authorized(): return self.send(401, {"error": "unauthorized"})
        with LOCK:
            state = load()
            if path == "/api/state": return self.send(200, {"simulated": True, **state})
            if path.startswith("/api/requests/"):
                result = state["requests"].get(path.rsplit("/", 1)[1])
                return self.send(200 if result else 404, result)
            if ROLE == "github":
                if path in ("/repos/pdr/sample/commits/main", "/repos/pdr/sample/commits/" + COMMIT):
                    return self.send(200, {"sha": COMMIT, "commit": {"message": "SIMULATED immutable sample"}})
                if path == "/repos/pdr/sample/zipball/" + COMMIT:
                    return self.send(200, ARTIFACT, "application/zip", {"X-Artifact-SHA256": ARTIFACT_SHA})
            if ROLE == "jenkins":
                if path == "/crumbIssuer/api/json": return self.send(200, {"crumbRequestField": "Jenkins-Crumb", "crumb": "pdr-simulation"})
                if path == "/job/pdr-sample/api/json": return self.send(200, {"name": "pdr-sample", "builds": [{"number": int(n)} for n in state["builds"]]})
                match = re.fullmatch(r"/queue/item/(\d+)/api/json", path)
                if match and match[1] in state["builds"]: return self.send(200, {"cancelled": False, "executable": {"number": int(match[1]), "url": "http://jenkins:8080/job/pdr-sample/" + match[1] + "/"}})
                match = re.fullmatch(r"/job/pdr-sample/(\d+)/(api/json|consoleText|artifact/app.zip)", path)
                if match and match[1] in state["builds"]:
                    if match[2] == "api/json": return self.send(200, {"number": int(match[1]), "building": False, "result": "SUCCESS", "artifacts": [{"fileName": "app.zip", "relativePath": "app.zip"}]})
                    if match[2] == "consoleText": return self.send(200, b"SIMULATION build complete\n", "text/plain")
                    return self.send(200, ARTIFACT, "application/zip", {"X-Artifact-SHA256": ARTIFACT_SHA})
            self.send(404, {"error": "not_found"})

    def do_POST(self):
        if not self.authorized(): return self.send(401, {"error": "unauthorized"})
        path = urlsplit(self.path).path
        if ROLE == "jenkins" and path == "/job/pdr-sample/build":
            if self.headers.get("Jenkins-Crumb") != "pdr-simulation": return self.send(403, {"error": "crumb_required"})
            with LOCK:
                state=load()
                if len(state["builds"]) >= 100: return self.send(409, {"error": "fixture_capacity"})
                n=str(len(state["builds"])+1); state["builds"][n]={"sha256": ARTIFACT_SHA}; save(state)
            return self.send(201, {"simulated": True}, headers={"Location": "http://jenkins:8080/queue/item/"+n+"/"})
        if ROLE not in ("windows", "linux"): return self.send(404, {"error": "not_found"})
        try:
            value = self.body()
            if path == "/api/faults":
                if set(value)!={"resource", "mode"} or value["mode"] not in FAULTS or not self.resource(value["resource"]): raise ValueError("invalid fault")
                with LOCK:
                    state=load()
                    if len(state["faults"])>=100 and value["resource"] not in state["faults"]: return self.send(409,{"error":"fixture_capacity"})
                    state["faults"][value["resource"]]=value["mode"];save(state)
                return self.send(200,{"simulated":True})
            if path != "/api/commands": return self.send(404,{"error":"not_found"})
            self.handle_command(value)
        except (ValueError, TypeError, KeyError, OverflowError):
            self.send(400,{"error":"invalid_request"})

    def resource(self, value):
        if not isinstance(value,str): return False
        parts=value.split("/")
        allowed=("scm", "iis") if ROLE=="windows" else ("systemd", "compose")
        return len(parts)==2 and parts[0] in allowed and NAME.fullmatch(parts[1]) is not None

    def handle_command(self, value):
        if set(value)-{"requestId","project","resource","action","version","expectedRevision","binding"}: raise ValueError("fields")
        request, project, resource, action = (value[k] for k in ("requestId","project","resource","action"))
        if not isinstance(request,str) or not REQUEST.fullmatch(request) or not isinstance(project,str) or not NAME.fullmatch(project) or not self.resource(resource): raise ValueError("identity")
        if action not in ("deploy","start","stop","rollback","delete"): raise ValueError("action")
        revision=value["expectedRevision"]
        if type(revision) is not int or revision<0: raise ValueError("revision")
        version=value.get("version","")
        if action=="deploy" and (not isinstance(version,str) or not NAME.fullmatch(version)): raise ValueError("version")
        binding=value.get("binding","")
        if not isinstance(binding,str) or (binding and (not resource.startswith("iis/") or not re.fullmatch(r"[a-z0-9.-]+:[0-9]{1,5}",binding) or not 1<=int(binding.rsplit(":",1)[1])<=65535)): raise ValueError("binding")
        digest=hashlib.sha256(json.dumps(value,sort_keys=True).encode()).hexdigest()
        with LOCK:
            state=load(); previous=state["requests"].get(request)
            if previous:
                if previous["digest"]!=digest: return self.send(409,{"error":"idempotency_conflict"})
                return self.send(200,{**previous["result"],"replayed":True})
            if len(state["requests"])>=512: return self.send(409,{"error":"fixture_capacity"})
            current=state["resources"].get(resource)
            if current and current["project"]!=project: return self.send(403,{"error":"resource_owned_by_another_project"})
            if revision!=(current["revision"] if current else 0): return self.send(409,{"error":"stale_revision"})
            if not current and action!="deploy": return self.send(404,{"error":"not_found"})
            fault=state["faults"].pop(resource,"none")
            result={"simulated":True,"scope":"simulation-only","requestId":request,"status":"succeeded","replayed":False}
            if fault in ("permission-denied","file-locked","timeout-before"):
                result.update(status="failed",code=fault)
            elif action=="deploy":
                if resource.startswith("iis/") and not binding: raise ValueError("binding required")
                if binding and any(k!=resource and v.get("binding")==binding for k,v in state["resources"].items()): return self.send(409,{"error":"binding_conflict"})
                if fault=="health-failed": result.update(status="failed",code="health-failed",rolledBack=bool(current))
                else:
                    history=(current["history"]+[current["version"]])[-10:] if current else []
                    state["resources"][resource]={"project":project,"revision":revision+1,"version":version,"state":"running","history":history,"binding":binding}
            elif action=="rollback":
                if not current["history"]: return self.send(409,{"error":"no_previous_version"})
                current["version"]=current["history"].pop(); current["revision"]+=1; current["state"]="running"
            elif action=="delete":
                if current["state"]!="stopped": return self.send(409,{"error":"stop_required"})
                del state["resources"][resource]
            else:
                current["state"]="running" if action=="start" else "stopped";current["revision"]+=1
            result["resource"]=state["resources"].get(resource)
            # JSON copy prevents later mutations from rewriting historical receipts.
            state["requests"][request]={"digest":digest,"result":json.loads(json.dumps(result))};save(state)
        if fault=="response-lost" and result["status"]=="succeeded":
            self.close_connection=True
            try: self.connection.shutdown(socket.SHUT_RDWR)
            except OSError: pass
            self.connection.close();return
        self.send(200,result)

if __name__=="__main__":
    if len(TOKEN)<32: raise RuntimeError("fixture token missing")
    ThreadingHTTPServer(("0.0.0.0",8080),Handler).serve_forever()
