#!/usr/bin/env python3
"""Verify the internal service adapter using a disposable real systemd manager."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import uuid

REPO = Path(__file__).resolve().parents[2]
OUTPUT = REPO / ".local/pdr/phase1-lab/systemd-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"


def capture(args, timeout=120):
    return subprocess.run(args, cwd=REPO, capture_output=True, text=True,
                          encoding="utf-8", errors="replace", timeout=timeout)


def step(report, label, args, timeout=120):
    print(f"Running {label}", flush=True)
    start = time.monotonic()
    result = capture(args, timeout)
    log = result.stdout + result.stderr
    (OUTPUT / f"{label}.log").write_text(log, encoding="utf-8")
    report["steps"].append({"name": label, "passed": result.returncode == 0,
                            "seconds": round(time.monotonic() - start, 3)})
    if result.returncode:
        print(log[-12000:], file=sys.stderr)
        raise RuntimeError(f"{label} failed (exit {result.returncode})")
    return result.stdout.strip()


def ready(name):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        state = capture(["docker", "exec", name, "systemctl", "is-system-running"], 5)
        if state.stdout.strip() in ("running", "degraded"):
            return
        time.sleep(0.25)
    raise RuntimeError("Disposable systemd manager did not become ready")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--systemd-image", default="puppeteer/deployd-systemd-test:local")
    parser.add_argument("--compile-only-windows", action="store_true",
                        help="Compile Windows refusal tests inside Linux; explicitly leave native validation unverified")
    args = parser.parse_args()
    OUTPUT.mkdir(parents=True, exist_ok=True)
    suffix = uuid.uuid4().hex[:16]
    builder, manager = "nt-pdr-systemd-build-" + suffix, "nt-pdr-systemd-check-" + suffix
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "internal-systemd-adapter-not-remote-deployment", "steps": []}
    try:
        image = step(report, "systemd-image", ["docker", "image", "inspect", args.systemd_image,
                                              "--format", "{{.Id}}"])
        if not image.startswith("sha256:") or len(image) != 71:
            raise RuntimeError("Expected a locally resolved systemd image ID")
        report["images"] = {"build": GO, "systemd": image}
        windows_binary = "/tmp/projectsystemd-windows.test.exe" if args.compile_only_windows else "/checks/projectsystemd-windows.test.exe"
        build = (
            'go test ./internal/platform/projectpublish -count=1 -timeout=90s -v && '
            'go test ./internal/platform/projectsystemd -run "^TestDefinition|^TestOperationJournal" -count=1 -timeout=90s -v && '
            'go vet ./internal/platform/projectsystemd ./internal/platform/projectpublish && '
            'CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c ./internal/platform/projectsystemd -o /checks/projectsystemd-linux.test && '
            'CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c ./internal/platform/projectsystemd -o /checks/projectsystemd-linux-arm64.test && '
            'CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectpublish -o /tmp/projectpublish-windows.test.exe && test -s /tmp/projectpublish-windows.test.exe && '
            'CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectsystemd -o ' + windows_binary + ' && test -s ' + windows_binary
        )
        step(report, "build-and-definition", ["docker", "run", "--rm", "--pull=never", "--name", builder,
             "--network", "none", "--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
             "-v", f"{REPO / 'backend'}:/src:ro", "-v", f"{OUTPUT}:/checks",
             "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
             "-w", "/src", GO, "sh", "-c", build], 180)
        step(report, "start-manager", ["docker", "run", "-d", "--pull=never", "--name", manager,
             "--network", "none", "--cgroupns=private", "--cap-add", "SYS_ADMIN", "--cap-add", "SYS_RESOURCE",
             "--security-opt", "seccomp=unconfined", "--tmpfs", "/run", "--tmpfs", "/run/lock",
             "--tmpfs", "/tmp:rw,exec,nosuid,size=128m", "--memory", "512m", "--cpus", "2", "--pids-limit", "128", image])
        ready(manager)
        step(report, "copy-tests", ["docker", "cp", str(OUTPUT / "projectsystemd-linux.test"),
                                   manager + ":/opt/projectsystemd-linux.test"])
        step(report, "real-service-lifecycle", ["docker", "exec", "-e", "NT_PDR_SYSTEMD_TEST=1", manager,
             "/opt/projectsystemd-linux.test", "-test.run=TestSystemdLifecycleAndRollback|TestSystemdRejectsUnowned|TestSystemdStopTimeout|TestSystemdPythonRuntime|TestPublishedCandidateSystemd|TestRecordedSystemdSurvivesKilledCaller",
             "-test.v", "-test.timeout=90s"])
        # The application must outlive the test caller before the manager reboot.
        step(report, "service-survives-caller", ["docker", "exec", manager, "systemctl", "is-active",
             "nt-pdr-22345678-1234-1234-1234-123456789abc-acceptance.service"])
        step(report, "restart-manager", ["docker", "restart", "--timeout", "10", manager], 40)
        ready(manager)
        step(report, "boot-recovery", ["docker", "exec", "-e", "NT_PDR_SYSTEMD_TEST=1",
             "-e", "NT_PDR_SYSTEMD_RESTART_CHECK=1", manager, "/opt/projectsystemd-linux.test",
             "-test.run=^TestSystemdAfterContainerRestart$|^TestRecordedSystemdAfterContainerRestart$", "-test.v", "-test.timeout=30s"])
        if os.name == "nt" and not args.compile_only_windows:
            step(report, "windows-refusal", [str(OUTPUT / "projectsystemd-windows.test.exe"),
                 "-test.run=^TestUnsupportedManager$", "-test.v"], 30)
        else:
            report["windowsNative"] = "not-run: compile-only requested" if args.compile_only_windows else "not-run: Windows host required"
        report["linuxArm64"] = "compiled-only"
        report["publicationWindowsNative"] = "not-run: compiled inside Linux builder"
        report["status"] = "passed"
        return 0
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as exc:
        report["status"] = "failed"
        report["error"] = str(exc)
        print(str(exc), file=sys.stderr)
        try:
            logs = capture(["docker", "logs", "--tail", "120", manager], 10)
            (OUTPUT / "manager-failure.log").write_text(logs.stdout + logs.stderr, encoding="utf-8")
        except (OSError, subprocess.TimeoutExpired) as diagnostic_error:
            report["diagnosticError"] = str(diagnostic_error)
        return 1
    finally:
        for name in (manager, builder):
            try:
                capture(["docker", "rm", "-f", name], 30)
            except (OSError, subprocess.TimeoutExpired) as cleanup_error:
                report.setdefault("cleanupErrors", []).append(str(cleanup_error))
        target = OUTPUT / "verification.json"
        target.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(f"Report: {target}", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
