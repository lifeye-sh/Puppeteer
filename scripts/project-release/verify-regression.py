#!/usr/bin/env python3
"""Run project API and shared platform regression against the isolated lab."""
import argparse
from contextlib import ExitStack
from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import time
import uuid

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("pdr_systemd", HERE / "verify-systemd.py")
lab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)
OUTPUT = lab.REPO / ".local/pdr/phase1-lab/regression-checks"
POSTGRES = "postgres:18-alpine@sha256:10a5c69a83035ab5239f5620d708520e8b28f5aa1f2b20143e6024532edadfb5"


def dedicated_database(stack, name):
    network = name + "-network"
    database = name + "-db"
    token = secrets.token_hex(32)
    subprocess.run(["docker", "network", "create", "--internal", network], check=True, stdout=subprocess.DEVNULL)
    stack.callback(subprocess.run, ["docker", "network", "rm", network], stdout=subprocess.DEVNULL)
    subprocess.run(["docker", "run", "-d", "--rm", "--pull=never", "--name", database, "--network", network,
                    "--network-alias", "postgres", "--shm-size", "256m", "--memory", "768m", "--cpus", "2",
                    "--tmpfs", "/var/lib/postgresql:rw,size=1536m", "-e", "POSTGRES_PASSWORD",
                    "-e", "POSTGRES_USER=pdr_lab", "-e", "POSTGRES_DB=pdr_lab", POSTGRES,
                    "-c", "max_locks_per_transaction=512"], check=True, stdout=subprocess.DEVNULL,
                   env={**os.environ, "POSTGRES_PASSWORD": token})
    stack.callback(subprocess.run, ["docker", "stop", database], stdout=subprocess.DEVNULL)
    for _ in range(45):
        ready = subprocess.run(["docker", "exec", database, "pg_isready", "-h", "127.0.0.1",
                                "-U", "pdr_lab", "-d", "pdr_lab"], capture_output=True)
        if ready.returncode == 0:
            return network, token
        time.sleep(1)
    raise RuntimeError("Disposable PostgreSQL did not become ready")

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--report-dir", type=Path, default=OUTPUT, help="directory for the report and redacted log")
    parser.add_argument("--dedicated-db", action="store_true", help="run with a fresh lock table on a private Docker network")
    args = parser.parse_args()
    with ExitStack() as cleanup:
        return verify(args, cleanup)


def verify(args, cleanup):
    report_dir = args.report_dir
    report_dir.mkdir(parents=True, exist_ok=True)
    name = "nt-pdr-regression-" + uuid.uuid4().hex[:16]
    if args.dedicated_db:
        network, token = dedicated_database(cleanup, name)
    else:
        network = "nt-pdr-phase1-lab_lab"
        token = (lab.REPO / ".local/pdr/phase1-lab/lab-token").read_text(encoding="utf-8").strip()
        if not re.fullmatch(r"[0-9a-f]{64}", token):
            raise RuntimeError("Invalid lab credential")
    env = os.environ.copy()
    env["NT_TEST_DATABASE_URL"] = "postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable"
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "project-api-postgresql-and-platform-regression",
              "nativeLifecycle": "separate-verify-services-and-verify-files-reports"}
    try:
        command = ["docker", "run", "--rm", "--pull=never", "--name", name,
            "--network", network, "--memory", "2g", "--cpus", "2",
            "-e", "NT_TEST_DATABASE_URL", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
            "-v", str(lab.REPO / "backend") + ":/src:ro",
            "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
            "-w", "/src", lab.GO, "sh", "-c",
            "go test ./internal/platform/project* ./internal/agent ./internal/modules/connectivity ./internal/modules/projectrelease ./cmd/nt-task-run -count=1 -timeout=240s && go test ./internal/application -run '^TestProject' -count=1 -v -timeout=3600s"]
        print("Running platform and project API regression", flush=True)
        result = subprocess.run(command, cwd=lab.REPO, env=env, capture_output=True,
                                text=True, encoding="utf-8", errors="replace", timeout=4200)
        output = (result.stdout + result.stderr).replace(token, "[REDACTED]")
        (report_dir / "regression.log").write_text(output, encoding="utf-8")
        report["status"] = "passed" if result.returncode == 0 else "failed"
        report["exitCode"] = result.returncode
        report["passedProjectTests"] = len(re.findall(r"^--- PASS: TestProject", output, re.M))
        report["skippedProjectTests"] = len(re.findall(r"^--- SKIP: TestProject", output, re.M))
        if result.returncode:
            print(output[-10000:], flush=True)
    except (OSError, subprocess.TimeoutExpired) as exc:
        report["status"] = "failed"
        report["error"] = str(exc).replace(token, "[REDACTED]")
    finally:
        subprocess.run(["docker", "rm", "-f", name], cwd=lab.REPO, capture_output=True, timeout=30)
        report["finishedAt"] = datetime.now(timezone.utc).isoformat()
        (report_dir / "verification.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
    return 0 if report["status"] == "passed" else 1

if __name__ == "__main__":
    raise SystemExit(main())
