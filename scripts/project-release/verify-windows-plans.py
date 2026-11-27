#!/usr/bin/env python3
"""Verify Windows plan mapping and authorized API checks in the PostgreSQL lab."""
from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import time
import uuid

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("pdr_plan_lab", HERE / "verify-systemd.py")
lab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)
OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-plan-checks"


def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    token = (lab.REPO / ".local/pdr/phase1-lab/lab-token").read_text(encoding="utf-8").strip()
    if not re.fullmatch(r"[0-9a-f]{64}", token):
        raise RuntimeError("Invalid lab credential")
    env = os.environ.copy()
    env["NT_TEST_DATABASE_URL"] = "postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable"
    name = "nt-pdr-windows-plans-" + uuid.uuid4().hex[:16]
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running", "steps": [],
              "scope": "windows-plan-compatibility-and-request-compilation-not-deployment"}
    container_id = None

    def run(label, args, timeout=60):
        print("Running " + label, flush=True)
        started = time.monotonic()
        result = subprocess.run(args, cwd=lab.REPO, env=env, capture_output=True, text=True,
                                encoding="utf-8", errors="replace", timeout=timeout)
        output = (result.stdout + result.stderr).replace(token, "[REDACTED]")
        (OUTPUT / (label + ".log")).write_text(output, encoding="utf-8")
        report["steps"].append({"name": label, "passed": result.returncode == 0,
                                "seconds": round(time.monotonic() - started, 3)})
        if result.returncode:
            print(output[-6000:], flush=True)
            raise RuntimeError(label + " failed")
        return output.strip()

    try:
        fixtures = " && ".join(
            "GOOS=" + target_os + " GOARCH=" + architecture + " CGO_ENABLED=0 go build -o /binary-fixtures/" + target_os + "-" + architecture + " ./fixtures/project-release/samples/go_app.go"
            for target_os in ("linux", "windows") for architecture in ("amd64", "arm64"))
        command = ("tar -xf /tmp/source.tar -C /src && mkdir -p /binary-fixtures && " + fixtures + " && "
                   "NT_PDR_BINARY_FIXTURES=/binary-fixtures go test ./internal/modules/projectrelease -count=1 -v -timeout=120s && "
                   "go test ./internal/application -run '^TestProject(WindowsPlanCompatibility|RuntimeTemplate|RuntimeRoles|Deployment)' -count=1 -v -timeout=600s && "
                   "go vet ./internal/modules/projectrelease ./internal/application")
        container_id = run("create-builder", ["docker", "create", "--pull=never", "--name", name,
            "--network", "nt-pdr-phase1-lab_lab", "--memory", "2g", "--cpus", "2",
            "-e", "NT_TEST_DATABASE_URL", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
            "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
            "-w", "/src", lab.GO, "sh", "-c", command])
        with tempfile.TemporaryDirectory(prefix="source-", dir=OUTPUT) as directory:
            archive = Path(directory) / "source.tar"
            with tarfile.open(archive, "w") as tar:
                for item in ("go.mod", "go.sum", "internal", "cmd", "migrations", "fixtures"):
                    tar.add(lab.REPO / "backend" / item, arcname=item)
            run("copy-source", ["docker", "cp", str(archive), name + ":/tmp/source.tar"])
        output = run("regression", ["docker", "start", "-a", name], 700)
        exit_code = run("builder-exit", ["docker", "inspect", "--format", "{{.State.ExitCode}}", name])
        if exit_code != "0":
            raise RuntimeError("builder exited with code " + exit_code)
        report["passedTests"] = len(re.findall(r"^--- PASS:", output, re.M))
        report["skippedTests"] = re.findall(r"^--- SKIP:.*$", output, re.M)
        if report["skippedTests"]:
            raise RuntimeError("Required test skipped")
        report["status"] = "passed"
    except (OSError, RuntimeError, subprocess.TimeoutExpired) as exc:
        report["status"] = "failed"
        report["error"] = str(exc).replace(token, "[REDACTED]")
    finally:
        if container_id:
            actual = subprocess.run(["docker", "inspect", "--format", "{{.Id}}", name], capture_output=True, text=True, timeout=30)
            if actual.returncode == 0 and actual.stdout.strip() == container_id:
                subprocess.run(["docker", "rm", "-f", name], capture_output=True, timeout=30)
        report["finishedAt"] = datetime.now(timezone.utc).isoformat()
        (OUTPUT / "verification.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
        print("Report: " + str(OUTPUT / "verification.json"), flush=True)
    return 0 if report["status"] == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
