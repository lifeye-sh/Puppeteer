#!/usr/bin/env python3
"""Verify persisted service runs and TLS deployment in disposable systemd."""
from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import uuid

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("pdr_systemd", HERE / "verify-systemd.py")
lab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)
OUTPUT = lab.REPO / ".local/pdr/phase1-lab/service-api-checks"
lab.OUTPUT = OUTPUT

def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    token = (lab.REPO / ".local/pdr/phase1-lab/lab-token").read_text().strip()
    if not re.fullmatch(r"[0-9a-f]{64}", token):
        raise RuntimeError("Invalid lab credential")
    env = os.environ.copy()
    env["NT_TEST_DATABASE_URL"] = "postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable"
    def capture(args, timeout=120):
        result = subprocess.run(args, cwd=lab.REPO, env=env, capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=timeout)
        result.stdout = result.stdout.replace(token, "[REDACTED]")
        result.stderr = result.stderr.replace(token, "[REDACTED]")
        return result
    lab.capture = capture
    suffix = uuid.uuid4().hex[:16]
    builder, manager = "nt-pdr-service-api-build-" + suffix, "nt-pdr-service-api-check-" + suffix
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running", "steps": [],
              "scope": "postgres-tls-agent-systemd-deployment", "windowsNative": "not-run"}
    try:
        image = lab.step(report, "image", ["docker", "image", "inspect", "puppeteer/deployd-systemd-test:local", "--format", "{{.Id}}"])
        if not re.fullmatch(r"sha256:[0-9a-f]{64}", image):
            raise RuntimeError("Expected local image digest")
        lab.step(report, "database-and-build", ["docker", "run", "--rm", "--pull=never", "--name", builder,
            "--network", "nt-pdr-phase1-lab_lab", "--memory", "2g", "--cpus", "2",
            "-e", "NT_TEST_DATABASE_URL", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
            "-v", str(lab.REPO / "backend") + ":/src:ro", "-v", str(OUTPUT) + ":/checks",
            "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
            "-w", "/src", lab.GO, "sh", "-c",
            "go test ./internal/application -run '^TestProjectServiceRuns' -count=1 -v -timeout=120s && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c ./internal/application -o /checks/application-linux.test"], 240)
        lab.step(report, "start-manager", ["docker", "run", "-d", "--pull=never", "--name", manager,
            "--network", "nt-pdr-phase1-lab_lab", "--cgroupns=private", "--cap-add", "SYS_ADMIN", "--cap-add", "SYS_RESOURCE",
            "--security-opt", "seccomp=unconfined", "--tmpfs", "/run", "--tmpfs", "/run/lock",
            "--tmpfs", "/tmp:rw,exec,nosuid,size=128m", "--memory", "768m", "--cpus", "2", "--pids-limit", "256", image])
        lab.ready(manager)
        lab.step(report, "copy-tests", ["docker", "cp", str(OUTPUT / "application-linux.test"), manager + ":/opt/application-linux.test"])
        lab.step(report, "native-api", ["docker", "exec", "-e", "NT_TEST_DATABASE_URL", "-e", "NT_SERVICEJOB_NATIVE=1",
            manager, "/opt/application-linux.test", "-test.run=^TestProjectServiceNativeTLSDeployment$", "-test.v", "-test.timeout=120s"], 150)
        report["status"] = "passed"
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as exc:
        report["status"] = "failed"
        report["error"] = str(exc).replace(token, "[REDACTED]")
        print(report["error"], flush=True)
    finally:
        for name in (manager, builder):
            capture(["docker", "rm", "-f", name], 30)
        (OUTPUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    return 0 if report["status"] == "passed" else 1

if __name__ == "__main__":
    raise SystemExit(main())
