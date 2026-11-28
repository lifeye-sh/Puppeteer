#!/usr/bin/env python3
"""Validate generated Compose models using scoped host CLI calls, without socket mounts."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import time
import uuid

REPO = Path(__file__).resolve().parents[2]
OUTPUT = REPO / ".local/pdr/phase1-lab/compose-checks"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--node-image", default="public.ecr.aws/docker/library/node:20-alpine")
    args = parser.parse_args()
    OUTPUT.mkdir(parents=True, exist_ok=True)
    unit = str(uuid.uuid4())
    project = "nt-pdr-" + unit
    definition = OUTPUT / ("compose-" + unit + ".json")
    report = {"createdAt": datetime.now(timezone.utc).isoformat(), "status": "running",
              "scope": "generated-compose-native-cli-not-agent-dispatch", "project": project, "steps": []}

    def call(label, command, timeout=120, expected=0):
        start = time.monotonic()
        result = subprocess.run(command, cwd=REPO, text=True, capture_output=True,
                                encoding="utf-8", errors="replace", timeout=timeout)
        (OUTPUT / (label + ".log")).write_text(result.stdout + result.stderr, encoding="utf-8")
        passed = True if expected == "any" else (result.returncode == expected if expected is not None else result.returncode != 0)
        report["steps"].append({"name": label, "passed": passed, "seconds": round(time.monotonic()-start, 3)})
        if not passed:
            raise RuntimeError(label + " failed: " + (result.stdout + result.stderr)[-2000:])
        return result.stdout.strip()

    def compose(label, *command, expected=0):
        return call(label, ["docker", "compose", "--project-name", project, "--env-file", os.devnull,
                            "-f", str(definition), *command], expected=expected)

    def inspect(label):
        ids = call(label+"-ids", ["docker", "ps", "-aq", "--filter", "label=com.docker.compose.project="+project]).split()
        if len(ids) != 1:
            raise RuntimeError("Expected one owned application container")
        rows = json.loads(call(label, ["docker", "inspect", ids[0]]))
        row = rows[0]
        if row["Config"]["Labels"].get("io.next-terminal.unit") != unit:
            raise RuntimeError("Unexpected ownership")
        host = row["HostConfig"]
        if row["Config"]["User"] != "1000:1000" or host["Privileged"] or not host["ReadonlyRootfs"] or host["Binds"] or host["CapAdd"]:
            raise RuntimeError("Unexpected container privilege or mounts")
        if host["Memory"] != 128*1024*1024 or host["NanoCpus"] != 1000000000 or host["PidsLimit"] != 64:
            raise RuntimeError("Container resource policy not applied")
        return row

    def healthy(label, version):
        row = inspect(label+"-inspect")
        body = call(label, ["docker", "exec", row["Id"], "node", "-e",
                           "fetch('http://127.0.0.1:8080').then(r=>r.text()).then(console.log)"])
        if body != version+"|1000|$HOME|two words":
            raise RuntimeError("Wrong application version, user or literal argument: "+body)
        return row

    cleanup_needed = False
    try:
        repo_digests = json.loads(call("resolve-image", ["docker", "image", "inspect", args.node_image,
                                                        "--format", "{{json .RepoDigests}}"]))
        image = next((item for item in repo_digests if "@sha256:" in item and "/" in item.split("@")[0] and "." in item.split("/")[0]), None)
        if not image:
            raise RuntimeError("Cached digest-pinned Node image required")
        report["image"] = image
        build = "go test ./internal/platform/projectcompose ./internal/modules/projectrelease -count=1 -v && go vet ./internal/platform/projectcompose"
        call("build-render-and-unit", ["docker", "run", "--rm", "--pull=never", "--network", "none",
             "--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
             "-e", "NT_PDR_COMPOSE_DEFINITION=/checks/"+definition.name, "-e", "NT_PDR_NODE_IMAGE="+image,
             "-e", "NT_PDR_COMPOSE_UNIT="+unit,
             "-v", str(REPO/"backend")+":/src:ro", "-v", str(OUTPUT)+":/checks",
             "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
             "-w", "/src", GO, "sh", "-c", build], timeout=180)
        original = definition.read_bytes()
        model = json.loads(original)
        if model["name"] != project or set(model["services"]) != {"web"}:
            raise RuntimeError("Generated resource scope mismatch")
        compose("native-parse", "config", "--quiet")
        cleanup_needed = True
        compose("first-deploy", "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "30")
        first = healthy("first-health", "v1")
        # The same definition must preserve the existing container.
        compose("same-definition", "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "30")
        if inspect("same-definition-inspect")["Id"] != first["Id"]:
            raise RuntimeError("Unchanged definition recreated the container")
        definition.write_bytes(Path(str(definition)+".v2.json").read_bytes())
        compose("upgrade", "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "30")
        if healthy("upgrade-health", "v2")["Id"] == first["Id"]:
            raise RuntimeError("Upgrade did not replace the container")
        definition.write_bytes(Path(str(definition)+".bad.json").read_bytes())
        compose("failed-upgrade", "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "10", expected="any")
        failed = inspect("failed-inspect")
        if call("failed-process-exit", ["docker", "wait", failed["Id"]]) != "9":
            raise RuntimeError("Failed candidate did not report its actual exit code")
        definition.write_bytes(original)
        compose("rollback", "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "30")
        healthy("rollback-health", "v1")
        compose("stop", "stop", "--timeout", "10")
        if inspect("stopped-inspect")["State"]["Running"]:
            raise RuntimeError("Stop did not complete")
        compose("restart", "up", "-d", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "30")
        healthy("restart-health", "v1")
        call("native-evidence-validation", ["docker", "run", "--rm", "--pull=never", "--network", "none",
             "--memory", "2g", "--cpus", "2", "-e", "GOPROXY=off", "-e", "GOSUMDB=off",
             "-e", "NT_PDR_COMPOSE_INPUT=/checks/"+definition.name+".input.json",
             "-v", str(REPO/"backend")+":/src:ro", "-v", str(OUTPUT)+":/checks:ro",
             "-v", "nt-backend-r01_gomod:/go/pkg/mod", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
             "-w", "/src", GO, "go", "test", "./internal/platform/projectcompose", "-run", "^TestNativeContainerEvidence$", "-count=1", "-v"], timeout=180)
        report["status"] = "passed"
        report["goClientNative"] = "not-run: native executable becomes unavailable; no container daemon socket granted"
    except (OSError, RuntimeError, subprocess.TimeoutExpired, ValueError) as exc:
        report["status"] = "failed"
        report["error"] = str(exc)
        print(str(exc), flush=True)
    finally:
        if cleanup_needed:
            try:
                compose("cleanup", "down", "--timeout", "10")
            except (OSError, RuntimeError, subprocess.TimeoutExpired) as exc:
                report["status"] = "failed"
                report["cleanupError"] = str(exc)
        (OUTPUT/"verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2)+"\n", encoding="utf-8")
        print("Report:", OUTPUT/"verification.json", flush=True)
    return 0 if report["status"] == "passed" else 1


if __name__ == "__main__":
    raise SystemExit(main())
