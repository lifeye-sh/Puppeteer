"""Verify the fixed Linux SSH helper and sustained release workload in the phase-one lab."""
import json
import os
import re
import subprocess
from datetime import datetime, timezone
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
LAB = REPO / ".local/pdr/phase1-lab"
SSH_FIXTURE = "nt-backend-r01-ssh-fixture:latest"

def main():
    token = (LAB / "lab-token").read_text(encoding="utf-8").strip()
    if not re.fullmatch("[0-9a-f]{64}", token):
        raise ValueError("Invalid lab credential")
    image = subprocess.check_output(["docker","image","inspect","--format","{{.Id}}",SSH_FIXTURE], text=True).strip()
    if not re.fullmatch("sha256:[0-9a-f]{64}", image):
        raise ValueError("Local SSH fixture image required")
    env = {**os.environ, "NT_TEST_DATABASE_URL": "postgresql://pdr_lab:" + token + "@postgres:5432/pdr_lab?sslmode=disable"}
    command = ["docker","run","--rm","--pull=never","--network","nt-pdr-phase1-lab_lab",
               "--memory","2g","--cpus","2","-e","NT_TEST_DATABASE_URL","-e","GOPROXY=off","-e","GOSUMDB=off",
               "-e","NT_PDR_OPENSSH=1","-e","NT_PDR_SOAK=1","-v",str(REPO / "backend") + ":/src:ro",
               "-v","nt-backend-r01_gomod:/go/pkg/mod","-v","nt-backend-r01_gobuild:/root/.cache/go-build",
               "-w","/src","--entrypoint","/bin/sh",image,"-c",
               """set -eu
mkdir -p /run/sshd /opt/puppeteer-agent
{ printf 'tester:'; head -c 32 /dev/urandom | base64; } | chpasswd
go build -o /opt/puppeteer-agent/nt-agent ./cmd/nt-agent
exec go test ./internal/application -run '^TestProject(ReleaseLinuxSoak|SSHPreflight)$' -count=1 -v -timeout 360s"""]
    started = datetime.now(timezone.utc).isoformat()
    result = subprocess.run(command, cwd=REPO, env=env, capture_output=True, text=True,
                            encoding="utf-8", errors="replace", timeout=480)
    log = (result.stdout + result.stderr).replace(token, "[redacted]")
    destination = LAB / "linux-preflight-soak"
    destination.mkdir(exist_ok=True)
    (destination / "acceptance.log").write_text(log, encoding="utf-8")
    report = {"scope":"linux-container-openssh-api-and-file-release-soak","startedAt":started,
              "finishedAt":datetime.now(timezone.utc).isoformat(),"image":image,"exitCode":result.returncode}
    (destination / "verification.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
    print(log)
    return result.returncode

if __name__ == "__main__":
    raise SystemExit(main())
