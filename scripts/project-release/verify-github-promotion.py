"""Opt-in GitHub Actions acceptance for the fixed Next-Terminal test repository."""

import argparse
import base64
import hashlib
import http.client
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
import zipfile


REPOSITORY = "lifeye-sh/file-manager"
WORKFLOW_ID = 428673344
WORKFLOW_PATH = ".github/workflows/nt-release.yml"
TAG = "nt-pdr-phase1-acceptance-20261124"
COMMIT = "da2746d37519d1c90fc716658902760798fad67d"
ROOT = Path(__file__).resolve().parents[2]
BASE = f"https://api.github.com/repos/{REPOSITORY}"
MAX_ZIP = 64 * 1024 * 1024
PYTHON_IMAGE = "python@sha256:07d4824036af339fa1b6ef769cc99d9c10a141769538b52b3b597c84f7a7b535"


def retry_read(fn):
    for attempt in range(3):
        try:
            return fn()
        except urllib.error.HTTPError as err:
            if err.code not in (429, 500, 502, 503, 504) or attempt == 2:
                raise
            err.close()
        except (urllib.error.URLError, TimeoutError, http.client.IncompleteRead, ConnectionError):
            if attempt == 2:
                raise
        time.sleep(2 ** attempt)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class GitHub:
    def __init__(self):
        # Only GitHub receives this credential. Do not send it to signed download URLs.
        query = f"protocol=https\nhost=github.com\npath={REPOSITORY}.git\n\n"
        proc = subprocess.run(["git", "-c", "credential.interactive=false", "credential", "fill"],
                              input=query, text=True, capture_output=True, timeout=45,
                              env={**os.environ, "GIT_TERMINAL_PROMPT": "0", "GCM_INTERACTIVE": "never"})
        fields = dict(line.split("=", 1) for line in proc.stdout.splitlines() if "=" in line)
        if proc.returncode or fields.get("host") != "github.com" or not fields.get("password"):
            raise RuntimeError("GitHub credential unavailable from Git credential manager")
        self.token = fields["password"]
        self.http = urllib.request.build_opener(NoRedirect)

    def request(self, path, payload=None):
        headers = {"Accept": "application/vnd.github+json",
                   "User-Agent": "Next-Terminal-PDR12-acceptance",
                   "Authorization": f"Bearer {self.token}"}
        data = None
        if payload is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(payload).encode("utf-8")
        req = urllib.request.Request(BASE + path, data=data, headers=headers)
        return self.http.open(req, timeout=30)

    def json(self, path, payload=None):
        def read():
            with self.request(path, payload) as res:
                raw = res.read(4 * 1024 * 1024 + 1)
                if len(raw) > 4 * 1024 * 1024:
                    raise ValueError("GitHub metadata exceeds the response limit")
                return json.loads(raw) if raw else {}
        # A dispatch with a lost response must be observed by request ID.
        return retry_read(read) if payload is None else read()

    def check_pins(self):
        repo = self.json("")
        workflow = self.json(f"/actions/workflows/{WORKFLOW_ID}")
        release = self.json("/releases/tags/" + TAG)
        ref = self.json("/git/ref/tags/" + TAG)["object"]
        if ref["type"] == "tag":
            ref = self.json("/git/tags/" + ref["sha"])["object"]
        content = self.json("/contents/" + WORKFLOW_PATH + "?ref=" + COMMIT)
        template = (ROOT / "backend/internal/platform/projectsource/nt-release.yml").read_bytes()
        remote = base64.b64decode(content["content"])
        if (repo["full_name"] != REPOSITORY or repo["fork"] or
                workflow["id"] != WORKFLOW_ID or workflow["path"] != WORKFLOW_PATH or workflow["state"] != "active" or
                release["immutable"] is not True or release["tag_name"] != TAG or
                ref["type"] != "commit" or ref["sha"] != COMMIT or content["path"] != WORKFLOW_PATH or
                remote.replace(b"\r\n", b"\n") != template.replace(b"\r\n", b"\n")):
            raise ValueError("repository, immutable workflow tag, or managed template mismatch")
        return repo["id"]

    def find(self, request_id):
        title = f"NT release {request_id} {COMMIT}"
        path = f"/actions/workflows/{WORKFLOW_ID}/runs?event=workflow_dispatch&branch={TAG}&head_sha={COMMIT}&per_page=100"
        matches = []
        for page in range(1, 6):
            rows = self.json(path + f"&page={page}")
            matches.extend(r["id"] for r in rows["workflow_runs"] if r["display_title"] == title)
            if len(rows["workflow_runs"]) < 100:
                break
        else:
            raise ValueError("workflow run search exceeded the bounded evidence window")
        if len(matches) > 1:
            raise ValueError("ambiguous workflow dispatch, found duplicate request IDs")
        return matches[0] if matches else None

    def checked_run(self, run_id, request_id, repository_id):
        run = self.json(f"/actions/runs/{run_id}")
        def same_repo(info):
            return info and info["id"] == repository_id and info["full_name"] == REPOSITORY
        if (run["id"] != run_id or not same_repo(run["repository"]) or not same_repo(run["head_repository"]) or
                run["workflow_id"] != WORKFLOW_ID or run["path"] != WORKFLOW_PATH or run["head_sha"] != COMMIT or
                run["head_branch"] != TAG or run["event"] != "workflow_dispatch" or run["run_attempt"] != 1 or
                run["display_title"] != f"NT release {request_id} {COMMIT}"):
            raise ValueError("workflow run identity mismatch")
        if run["status"] == "completed" and run["conclusion"] != "success":
            raise ValueError("workflow completed without a successful build")
        return run["status"] == "completed" and run["conclusion"] == "success"

    def artifact(self, run_id, repository_id):
        data = self.json(f"/actions/runs/{run_id}/artifacts?per_page=100")
        if data["total_count"] != 1 or len(data["artifacts"]) != 1:
            raise ValueError("expected exactly one release artifact")
        item = data["artifacts"][0]
        run = item["workflow_run"]
        if (item["name"] != "release" or item["expired"] or not 0 < item["size_in_bytes"] <= MAX_ZIP or
                not re.fullmatch(r"sha256:[0-9a-f]{64}", item["digest"]) or run["id"] != run_id or
                run["repository_id"] != repository_id or run["head_repository_id"] != repository_id or
                run["head_sha"] != COMMIT or run["head_branch"] != TAG):
            raise ValueError("artifact origin, digest, or bounds mismatch")
        return item

    def download(self, item):
        try:
            self.request(f"/actions/artifacts/{item['id']}/zip").close()
        except urllib.error.HTTPError as err:
            if err.code != 302:
                raise
            url = err.headers.get("Location", "")
            err.close()
        else:
            raise ValueError("GitHub did not return a signed archive redirect")
        target = urllib.parse.urlsplit(url)
        host = target.hostname or ""
        if (target.scheme != "https" or target.username or target.password or target.port not in (None, 443) or
                not (host.endswith(".blob.core.windows.net") or host.endswith(".actions.githubusercontent.com"))):
            raise ValueError("unapproved signed artifact download origin")
        with self.http.open(urllib.request.Request(url), timeout=60) as res:
            data = res.read(MAX_ZIP + 1)
        if len(data) != item["size_in_bytes"] or hashlib.sha256(data).hexdigest() != item["digest"][7:]:
            raise ValueError("downloaded archive size or digest mismatch")
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            if not archive.infolist() or sum(i.file_size for i in archive.infolist()) > MAX_ZIP or archive.testzip():
                raise ValueError("invalid release ZIP")
        return data


def request_uuid(value):
    value = str(value)
    if str(uuid.UUID(value)) != value:
        raise ValueError("a canonical lower-case request UUID is required")
    return value


def trigger(api, request_id):
    api.check_pins()
    run_id = api.find(request_id)
    if not run_id:
        api.json(f"/actions/workflows/{WORKFLOW_ID}/dispatches",
                 {"ref": TAG, "inputs": {"nt_request": request_id, "commit_sha": COMMIT}})
    print(json.dumps({"requestId": request_id, "existingRunId": run_id, "workflowId": WORKFLOW_ID, "commit": COMMIT}))


def collect(api, request_id, out):
    repo_id = api.check_pins()
    deadline = time.monotonic() + 32 * 60
    run_id = None
    while time.monotonic() < deadline:
        run_id = run_id or api.find(request_id)
        if run_id and api.checked_run(run_id, request_id, repo_id):
            break
        time.sleep(8)
    else:
        raise ValueError("workflow did not complete before the acceptance timeout")
    item = api.artifact(run_id, repo_id)
    data = retry_read(lambda: api.download(item))
    receipt = provenance(request_id, run_id, repo_id, item)
    out.mkdir(parents=True, exist_ok=True)
    # Publish the receipt last, so a consumer never gets a receipt before the ZIP.
    (out / "release.zip.tmp").write_bytes(data)
    (out / "release.zip.tmp").replace(out / "release.zip")
    (out / "provenance.json.tmp").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
    (out / "provenance.json.tmp").replace(out / "provenance.json")
    print(json.dumps(receipt))


def provenance(request_id, run_id, repo_id, item):
    delivery = str(uuid.uuid5(uuid.NAMESPACE_URL,
                   f"https://api.github.com/repositories/{repo_id}/actions/workflows/{WORKFLOW_ID}/runs/{run_id}/attempts/1"))
    return {"repository": REPOSITORY, "repositoryId": repo_id, "workflowId": WORKFLOW_ID,
            "workflowPath": WORKFLOW_PATH, "tag": TAG, "commit": COMMIT, "requestId": request_id,
            "runId": run_id, "runAttempt": 1, "artifactId": item["id"], "artifactName": item["name"],
            "sizeBytes": item["size_in_bytes"], "sha256": item["digest"][7:], "deliveryId": delivery}


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def checked_ready(fixture, receipt):
    ready = read_json(fixture / "ready.json")
    publisher = ready["publishers"]["github"]
    if (ready["artifactSource"] != "supplied-zip" or ready["artifactSha256"] != receipt["sha256"] or
            publisher["deliveryId"] != receipt["deliveryId"]):
        raise ValueError("candidate source artifact or GitHub delivery identity mismatch")
    return {key: request_uuid(ready[key]) for key in ("sourcePlanId", "sourceRunId")}, request_uuid(publisher["hookId"])


def internal_delivery(digest, delivery):
    # This process has the candidate network and its one scoped HMAC, never the
    # host Git credential. Reject arbitrary endpoints even in mounted metadata.
    public = {"sha256": digest, "deliveryId": delivery}
    _, hook = checked_ready(Path("/fixture"), public)
    seed = Path("/delivery")
    meta = read_json(seed / "hook.json")
    endpoint = f"https://pdr12-control:18443/api/project-hooks/{hook}/deliver"
    if meta["hookId"] != hook or meta["url"] != endpoint or meta["deliveryId"] != delivery:
        raise ValueError("candidate delivery metadata mismatch")
    secret = (seed / "secret").read_bytes().decode("utf-8")
    sender = Path(__file__).with_name("send-plan-webhook.py")
    deliveries = []
    for _ in range(2):
        sent = subprocess.run([sys.executable, str(sender), endpoint, delivery, "--ca-file", str(seed / "ca.pem")],
                              env={**os.environ, "NT_PLAN_WEBHOOK_SECRET": secret}, capture_output=True, timeout=45)
        if sent.returncode:
            raise ValueError("candidate webhook delivery failed")
        row = json.loads(sent.stdout)
        plan = request_uuid(row["planId"])
        if type(row["replayed"]) is not bool:
            raise ValueError("invalid candidate replay receipt")
        deliveries.append({"planId": plan, "replayed": row["replayed"]})
    if deliveries[0]["planId"] != deliveries[1]["planId"] or not deliveries[1]["replayed"]:
        raise ValueError("duplicate delivery did not resolve to the same draft")
    print(json.dumps(deliveries))


def relay(api, args):
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", args.network) or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", args.seed_volume):
        raise ValueError("invalid Docker network or seed volume name")
    receipt = read_json(args.input / "provenance.json")
    run_id = receipt["runId"]
    request_id = request_uuid(receipt["requestId"])
    repo_id = api.check_pins()
    if type(run_id) is not int or run_id <= 0 or not api.checked_run(run_id, request_id, repo_id):
        raise ValueError("GitHub run was not a matching completed success")
    item = api.artifact(run_id, repo_id)
    if receipt != provenance(request_id, run_id, repo_id, item):
        raise ValueError("collected receipt disagrees with current GitHub API evidence")
    archive = args.input / "release.zip"
    if archive.stat().st_size != item["size_in_bytes"] or hashlib.sha256(archive.read_bytes()).hexdigest() != receipt["sha256"]:
        raise ValueError("candidate ZIP differs from the verified GitHub artifact")
    source, hook = checked_ready(args.fixture_dir, receipt)
    work = Path(__file__).resolve().parent
    command = ["docker", "run", "--rm", "--pull", "never", "--read-only", "--cap-drop", "ALL",
               "--security-opt", "no-new-privileges", "--network", args.network,
               "--mount", f"type=volume,source={args.seed_volume},target=/delivery,readonly",
               "--mount", f"type=bind,source={args.fixture_dir.resolve() / 'ready.json'},target=/fixture/ready.json,readonly",
               "--mount", f"type=bind,source={work},target=/opt/bridge/project-release,readonly",
               PYTHON_IMAGE, "python", "-B", "/opt/bridge/project-release/verify-github-promotion.py",
               "_deliver", receipt["sha256"], receipt["deliveryId"]]
    sent = subprocess.run(command, capture_output=True, timeout=120)
    if sent.returncode:
        # The inner process reports fixed safe errors. Avoid arbitrary Docker output.
        raise ValueError("private candidate relay failed (check fixture readiness, image and network)")
    deliveries = json.loads(sent.stdout)
    evidence = {**receipt, **source, "hookId": hook, "deliveries": deliveries}
    # Re-running a previously successful relay rechecks the remote run and the
    # private endpoint. Keep the original new/replayed receipt pair as evidence.
    if deliveries[0]["replayed"] and args.evidence.is_file():
        previous = read_json(args.evidence)
        first = {"planId": deliveries[0]["planId"], "replayed": False}
        if previous == {**evidence, "deliveries": [first, deliveries[1]]}:
            print(json.dumps(previous))
            return
    if deliveries[0]["replayed"]:
        raise ValueError("draft already consumed without matching original delivery evidence")
    args.evidence.parent.mkdir(parents=True, exist_ok=True)
    temp = args.evidence.with_suffix(args.evidence.suffix + ".tmp")
    temp.write_text(json.dumps(evidence, indent=2) + "\n", encoding="utf-8")
    temp.replace(args.evidence)
    print(json.dumps(evidence))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    t = commands.add_parser("trigger")
    t.add_argument("--request-id", required=True, type=request_uuid)
    c = commands.add_parser("collect")
    c.add_argument("--request-id", required=True, type=request_uuid)
    c.add_argument("--out", required=True, type=Path)
    r = commands.add_parser("relay")
    r.add_argument("--input", required=True, type=Path)
    r.add_argument("--network", required=True)
    r.add_argument("--seed-volume", required=True)
    r.add_argument("--fixture-dir", required=True, type=Path)
    r.add_argument("--evidence", required=True, type=Path)
    private = commands.add_parser("_deliver", help=argparse.SUPPRESS)
    private.add_argument("sha256")
    private.add_argument("delivery_id", type=request_uuid)
    args = parser.parse_args()
    if args.command == "_deliver":
        internal_delivery(args.sha256, args.delivery_id)
        return
    api = GitHub()
    if args.command == "trigger":
        trigger(api, args.request_id)
    elif args.command == "collect":
        collect(api, args.request_id, args.out)
    else:
        relay(api, args)


if __name__ == "__main__":
    try:
        main()
    except urllib.error.HTTPError as exc:
        sys.exit(f"GitHub or delivery HTTP error {exc.code}")
    except (ValueError, RuntimeError, OSError, subprocess.SubprocessError, KeyError, zipfile.BadZipFile) as exc:
        # Network exceptions can contain temporary signed URLs. Never render their values.
        if isinstance(exc, (ValueError, RuntimeError)) and not isinstance(exc, (UnicodeError, json.JSONDecodeError)):
            sys.exit(str(exc))
        sys.exit(f"Verification failed ({type(exc).__name__})")
