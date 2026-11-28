#!/usr/bin/env python3
"""Verify private Windows NTFS storage without modifying SCM, IIS or identities."""
from datetime import datetime, timezone
import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import time
import uuid

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("pdr_storage_checks", HERE / "verify-systemd.py")
lab = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)
OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-storage-checks"
lab.OUTPUT = OUTPUT


def main():
    global OUTPUT
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--profile", choices=("full", "preparation", "agent-preparation", "agent-execution", "provisioning", "installation"), default="full",
                        help="focused profiles do not replace full storage or privileged deployment acceptance")
    args = parser.parse_args()
    if args.profile == "preparation":
        OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-preparation-checks"
        lab.OUTPUT = OUTPUT
    elif args.profile == "agent-preparation":
        OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-agent-preparation-checks"
        lab.OUTPUT = OUTPUT
    elif args.profile == "agent-execution":
        OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-agent-execution-checks"
        lab.OUTPUT = OUTPUT
    elif args.profile == "provisioning":
        OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-provision-checks"
        lab.OUTPUT = OUTPUT
    elif args.profile == "installation":
        OUTPUT = lab.REPO / ".local/pdr/phase1-lab/windows-installation-checks"
        lab.OUTPUT = OUTPUT
    OUTPUT.mkdir(parents=True, exist_ok=True)
    builder = "nt-pdr-windows-storage-" + uuid.uuid4().hex[:16]
    binaries = OUTPUT / ("bin-" + uuid.uuid4().hex[:16])
    binaries.mkdir()
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "private-ntfs-wrapper-and-switch-journal-not-live-scm-deployment", "steps": [],
              "nativeProfile": "current-user; production LocalSystem entry points retain identity checks",
              "scmIis": "not-run", "windowsArm64": "compile-only", "skippedTests": [],
              "binaries": str(binaries)}
    report["profile"] = args.profile
    if args.profile == "preparation":
        report["scope"] = "internal-windows-sid-preparation-and-switch-not-agent-or-live-scm"
    elif args.profile == "agent-preparation":
        report["scope"] = "internal-agent-preparation-stream-with-simulated-driver-not-live-scm"
    elif args.profile == "agent-execution":
        report["scope"] = "internal-agent-prepared-service-execution-and-resolution-simulated-scm"
    elif args.profile == "provisioning":
        report["scope"] = "local-provisioning-validation-and-native-wrapper-retry-not-live-localsystem-install"
    elif args.profile == "installation":
        report["scope"] = "agent-installation-native-private-files-and-simulated-scm-not-privileged-install"
    try:
        command = (
            "mkdir -p /checks && tar -xf /tmp/source.tar -C /src && "
            "go test ./internal/platform/projectfiles ./internal/platform/projectpublish ./internal/platform/projectwrapper ./internal/platform/projectwindowsjob ./internal/platform/projectscm -count=1 -timeout=90s -v && "
            "go vet ./internal/platform/projectfiles ./internal/platform/projectpublish && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectfiles -o /checks/projectfiles.test.exe && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/winprivate -o /checks/winprivate.test.exe && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectpublish -o /checks/projectpublish.test.exe && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/winjob -o /checks/winjob.test.exe && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectwrapper -o /checks/projectwrapper.test.exe && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectwindowsjob -o /checks/projectwindowsjob.test.exe && "
            "GOOS=windows GOARCH=amd64 go test -c ./internal/platform/projectscm -o /checks/projectscm.test.exe && "
            "GOOS=windows GOARCH=amd64 go build -o /checks/nt-app-runner.exe ./cmd/nt-app-runner && "
            "GOOS=windows GOARCH=arm64 go build -o /tmp/nt-app-runner-arm64.exe ./cmd/nt-app-runner && "
            "GOOS=windows GOARCH=arm64 go build ./internal/platform/projectfiles ./internal/platform/winprivate ./internal/platform/projectpublish ./internal/platform/winjob ./internal/platform/projectwindowsjob && "
            "GOOS=windows go vet ./internal/platform/projectfiles ./internal/platform/winprivate ./internal/platform/projectpublish ./internal/platform/winjob ./internal/platform/projectwrapper ./internal/platform/projectwindowsjob ./internal/platform/projectscm ./cmd/nt-app-runner"
        )
        if args.profile in ("agent-preparation", "agent-execution", "provisioning", "installation"):
            command += (
                " && go test ./internal/agent ./internal/modules/connectivity ./cmd/nt-agent -count=1 -timeout=90s -v"
                " && go vet ./internal/agent ./internal/modules/connectivity ./cmd/nt-agent"
                " && GOOS=windows GOARCH=amd64 go test -c ./internal/agent -o /checks/agent.test.exe"
                " && GOOS=windows GOARCH=amd64 go test -c ./cmd/nt-agent -o /checks/nt-agent.test.exe"
                " && GOOS=windows GOARCH=arm64 go build ./cmd/nt-agent"
                " && GOOS=windows go vet ./internal/agent ./cmd/nt-agent"
            )
        command += " && (cd /checks && sha256sum *.exe > artifacts.sha256)"
        # Copy a bounded source snapshot; avoid Desktop drive sharing and never
        # include backend/.local (lab credentials, artifacts and old checkouts).
        lab.step(report, "create-builder", ["docker", "create", "--pull=never",
            "--name", builder, "--network", "none", "--memory", "2g", "--cpus", "2",
            "-e", "GOPROXY=off", "-e", "GOSUMDB=off", "-v", "nt-backend-r01_gomod:/go/pkg/mod",
            "-v", "nt-backend-r01_gobuild:/root/.cache/go-build", "-w", "/src", lab.GO,
            "sh", "-c", command], 30)
        with tempfile.TemporaryDirectory(prefix="source-", dir=OUTPUT) as temporary:
            archive_path = Path(temporary) / "source.tar"
            with tarfile.open(archive_path, "w") as archive:
                for name in ("go.mod", "go.sum", "internal", "cmd", "migrations", "fixtures"):
                    archive.add(lab.REPO / "backend" / name, arcname=name)
            lab.step(report, "copy-source", ["docker", "cp", str(archive_path), builder + ":/tmp/source.tar"], 60)
        lab.step(report, "build-and-linux-regression", ["docker", "start", "-a", builder], 180)
        exit_code = lab.step(report, "builder-exit", ["docker", "inspect", "--format", "{{.State.ExitCode}}", builder], 15)
        if exit_code != "0":
            raise RuntimeError("builder exited with code " + exit_code)
        lab.step(report, "copy-tests", ["docker", "cp", builder + ":/checks/.", str(binaries)], 60)
        # Preserve evidence when a generated executable disappears after a
        # successful copy. Do not restore, rename or retry missing executables.
        report["copiedArtifacts"] = []
        for line in (binaries / "artifacts.sha256").read_text(encoding="utf-8").splitlines():
            digest, filename = line.split("  ", 1)
            if Path(filename).name != filename or not filename.endswith(".exe"):
                raise RuntimeError("invalid build artifact manifest")
            entry = {"name": filename, "buildSHA256": digest}
            try:
                payload = (binaries / filename).read_bytes()
                entry["copiedSHA256"] = hashlib.sha256(payload).hexdigest()
                entry["size"] = len(payload)
                if entry["copiedSHA256"] != digest:
                    raise RuntimeError("copied artifact digest mismatch: " + filename)
            except FileNotFoundError:
                entry["missingAfterCopy"] = True
            report["copiedArtifacts"].append(entry)
        if os.name == "nt":
            failures = []
            # Run reparse fixtures independently so a blocked OS call does not
            # prevent unrelated ACL/identity/locking checks from being exercised.
            cases = [
                ("winprivate", "winprivate", ["-test.skip=^TestRejectReparsePoint$|^TestRejectDirectoryJunction$"]),
                ("winprivate-reparse", "winprivate", ["-test.run=^TestRejectReparsePoint$"]),
                ("winprivate-junction", "winprivate", ["-test.run=^TestRejectDirectoryJunction$"]),
            ] + [(package, package, []) for package in
                 ("projectfiles", "projectpublish", "winjob", "projectscm", "projectwrapper", "projectwindowsjob")]
            if args.profile == "preparation":
                cases = [(package, package, []) for package in ("projectscm", "projectwrapper", "projectwindowsjob")]
            elif args.profile == "agent-preparation":
                cases = [("projectwindowsjob", "projectwindowsjob", []),
                         ("agent-preparation", "agent", ["-test.run=^TestWindows(Preparation|Units)"]),
                         ("agent-service-config", "nt-agent", ["-test.run=^TestWindowsServiceConfiguration$"])]
            elif args.profile == "agent-execution":
                cases = [("projectwindowsjob", "projectwindowsjob", []),
                         ("agent-execution", "agent", ["-test.run=^TestWindows(Preparation|Units|Execution)"]),
                         ("agent-service-config", "nt-agent", ["-test.run=^TestWindowsServiceConfiguration$"])]
            elif args.profile == "provisioning":
                cases = [("wrapper-provisioning", "projectwrapper", ["-test.run=^TestWindowsWrapperProvisioning"]),
                         ("agent-provisioning", "agent", ["-test.run=^TestWindowsProvisioning"]),
                         ("provision-command", "nt-agent", ["-test.run=^TestWindowsProvisionCommand|^TestWindowsServiceConfiguration$"])]
            elif args.profile == "installation":
                cases = [("agent-installation", "nt-agent", ["-test.run=^TestWindows(AgentInstallation|AgentEnrollment|Service)"]),
                         ("installation-parent-acl", "winprivate", ["-test.run=^TestMachineInstallParent$"]),
                         ("agent-config-rotation", "agent", ["-test.run=^Test(ConfigPersistenceFailure|RotationTransportAndDurableRetry)$"])]
            for case, package, filters in cases:
                label = "native-" + case
                try:
                    # A freshly copied EXE can briefly have a scanner's exclusive
                    # handle. Retry only CreateProcess sharing violations, never
                    # a started test, timeout, missing binary or denied execution.
                    launch_deadline = time.monotonic() + 10
                    retries = 0
                    while True:
                        try:
                            lab.step(report, label,
                                     [str(binaries / (package + ".test.exe")), "-test.v", "-test.timeout=60s", *filters], 75)
                            break
                        except OSError as launch_error:
                            if getattr(launch_error, "winerror", None) != 32 or time.monotonic() >= launch_deadline:
                                raise
                            retries += 1
                            time.sleep(0.25)
                    if retries:
                        report.setdefault("launchRetries", []).append({"name": label, "sharingViolationRetries": retries})
                except (RuntimeError, OSError, subprocess.TimeoutExpired) as exc:
                    failures.append({"package": case, "error": str(exc)})
                    if not isinstance(exc, RuntimeError):
                        (OUTPUT / (label + ".log")).write_text(str(exc), encoding="utf-8")
                    if not report["steps"] or report["steps"][-1]["name"] != label:
                        report["steps"].append({"name": label, "passed": False, "error": str(exc)})
                log_path = OUTPUT / (label + ".log")
                if log_path.exists():
                    report["skippedTests"].extend(line.strip() for line in log_path.read_text(encoding="utf-8").splitlines() if "--- SKIP:" in line)
            if failures:
                report["nativeFailures"] = failures
                report["windowsNative"] = "failed"
                raise RuntimeError("Native verification failed: " + ", ".join(item["package"] for item in failures))
            report["windowsNative"] = "passed"
            report["status"] = "passed"
        else:
            report["windowsNative"] = "not-run: Windows host required"
            report["status"] = "compiled-only"
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as exc:
        report["status"] = "failed"
        report["error"] = str(exc)
        print(str(exc), flush=True)
    finally:
        lab.capture(["docker", "rm", "-f", builder], 30)
        report["finishedAt"] = datetime.now(timezone.utc).isoformat()
        (OUTPUT / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
        print("Report: " + str(OUTPUT / "verification.json"), flush=True)
    return 0 if report["status"] in ("passed", "compiled-only") else 1


if __name__ == "__main__":
    raise SystemExit(main())
