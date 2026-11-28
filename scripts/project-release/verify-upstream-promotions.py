#!/usr/bin/env python3
"""Verify two upstream CI deliveries against a disposable release-center instance."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time
import uuid


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
POSTGRES = "postgres:18-alpine@sha256:10a5c69a83035ab5239f5620d708520e8b28f5aa1f2b20143e6024532edadfb5"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"


def utc():
    return datetime.now(timezone.utc).isoformat()


def docker(*args, env=None, timeout=90):
    result = subprocess.run(["docker", *args], cwd=ROOT, env=env, capture_output=True,
                            text=True, encoding="utf-8", errors="replace", timeout=timeout)
    if result.returncode:
        raise RuntimeError(f"Docker {args[0]} failed: {result.stderr.strip()[:400]}")
    return result.stdout.strip()


def wait_for_fixture(container, ready_file):
    deadline = time.monotonic() + 240
    while time.monotonic() < deadline:
        if ready_file.is_file():
            try:
                return json.loads(ready_file.read_text(encoding="utf-8"))
            except json.JSONDecodeError:
                pass
        if docker("inspect", "--format", "{{.State.Running}}", container) != "true":
            raise RuntimeError("Release-center fixture exited before publishing its ready record")
        time.sleep(1)
    raise RuntimeError("Timed out waiting for the source release and HTTPS publisher endpoints")


def run_sender(args):
    # Senders handle their own credentials and produce public evidence files.
    subprocess.run(args, cwd=ROOT, check=True, timeout=690)


def check_evidence(output, source):
    paths = {name: output / f"{name}.json" for name in ("github", "jenkins")}
    receipts = {name: json.loads(path.read_text(encoding="utf-8-sig")) for name, path in paths.items()}
    fixture = json.loads((output / "fixture/result.json").read_text(encoding="utf-8"))
    if fixture["artifactSource"] != "supplied-zip" or fixture["artifactSha256"] != source["sha256"] or not fixture["sourceRunId"]:
        raise RuntimeError("The deployed source differs from the upstream release artifact")
    if receipts["jenkins"]["result"] != "SUCCESS" or str(receipts["github"]["runId"]) != str(source["runId"]):
        raise RuntimeError("The two upstream job results did not match the expected builds")
    if receipts["github"]["sha256"] != source["sha256"]:
        raise RuntimeError("GitHub delivery evidence identifies a different artifact")
    for name, evidence in receipts.items():
        target = fixture["publishers"][name]
        sent = evidence["deliveries"]
        if (evidence["deliveryId"] != target["deliveryId"] or evidence["hookId"] != target["hookId"] or len(sent) != 2 or
                [item["replayed"] for item in sent] != [False, True] or
                any(item["planId"] != target["planId"] for item in sent) or not target["planId"]):
            raise RuntimeError(f"{name} job receipts differ from the release-center draft")
        counts = [target[key] for key in ("createdResponses", "drafts", "receipts", "audits", "approvals", "runs")]
        if counts != [1, 1, 1, 1, 0, 0] or target["replayedResponses"] < 1:
            raise RuntimeError(f"{name} release-center audit or side-effect counts differ")
    gh, jenkins = (fixture["publishers"][name] for name in ("github", "jenkins"))
    for key in ("hookId", "unitId", "planId"):
        if gh[key] == jenkins[key]:
            raise RuntimeError(f"Publishers unexpectedly shared a {key}")
    return {"sourceRunId": fixture["sourceRunId"], "sourcePlanId": fixture["sourcePlanId"],
            "artifactSha256": source["sha256"], "gitHubRunId": source["runId"],
            "gitHubRepository": source["repository"], "commit": source["commit"],
            "gitHubArtifactId": source["artifactId"], "gitHubRunAttempt": source["runAttempt"],
            "jenkinsBuild": receipts["jenkins"]["build"], "publishers": fixture["publishers"]}


def verify(input_dir, output, stack):
    source = json.loads((input_dir / "provenance.json").read_text(encoding="utf-8-sig"))
    archive = input_dir / "release.zip"
    if not 0 < archive.stat().st_size <= 32 * 1024 * 1024:
        raise ValueError("Invalid upstream ZIP size")
    if hashlib.sha256(archive.read_bytes()).hexdigest() != source["sha256"]:
        raise ValueError("Upstream ZIP checksum mismatch")
    delivery = str(uuid.UUID(source["deliveryId"]))
    prefix = "nt-pdr12-" + uuid.uuid4().hex[:12]
    label = "io.puppeteer.pdr12.run=" + prefix
    fixture = output / "fixture"
    fixture.mkdir()
    for publisher in ("github", "jenkins"):
        (fixture / publisher).mkdir()
    names = {key: prefix + "-" + key for key in ("data", "ci", "jenkins", "github", "postgres", "control")}
    for network in (names["data"], names["ci"]):
        docker("network", "create", "--internal", "--label", label, network)
        stack.callback(docker, "network", "rm", network)
    for volume in (names["jenkins"], names["github"]):
        docker("volume", "create", "--label", label, volume)
        stack.callback(docker, "volume", "rm", volume)
    password = secrets.token_hex(32)
    db = docker("create", "--pull=never", "--name", names["postgres"], "--label", label,
                "--network", names["data"], "--network-alias", "postgres", "--memory", "1g",
                "--tmpfs", "/var/lib/postgresql:rw,size=512m", "-e", "POSTGRES_PASSWORD", POSTGRES,
                "-c", "max_locks_per_transaction=256", env={**os.environ, "POSTGRES_PASSWORD": password})
    stack.callback(docker, "rm", "-f", "-v", db)
    docker("start", db)
    for _ in range(65):
        if subprocess.run(["docker", "exec", db, "pg_isready", "-q", "-h", "127.0.0.1"],
                          capture_output=True, timeout=10).returncode == 0:
            break
        time.sleep(1)
    else:
        raise RuntimeError("Fixture PostgreSQL did not become ready")
    control = docker("create", "--pull=never", "--name", names["control"], "--label", label,
                     "--network", names["data"], "--memory", "2g", "--cpus", "2",
                     "-e", "NT_TEST_DATABASE_URL", "-e", "NT_PDR12_LIVE=1", "-e", "NT_PDR12_FIXTURE_DIR=/pdr12",
                     "-e", "NT_PDR12_ARTIFACT_FILE=/input/release.zip", "-e", "NT_PDR12_ARTIFACT_SHA256=" + source["sha256"],
                     "-e", "NT_PDR12_GITHUB_DELIVERY_ID=" + delivery, "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
                     "-v", f"{ROOT / 'backend'}:/src:ro", "-v", f"{archive}:/input/release.zip:ro",
                     "-v", f"{fixture}:/pdr12", "-v", names["github"] + ":/pdr12/github",
                     "-v", names["jenkins"] + ":/pdr12/jenkins", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
                     "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-w", "/src", GO, "go", "test", "./internal/application",
                     "-run", "^TestPDR12LivePublishers$", "-count=1", "-v", "-timeout=15m",
                     env={**os.environ, "NT_TEST_DATABASE_URL": f"postgresql://postgres:{password}@postgres:5432/postgres?sslmode=disable"})
    stack.callback(docker, "rm", "-f", "-v", control)
    docker("network", "connect", "--alias", "pdr12-control", names["ci"], control)
    docker("start", control)
    try:
        ready = wait_for_fixture(control, fixture / "ready.json")
        if (ready["artifactSha256"] != source["sha256"] or ready["artifactSource"] != "supplied-zip" or
                ready["publishers"]["github"]["deliveryId"] != delivery):
            raise RuntimeError("Fixture is bound to a different source artifact or GitHub event")
        print("Source release verified. Starting GitHub delivery and Jenkins job.", flush=True)
        with ThreadPoolExecutor(max_workers=2) as executor:
            futures = [
                executor.submit(run_sender, [sys.executable, str(HERE / "verify-github-promotion.py"), "relay",
                                "--input", str(input_dir), "--network", names["ci"], "--seed-volume", names["github"],
                                "--fixture-dir", str(fixture), "--evidence", str(output / "github.json")]),
                executor.submit(run_sender, ["pwsh", "-NoProfile", "-File", str(HERE / "Invoke-JenkinsPromotionAcceptance.ps1"),
                                "-NetworkName", names["ci"], "-SeedVolume", names["jenkins"], "-EvidencePath", str(output / "jenkins.json")]),
            ]
            for future in futures:
                future.result()
        if docker("wait", control, timeout=100) != "0":
            raise RuntimeError("Control-plane assertions failed")
        return check_evidence(output, source)
    finally:
        log = docker("logs", control)
        summary = [line for line in log.splitlines() if line.startswith(("=== RUN", "--- PASS:", "--- FAIL:"))]
        (output / "fixture.log").write_text("\n".join(summary) + "\n", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--input", type=Path, help="resume using collected GitHub release.zip and provenance.json")
    source.add_argument("--request-id", type=uuid.UUID, help="dispatch or resume the managed workflow and wait for its artifact")
    parser.add_argument("--output", required=True, type=Path, help="new directory for public evidence")
    args = parser.parse_args()
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=False)
    report = {"startedAt": utc(), "status": "failed"}
    try:
        if args.request_id is not None:
            input_dir = output / "github-source"
            helper = [sys.executable, str(HERE / "verify-github-promotion.py")]
            subprocess.run([*helper, "trigger", "--request-id", str(args.request_id)],
                           cwd=ROOT, check=True, timeout=180)
            subprocess.run([*helper, "collect", "--request-id", str(args.request_id), "--out", str(input_dir)],
                           cwd=ROOT, check=True, timeout=2050)
        else:
            input_dir = args.input.resolve()
        with ExitStack() as stack:
            report.update(verify(input_dir, output, stack))
        report["status"] = "passed"
        return 0
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError) as exc:
        report["error"] = str(exc)
        print(str(exc), file=sys.stderr)
        return 1
    finally:
        report["finishedAt"] = utc()
        (output / "verification.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
        print(f"Report: {output / 'verification.json'}", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
