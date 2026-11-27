#!/usr/bin/env python3
"""Verify Linux file deployments using isolated Docker and PostgreSQL schemas."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import time

REPO = Path(__file__).resolve().parents[2]
OUTPUT = REPO / ".local/pdr/phase1-lab/file-execution-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"


def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    token = (REPO / ".local/pdr/phase1-lab/lab-token").read_text().strip()
    if not re.fullmatch(r"[0-9a-f]{64}", token):
        raise RuntimeError("Invalid local lab credential")
    env = os.environ.copy()
    env["NT_TEST_DATABASE_URL"] = "postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable"
    common = ["docker", "run", "--rm", "--pull=never", "--memory", "2g", "--cpus", "2",
              "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
              "-v", str(REPO / "backend") + ":/src:ro",
              "-v", "nt-backend-r01_gomod:/go/pkg/mod",
              "-v", "nt-backend-r01_gobuild:/root/.cache/go-build", "-w", "/src"]
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "linux-amd64-file-deployment-api-tls-agent-postgresql", "steps": []}
    checks = [
        ("unit", common + ["--network", "none", GO, "go", "test",
                          "./internal/platform/projectfilejob", "./internal/platform/projectrunner",
                          "./internal/agent", "./internal/modules/connectivity",
                          "./internal/modules/projectrelease", "-count=1", "-timeout=120s"], 150),
        ("integration", common + ["--network", "nt-pdr-phase1-lab_lab", "-e", "NT_TEST_DATABASE_URL", GO,
                                 "go", "test", "./internal/application", "-run", "^TestProjectFile",
                                 "-count=1", "-timeout=240s", "-v"], 270),
        ("vet", common + ["--network", "none", GO, "go", "vet", "./internal/platform/projectfilejob",
                         "./internal/platform/projectrunner", "./internal/agent",
                         "./internal/modules/connectivity", "./internal/modules/projectrelease",
                         "./internal/application"], 150),
    ]
    try:
        for label, command, timeout in checks:
            started = time.monotonic()
            result = subprocess.run(command, cwd=REPO, env=env, text=True, capture_output=True,
                                    encoding="utf-8", errors="replace", timeout=timeout)
            # Never persist a credential even if a future database error includes its URL.
            output = (result.stdout + result.stderr).replace(token, "[REDACTED]")
            (OUTPUT / (label + ".log")).write_text(output, encoding="utf-8")
            report["steps"].append({"name": label, "passed": result.returncode == 0,
                                    "seconds": round(time.monotonic() - started, 3)})
            print(label + ": " + ("passed" if result.returncode == 0 else "FAILED"), flush=True)
            if result.returncode:
                print(output[-5000:], flush=True)
                raise RuntimeError(label + " failed")
        report["status"] = "passed"
    finally:
        if report["status"] == "running":
            report["status"] = "failed"
        (OUTPUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")


if __name__ == "__main__":
    main()
