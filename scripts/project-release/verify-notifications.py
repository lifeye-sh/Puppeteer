#!/usr/bin/env python3
"""Verify release outbox and existing notification delivery using isolated fixtures."""
from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import uuid

HERE=Path(__file__).resolve().parent
spec=importlib.util.spec_from_file_location("pdr_systemd",HERE/"verify-systemd.py")
lab=importlib.util.module_from_spec(spec)
spec.loader.exec_module(lab)

def main():
    output=lab.REPO/".local/pdr/phase1-lab/notification-checks"
    output.mkdir(parents=True,exist_ok=True)
    token=(lab.REPO/".local/pdr/phase1-lab/lab-token").read_text(encoding="utf-8").strip()
    if not re.fullmatch(r"[0-9a-f]{64}",token):
        raise RuntimeError("Invalid lab credential")
    env=os.environ.copy()
    env["NT_TEST_DATABASE_URL"]="postgresql://pdr_lab:"+token+"@postgres:5432/pdr_lab?sslmode=disable"
    name="nt-pdr-notifications-"+uuid.uuid4().hex[:16]
    report={"createdAt":datetime.now(timezone.utc).isoformat(),"status":"running","scope":"release-outbox-local-tls-provider-only"}
    try:
        print("Running release and notification transaction regression",flush=True)
        command=["docker","run","--rm","--pull=never","--name",name,"--network","nt-pdr-phase1-lab_lab","--memory","2g","--cpus","2",
                 "-e","NT_TEST_DATABASE_URL","-e","GOPROXY=off","-e","GOSUMDB=off","-v",str(lab.REPO/"backend")+":/src:ro",
                 "-v","nt-backend-r01_gomod:/go/pkg/mod","-v","nt-backend-r01_gobuild:/root/.cache/go-build","-w","/src",lab.GO,
                 "sh","-c","go test ./internal/modules/notification -count=1 && go test ./internal/application -run '^Test(ProjectReleaseNotification|R08Notification|ProjectServiceRuns)' -count=1 -v -timeout=240s"]
        result=subprocess.run(command,cwd=lab.REPO,env=env,capture_output=True,text=True,encoding="utf-8",errors="replace",timeout=300)
        log=(result.stdout+result.stderr).replace(token,"[REDACTED]")
        (output/"checks.log").write_text(log,encoding="utf-8")
        report["status"]="passed" if result.returncode==0 else "failed"
        report["exitCode"]=result.returncode
        print(log[-8000:],flush=True)
    except (OSError,subprocess.TimeoutExpired) as exc:
        report["status"]="failed";report["error"]=str(exc).replace(token,"[REDACTED]")
    finally:
        subprocess.run(["docker","rm","-f",name],capture_output=True,timeout=30)
        report["finishedAt"]=datetime.now(timezone.utc).isoformat()
        (output/"verification.json").write_text(json.dumps(report,indent=2),encoding="utf-8")
    return 0 if report["status"]=="passed" else 1

if __name__=="__main__":
    raise SystemExit(main())
