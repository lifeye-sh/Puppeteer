"""Exercise the offline task CLI in the unprivileged Linux acceptance container."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import time
import zipfile


WORK = Path("/tmp/nt-task-work")
RESULTS = Path("/tmp/task-archives")
COMMAND = ["/usr/local/bin/python3", "report.py", "weekly report"]
REPORT = "reports/summary.json"
PROGRAM = """
import json, os, sys, time
from pathlib import Path
assert sys.argv[1:] == ["weekly report"] and "NT_TEST_PARENT_ONLY" not in os.environ
mode = Path("mode").read_text()
result = Path("reports/summary.json")
result.parent.mkdir(exist_ok=True)
if mode == "normal":
    result.write_text(json.dumps({"report":sys.argv[1]}))
    sys.stdout.buffer.write(b"x" * 90000)
    print("report finished",file=sys.stderr)
    sys.exit(3)
if mode == "exit":
    sys.exit(7)
if mode == "sleep":
    Path("started").touch()
    time.sleep(20)
if mode == "link":
    result.symlink_to("private.txt")
sys.exit(0)
"""


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--definition", type=Path, required=True)
    args = parser.parse_args()
    definition = json.loads(args.definition.read_text(encoding="utf-8"))
    WORK.mkdir(mode=0o700)
    RESULTS.mkdir(mode=0o700)
    (WORK / "report.py").write_text(PROGRAM)
    (WORK / "mode").write_text("normal")
    (WORK / "reports").mkdir()
    (WORK / "reports/private.txt").write_text("private fixture bytes")
    checked = []

    def argv(name, command=COMMAND):
        return ["/checks/nt-task-run-linux-amd64", "-definition", str(args.definition),
                "-out", str(RESULTS / (name + ".zip")), "--", *command]

    def invoke(name, mode, expected_code, status):
        (WORK / "mode").write_text(mode)
        result = subprocess.run(argv(name), cwd=WORK, capture_output=True, timeout=20)
        assert result.returncode == expected_code, (name, result.returncode, result.stderr)
        path = RESULTS / (name + ".zip")
        assert path.stat().st_mode & 0o777 == 0o600
        with zipfile.ZipFile(path) as archive:
            assert archive.testzip() is None
            files = {key: archive.read(key) for key in archive.namelist()}
        r = json.loads(files["receipt.json"])
        assert r["status"] == status and r["planId"] == definition["planId"]
        assert r["snapshotSha256"] == definition["snapshotSha256"] and r["source"] == "local-process"
        assert r["definitionSha256"] == hashlib.sha256(args.definition.read_bytes()).hexdigest()
        assert not (RESULTS / (name + ".zip.pending")).exists()
        checked.append(name)
        return r, files

    r, files = invoke("success", "normal", 0, "succeeded")
    data = files["results/" + REPORT]
    assert r["exitCode"] == 3 and json.loads(data) == {"report":"weekly report"}
    assert r["files"] == [{"path": REPORT, "size": len(data), "sha256": hashlib.sha256(data).hexdigest()}]
    assert r["stdout"] == {"bytes": 90000, "capturedBytes": 65536, "truncated": True}
    assert files["stdout.log"] == b"x" * 65536 and files["stderr.log"] == b"report finished\n"
    assert set(files) == {"receipt.json", "stderr.log", "stdout.log", "results/" + REPORT}

    r, files = invoke("stale", "stale", 1, "failed")
    assert r["stale"] == [REPORT] and not r["files"] and "results/" + REPORT not in files
    r, _ = invoke("rewrite", "normal", 0, "succeeded")
    assert len(r["files"]) == 1
    (WORK / REPORT).unlink()
    r, _ = invoke("missing", "missing", 1, "failed")
    assert r["exitCode"] == 0 and r["missing"] == [REPORT]
    r, _ = invoke("unexpected-exit", "exit", 1, "failed")
    assert r["exitCode"] == 7 and r["reason"] == "exit_code"
    r, files = invoke("unsafe-result", "link", 1, "failed")
    assert r["collection"] == "failed" and not r["files"] and "results/" + REPORT not in files
    (WORK / REPORT).unlink()

    def rejected(args, cwd, label):
        result = subprocess.run(args, cwd=cwd, capture_output=True, timeout=5)
        assert result.returncode == 2, (label, result.stderr)
        checked.append(label)

    rejected(argv("different-command", [COMMAND[0], "-V"]), WORK, "different-command")
    rejected(argv("wrong-directory"), RESULTS, "wrong-directory")
    previous = (RESULTS / "success.zip").read_bytes()
    rejected(argv("success"), WORK, "existing-archive")
    assert (RESULTS / "success.zip").read_bytes() == previous
    (RESULTS / "reserved.zip.pending").touch()
    rejected(argv("reserved"), WORK, "existing-pending")

    (WORK / "mode").write_text("sleep")
    with subprocess.Popen(argv("timeout"), cwd=WORK, stderr=subprocess.PIPE) as job:
        deadline = time.monotonic() + 4
        while not (WORK / "started").is_file() and time.monotonic() < deadline and job.poll() is None:
            time.sleep(.02)
        assert (WORK / "started").is_file()
        rejected(argv("overlap"), WORK, "same-directory-overlap")
        assert job.wait(timeout=15) == 1 and not (RESULTS / "overlap.zip.pending").exists()
    with zipfile.ZipFile(RESULTS / "timeout.zip") as archive:
        assert json.loads(archive.read("receipt.json"))["status"] == "timed_out"
    checked.append("timeout")
    for name in ("success", "timeout", "stale"):
        shutil.copyfile(RESULTS / (name + ".zip"), Path("/evidence") / (name + ".zip"))
    Path("/evidence/checks.json").write_text(json.dumps(checked, indent=2))
    print(f"Passed {len(checked)} local CLI scenarios.")


if __name__ == "__main__":
    main()
