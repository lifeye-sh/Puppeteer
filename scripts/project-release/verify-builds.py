#!/usr/bin/env python3
"""Run durable build/API checks against only the isolated PDR PostgreSQL/Jenkins."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import time

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / ".local/pdr/phase1-lab/build-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"


def main():
    OUT.mkdir(parents=True, exist_ok=True)
    token = (ROOT / ".local/pdr/phase1-lab/lab-token").read_text().strip()
    if not re.fullmatch("[0-9a-f]{64}", token):
        raise RuntimeError("Invalid isolated lab credential")
    proof = json.loads((ROOT / ".local/pdr/phase1-lab/verification.json").read_text())["contracts"]
    env = os.environ.copy()
    env.update(NT_PDR_JENKINS_TOKEN=token, NT_PDR_JENKINS_SHA256=proof["artifactSHA256"],
               NT_TEST_DATABASE_URL="postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable")
    base = ["docker", "run", "--rm", "--pull=never", "--network", "nt-pdr-phase1-lab_lab",
            "--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
            "-e", "NT_TEST_DATABASE_URL", "-e", "NT_PDR_JENKINS_TOKEN", "-e", "NT_PDR_JENKINS_SHA256",
            "-v", str(ROOT / "backend") + ":/src:ro", "-v", "nt-backend-r01_gomod:/go/pkg/mod",
            "-v", "nt-backend-r01_gobuild:/root/.cache/go-build", "-w", "/src", GO]
    report = {"status": "running", "createdAt": datetime.now(timezone.utc).isoformat(), "steps": []}
    try:
        for name, command in [
            ("builds", ["go", "test", "./internal/platform/projectsource", "./internal/application",
                        "-run", "^Test(JenkinsBuild|ProjectBuild|ProjectJenkinsBuild|GitHub|ProjectGitHub)", "-count=1", "-timeout=240s", "-v"]),
            ("vet", ["go", "vet", "./internal/platform/projectsource", "./internal/modules/projectrelease", "./internal/application"]),
        ]:
            start = time.monotonic()
            result = subprocess.run(base + command, cwd=ROOT, env=env, capture_output=True,
                                    text=True, encoding="utf-8", errors="replace", timeout=270)
            output = (result.stdout + result.stderr).replace(token, "[REDACTED]")
            (OUT / (name + ".log")).write_text(output, encoding="utf-8")
            report["steps"].append({"name": name, "passed": result.returncode == 0, "seconds": round(time.monotonic() - start, 3)})
            print(name + ": " + ("passed" if result.returncode == 0 else "FAILED"), flush=True)
            if result.returncode:
                print(output[-6000:], flush=True)
                raise RuntimeError(name + " failed")
        report["status"] = "passed"
    finally:
        if report["status"] == "running":
            report["status"] = "failed"
        (OUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")


if __name__ == "__main__":
    main()
