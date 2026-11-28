#!/usr/bin/env python3
"""Run the internal Linux foreground-process acceptance checks in Docker."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import uuid

REPO = Path(__file__).resolve().parents[2]
OUTPUT = REPO / ".local/pdr/phase1-lab/process-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"
PYTHON = "python:3.11-slim@sha256:07d4824036af339fa1b6ef769cc99d9c10a141769538b52b3b597c84f7a7b535"
NODE = "node:20-alpine@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293"


def run_step(report, label, args, timeout=180):
    start = time.monotonic()
    print(f"Running {label}", flush=True)
    try:
        result = subprocess.run(args, cwd=REPO, capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=timeout)
        log = result.stdout + result.stderr
        (OUTPUT / f"{label}.log").write_text(log, encoding="utf-8")
        report["steps"].append({"name": label, "passed": result.returncode == 0,
                                "seconds": round(time.monotonic() - start, 3)})
        if result.returncode:
            print(log[-12000:], flush=True)
            raise RuntimeError(f"{label} failed (exit {result.returncode})")
    except (OSError, subprocess.TimeoutExpired) as exc:
        report["steps"].append({"name": label, "passed": False, "error": str(exc)})
        raise RuntimeError(f"{label} could not complete") from exc


def container(report, label, options, image, command):
    name = "nt-pdr-process-check-" + uuid.uuid4().hex[:16]
    try:
        run_step(report, label, ["docker", "run", "--rm", "--pull=never", "--name", name,
                                "--network", "none", *options, image, *command])
    finally:
        # Only this invocation's random-name container; also handles timeouts.
        subprocess.run(["docker", "rm", "-f", name], capture_output=True, timeout=30)


def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "internal-foreground-processes-not-production-deployment",
              "images": {"go": GO, "python": PYTHON, "node": NODE}, "steps": []}
    try:
        build = ["--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
                 "-v", f"{REPO / 'backend'}:/src:ro", "-v", f"{OUTPUT}:/checks",
                 "-v", "nt-backend-r01_gomod:/go/pkg/mod",
                 "-v", "nt-backend-r01_gobuild:/root/.cache/go-build", "-w", "/src"]
        commands = (
            'go test ./internal/platform/projectprocess -run "TestHealth|TestProcessRejectsInvalid" -count=1 -v && '
            'go vet ./internal/platform/projectprocess && '
            'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c ./internal/platform/projectprocess -o /checks/projectprocess-linux.test && '
            'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c ./internal/platform/projectprocess -o /checks/projectprocess-linux-arm64.test && '
            'CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectprocess -o /checks/projectprocess-windows.test.exe'
        )
        container(report, "build-and-root-guards", build, GO, ["sh", "-c", commands])
        runtime = ["--init", "--user", "10001:10001", "--read-only", "--cap-drop", "ALL",
                   "--security-opt", "no-new-privileges:true", "--memory", "512m", "--cpus", "2",
                   "--pids-limit", "96", "--tmpfs", "/tmp:rw,exec,nosuid,size=384m,mode=1777",
                   "-v", f"{OUTPUT}:/checks:ro"]
        container(report, "linux-go-python", [*runtime, "-e", "PDR_TEST_RUNTIME=python"], PYTHON,
                  ["/checks/projectprocess-linux.test", "-test.v", "-test.timeout=120s"])
        container(report, "linux-node", [*runtime, "-e", "PDR_TEST_RUNTIME=node"], NODE,
                  ["/checks/projectprocess-linux.test", "-test.run=^TestExternalRuntimeCandidate$",
                   "-test.v", "-test.timeout=30s"])
        if os.name == "nt":
            run_step(report, "windows-refusal", [str(OUTPUT / "projectprocess-windows.test.exe"),
                                               "-test.run=^TestUnsupportedDoesNotStart$", "-test.v"], 30)
        else:
            report["windowsNative"] = "not-run: Windows host required"
        report["linuxArm64"] = "compiled-only"
        report["status"] = "passed"
        return 0
    except (RuntimeError, subprocess.TimeoutExpired, OSError) as exc:
        report["status"] = "failed"
        report["error"] = str(exc)
        print(str(exc), file=sys.stderr)
        return 1
    finally:
        target = OUTPUT / "verification.json"
        target.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(f"Report: {target}", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
