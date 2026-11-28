#!/usr/bin/env python3
"""Verify configuration template previews against isolated PostgreSQL."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess

REPO = Path(__file__).resolve().parents[2]
OUTPUT = REPO / ".local/pdr/phase1-lab/template-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"

def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    token = (REPO / ".local/pdr/phase1-lab/lab-token").read_text().strip()
    if not re.fullmatch(r"[0-9a-f]{64}", token):
        raise RuntimeError("Invalid lab credential")
    env = os.environ.copy()
    env["NT_TEST_DATABASE_URL"] = "postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable"
    common = ["docker", "run", "--rm", "--pull=never", "--memory", "2g", "--cpus", "2",
              "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
              "-v", str(REPO / "backend") + ":/src:ro",
              "-v", "nt-backend-r01_gomod:/go/pkg/mod",
              "-v", "nt-backend-r01_gobuild:/root/.cache/go-build", "-w", "/src"]
    checks = [
        ("unit", common + ["--network", "none", GO, "go", "test", "./internal/modules/projectrelease", "-run", "^TestRuntimeTemplate", "-count=1"]),
        ("integration", common + ["--network", "nt-pdr-phase1-lab_lab", "-e", "NT_TEST_DATABASE_URL", GO, "go", "test", "./internal/application", "-run", "^TestProject(RuntimeTemplate|AIContext)|^TestR15ReadonlyContext", "-count=1", "-timeout=120s", "-v"]),
    ]
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running", "steps": []}
    try:
        for name, command in checks:
            result = subprocess.run(command, cwd=REPO, env=env, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=150)
            log = (result.stdout + result.stderr).replace(token, "[REDACTED]")
            (OUTPUT / (name + ".log")).write_text(log, encoding="utf-8")
            report["steps"].append({"name": name, "passed": result.returncode == 0})
            print(name + ": " + ("passed" if result.returncode == 0 else "FAILED"), flush=True)
            if result.returncode:
                print(log[-5000:], flush=True)
                raise RuntimeError(name + " failed")
        report["status"] = "passed"
    finally:
        if report["status"] == "running":
            report["status"] = "failed"
        (OUTPUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")

if __name__ == "__main__":
    main()
