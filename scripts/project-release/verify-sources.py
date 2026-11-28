#!/usr/bin/env python3
"""Verify fixed build imports, including real lab Jenkins to a TLS file Agent."""
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import time

REPO = Path(__file__).resolve().parents[2]
OUTPUT = REPO / ".local/pdr/phase1-lab/source-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"


def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    token = (REPO / ".local/pdr/phase1-lab/lab-token").read_text().strip()
    if not re.fullmatch(r"[0-9a-f]{64}", token):
        raise RuntimeError("Invalid lab credential")
    proof = json.loads((REPO / ".local/pdr/phase1-lab/verification.json").read_text())["contracts"]
    env = os.environ.copy()
    env.update(NT_PDR_JENKINS_TOKEN=token, NT_PDR_JENKINS_BUILD=str(proof["jenkinsBuild"]),
               NT_PDR_JENKINS_SHA256=proof["artifactSHA256"],
               NT_TEST_DATABASE_URL="postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable")
    base = ["docker", "run", "--rm", "--pull=never", "--network", "nt-pdr-phase1-lab_lab",
            "--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
            "-e", "NT_TEST_DATABASE_URL", "-e", "NT_PDR_JENKINS_TOKEN",
            "-e", "NT_PDR_JENKINS_BUILD", "-e", "NT_PDR_JENKINS_SHA256",
            "-v", str(REPO / "backend") + ":/src:ro", "-v", "nt-backend-r01_gomod:/go/pkg/mod",
            "-v", "nt-backend-r01_gobuild:/root/.cache/go-build", "-w", "/src", GO]
    checks = [
        ("sources", ["go", "test", "./internal/platform/projectsource", "./internal/application",
                     "-run", "^Test(Source|GitHubArtifact|Jenkins|ProjectSource|ProjectJenkins)", "-count=1", "-timeout=180s", "-v"]),
        ("vet", ["go", "vet", "./internal/platform/projectsource", "./internal/modules/projectrelease", "./internal/application", "./cmd/server"]),
    ]
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "fixed-artifact-import-not-build-submission", "jenkinsBuild": proof["jenkinsBuild"], "steps": []}
    try:
        for label, command in checks:
            started = time.monotonic()
            result = subprocess.run(base + command, cwd=REPO, env=env, capture_output=True, text=True,
                                    encoding="utf-8", errors="replace", timeout=210)
            output = (result.stdout + result.stderr).replace(token, "[REDACTED]")
            (OUTPUT / (label + ".log")).write_text(output, encoding="utf-8")
            report["steps"].append({"name": label, "passed": result.returncode == 0,
                                    "seconds": round(time.monotonic() - started, 3)})
            print(label + ": " + ("passed" if result.returncode == 0 else "FAILED"), flush=True)
            if result.returncode:
                print(output[-6000:], flush=True)
                raise RuntimeError(label + " failed")
        report["status"] = "passed"
    finally:
        if report["status"] == "running":
            report["status"] = "failed"
        (OUTPUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")


if __name__ == "__main__":
    main()
