#!/usr/bin/env python3
"""Exercise the durable service deployment pipeline in disposable systemd."""
from datetime import datetime, timezone
import importlib.util
import json
from pathlib import Path
import subprocess
import uuid

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("pdr_systemd_check", HERE / "verify-systemd.py")
lab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)
OUTPUT = lab.REPO / ".local/pdr/phase1-lab/servicejob-checks"
lab.OUTPUT = OUTPUT

def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    suffix = uuid.uuid4().hex[:16]
    builder = "nt-pdr-servicejob-build-" + suffix
    manager = "nt-pdr-servicejob-check-" + suffix
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "internal-linux-systemd-durable-deployment", "steps": [],
              "windowsNative": "not-run: cross-compile only", "agentAPI": "covered-by-verify-services.py"}
    try:
        image = lab.step(report, "image", ["docker", "image", "inspect",
            "puppeteer/deployd-systemd-test:local", "--format", "{{.Id}}"])
        if not image.startswith("sha256:") or len(image) != 71:
            raise RuntimeError("Expected an existing immutable local image")
        build = (
            "go test ./internal/platform/projectservicejob -count=1 -timeout=90s -v && "
            "go vet ./internal/platform/projectservicejob && "
            "CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c ./internal/platform/projectservicejob -o /checks/servicejob-linux.test && "
            "CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./internal/platform/projectservicejob && "
            "CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/platform/projectservicejob"
        )
        lab.step(report, "build-and-unit", ["docker", "run", "--rm", "--pull=never",
            "--name", builder, "--network", "none", "--memory", "2g", "--cpus", "2",
            "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
            "-v", str(lab.REPO / "backend") + ":/src:ro", "-v", str(OUTPUT) + ":/checks",
            "-v", "nt-backend-r01_gomod:/go/pkg/mod",
            "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
            "-w", "/src", lab.GO, "sh", "-c", build], 180)
        lab.step(report, "start-manager", ["docker", "run", "-d", "--pull=never",
            "--name", manager, "--network", "none", "--cgroupns=private",
            "--cap-add", "SYS_ADMIN", "--cap-add", "SYS_RESOURCE",
            "--security-opt", "seccomp=unconfined", "--tmpfs", "/run",
            "--tmpfs", "/run/lock", "--tmpfs", "/tmp:rw,exec,nosuid,size=128m",
            "--memory", "512m", "--cpus", "2", "--pids-limit", "128", image])
        lab.ready(manager)
        lab.step(report, "copy-tests", ["docker", "cp", str(OUTPUT / "servicejob-linux.test"),
                                      manager + ":/opt/servicejob-linux.test"])
        lab.step(report, "native-upgrade-and-rollback", ["docker", "exec", "-e",
            "NT_PDR_SERVICEJOB_TEST=1", manager, "/opt/servicejob-linux.test",
            "-test.run=^TestNativeServiceJobUpgrade", "-test.v", "-test.timeout=90s"], 110)
        lab.step(report, "restart-manager", ["docker", "restart", "--timeout", "10", manager], 40)
        lab.ready(manager)
        lab.step(report, "native-boot-and-journal", ["docker", "exec", "-e",
            "NT_PDR_SERVICEJOB_TEST=1", "-e", "NT_PDR_SERVICEJOB_RESTART=1",
            manager, "/opt/servicejob-linux.test", "-test.run=^TestNativeServiceJobAfterRestart$",
            "-test.v", "-test.timeout=30s"], 45)
        report["status"] = "passed"
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as exc:
        report["status"] = "failed"
        report["error"] = str(exc)
        print(str(exc), flush=True)
    finally:
        for name in (manager, builder):
            lab.capture(["docker", "rm", "-f", name], 30)
        (OUTPUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
        print("Report: " + str(OUTPUT / "verification.json"), flush=True)
    return 0 if report["status"] == "passed" else 1

if __name__ == "__main__":
    raise SystemExit(main())
