"""Build the local task runner and verify its Linux CLI against real processes."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import runpy
import subprocess
import sys
import uuid


HERE = Path(__file__).resolve().parent
PROCESS = runpy.run_path(str(HERE / "verify-processes.py"))
ROOT = HERE.parents[1]
FIXTURE = ROOT / "backend/fixtures/project-release/local-task-acceptance.py"


def sample():
    return {"format": "nt-local-task-v1", "planId": str(uuid.uuid4()), "snapshotSha256": "a" * 64,
            "targetOS": "linux", "targetArch": "amd64",
            "process": {"executable": "/usr/local/bin/python3", "arguments": ["report.py", "weekly report"],
                        "workingDirectory": "/tmp/nt-task-work", "runTimeoutSeconds": 8, "stopTimeoutSeconds": 1},
            "taskResult": {"successExitCodes": [0, 3], "requiredFiles": ["reports/summary.json"]}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, help="new evidence directory")
    parser.add_argument("--definition", type=Path, help="JSON exported from the matching release-center acceptance plan")
    args = parser.parse_args()
    out = (args.output or ROOT / ".local/pdr/phase2-local-task" / uuid.uuid4().hex[:12]).resolve()
    out.mkdir(parents=True, exist_ok=False)
    definition = sample()
    raw = json.dumps(definition, indent=2).encode("utf-8")
    if args.definition:
        raw = args.definition.read_bytes()
        exported = json.loads(raw)
        expected = {**definition, "planId": exported["planId"], "snapshotSha256": exported["snapshotSha256"]}
        if exported != expected:
            raise ValueError("export does not match the local CLI acceptance plan")
    (out / "definition.json").write_bytes(raw)
    evidence = out / "runtime"
    evidence.mkdir()
    report = {"status": "failed", "startedAt": datetime.now(timezone.utc).isoformat(),
              "definitionSource": "supplied-export" if args.definition else "generated-fixture",
              "definitionSHA256": hashlib.sha256(raw).hexdigest(), "steps": []}

    def container(step, options, image, command):
        name = "nt-task-check-" + uuid.uuid4().hex[:16]
        print(f"Running {step}", flush=True)
        cmd = ["docker", "run", "--rm", "--pull=never", "--name", name, "--network", "none", *options, image, *command]
        try:
            result = subprocess.run(cmd, capture_output=True, timeout=240)
        except subprocess.TimeoutExpired:
            subprocess.run(["docker", "rm", "-f", name], capture_output=True, timeout=30)
            raise
        (out / (step + ".log")).write_bytes(result.stdout + result.stderr)
        if result.returncode:
            raise RuntimeError(f"{step} exited {result.returncode}, see {out / (step + '.log')}")
        report["steps"].append(step)

    try:
        container("build", ["--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
                  "-e", "CGO_ENABLED=0", "-v", f"{ROOT / 'backend'}:/src:ro", "-v", f"{out}:/checks",
                  "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
                  "-w", "/src"], PROCESS["GO"], ["sh", "-ec",
                  "go test ./internal/modules/projectrelease ./internal/platform/projecttaskoutput -count=1\n"
                  "go vet ./cmd/nt-task-run ./internal/platform/projectprocess ./internal/platform/projecttaskoutput\n"
                  "GOARCH=amd64 go build -trimpath -o /checks/nt-task-run-linux-amd64 ./cmd/nt-task-run\n"
                  "GOARCH=arm64 go build -trimpath -o /checks/nt-task-run-linux-arm64 ./cmd/nt-task-run"])
        container("linux-amd64", ["--init", "--user", "10001:10001", "--cap-drop", "ALL", "--read-only",
                  "--security-opt", "no-new-privileges:true", "--memory", "256m", "--cpus", "2", "--pids-limit", "64",
                  "--tmpfs", "/tmp:rw,nosuid,nodev,size=90m,mode=1777", "-e", "NT_TEST_PARENT_ONLY=1",
                  "-v", f"{out}:/checks:ro", "-v", f"{evidence}:/evidence",
                  "-v", f"{FIXTURE}:/verify.py:ro"], PROCESS["PYTHON"],
                  ["python", "-B", "/verify.py", "--definition", "/checks/definition.json"])
        report["checks"] = json.loads((evidence / "checks.json").read_text())
        hashes = {p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in sorted(out.glob("nt-task-run-linux-*"))}
        (out / "SHA256SUMS").write_text("".join(f"{digest}  {name}\n" for name, digest in hashes.items()), encoding="ascii")
        report["runnerSHA256"] = hashes
        report["arm64"] = "cross-compiled"
        report["status"] = "passed"
        return 0
    except (OSError, RuntimeError, subprocess.TimeoutExpired) as exc:
        print(str(exc), file=sys.stderr)
        return 1
    finally:
        report["finishedAt"] = datetime.now(timezone.utc).isoformat()
        (out / "verification.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
        print(f"Report: {out / 'verification.json'}", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
