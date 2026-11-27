"""Rebuild a daily Docker payload in a clean checkout.

Default: 2026-11-26 workspace baseline (source e8ada963; rebuild both images).
For the 2026-11-27 receipt-time fix, run:
    python scripts/project-release/rebuild-workspace-baseline.py --release 2026-11-27
The published local tag for this server-only update is
puppeteer/server:pdr-receipt-time-20261127. Its runtime comes from November 26.

Each component needs the corresponding pinned local runtime image. The server
uses the pinned Go compiler and a module volume populated with the dependencies
in go.mod. For the web build, install the locked dependencies with npm ci and
use Node 24.13.0. The command outputs the verified, untagged Docker image IDs.
"""
import argparse
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
COMPILER = "public.ecr.aws/docker/library/golang@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"
SERVER_BASE = "puppeteer/server:pdr-phase2-20261125"
WEB_BASE = "puppeteer/web:pdr-phase2-20261125-webfix1"
RECEIPT_BASE = "puppeteer/server:pdr-workspace-ux-20261126"
RECEIPT_SOURCE = "b600847fe6b524d72252b300b00f5b3d06dfe327"
BASE_IDS = {
    SERVER_BASE: "sha256:7731c518078210e0ace0ac5ef2938372ba726367e01a0ad13b8fee85d9ce08c1",
    WEB_BASE: "sha256:c5e62757eb54975be68e1d33ed09172e451e016fcdd7105fe45b85059288e4d4",
    RECEIPT_BASE: "sha256:8df758a118dff615da98ca522b2dfb50ce790d693aaa213cafacb9cb7b77ce98",
}
RECEIPT_DIGESTS = {
    "server": "68fd0f8dc003aabc8273db8968d40996d98910adf612085bb2c34a8b44fb1a3c",
    "nt": "975fda1be26436e96041b80748c22f7b80db4d1b1f114b1bdc6e6f163b6a022a",
}
BINARY_DIGESTS = {
    "server": "d308dfd8dff955df09832a4f96bb9089429e8cfc68c2a81b0c65d43c0b8ad448",
    "nt": "8c5a8f9f2e17c4c4cf05c400936d90b66ca7122395ff2d7cbbee4ce2fa3a9a43",
}
WEB_DIGEST = "2a39e84a328dd3261fe2543b2321d4185f418ba0e05ebf1a712ce946d7539c33"
BASELINE_TIME = "2026-11-26T06:48:01.940Z"

def output(*args):
    return subprocess.check_output(args, cwd=ROOT, text=True, encoding="utf8").strip()

def checksum(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()

def build_image(context, base, copy):
    (context/"Dockerfile").write_text(f"FROM {base}\n{copy}\n", encoding="utf8")
    return output("docker", "build", "--network=none", "--pull=false", "-q", str(context))

def build_server(context, args, base):
    digests = RECEIPT_DIGESTS if base == RECEIPT_BASE else BINARY_DIGESTS
    for name, expected in digests.items():
        subprocess.run(["docker", "run", "--rm", "--network=none", "--pull=never",
            "-v", f"{ROOT/'backend'}:/src:ro", "-v", f"{context}:/out",
            "-v", f"{args.module_volume}:/go/pkg/mod:ro", "-v", f"{args.build_volume}:/root/.cache/go-build",
            "-e", "GOOS=linux", "-e", "GOARCH=amd64", "-e", "CGO_ENABLED=0",
            "-e", "GOPROXY=off", "-e", "GOSUMDB=off", "-w", "/src", COMPILER,
            "go", "build", "-trimpath", "-o", "/out/"+name, "./cmd/"+name], check=True)
        actual = checksum(context/name)
        if actual != expected:
            raise ValueError(f"{name}: {actual}, expected {expected}")
    recipe = "COPY --chmod=755 server nt /app/"
    if base == RECEIPT_BASE:
        recipe += "\nLABEL org.opencontainers.image.revision=" + RECEIPT_SOURCE
    return build_image(context, base, recipe)

def build_web(context):
    # Tailwind skips CSS sources in its automatic candidate scan. Expose just
    # this release's retired utilities for the duration of the clean build.
    sheet = Path(__file__).with_name("baselines")/"workspace-20261126.css"
    candidates = re.findall(r'^@source inline\("([^"]+)"\);$', sheet.read_text(encoding="utf8"), re.M)
    with tempfile.NamedTemporaryFile(dir=ROOT/"src", suffix=".html", mode="w", encoding="utf8", delete=False) as hint:
        hint.write("\n".join(candidates))
    try:
        subprocess.run(["node", "scripts/frontend-release.mjs", "build"], cwd=ROOT, check=True)
    finally:
        Path(hint.name).unlink()
    destination = context/"frontend"
    shutil.copytree(ROOT/"dist/production", destination)
    manifest_file = destination/"release-manifest.json"
    manifest = json.loads(manifest_file.read_bytes())
    fresh = {entry["path"]: entry for entry in manifest["files"]}
    if len(fresh) != 514:
        raise ValueError(f"Unexpected frontend inventory: {len(fresh)}")
    old_directory = context.parent/"previous-web"
    container = output("docker", "create", "--network=none", "--pull=never", WEB_BASE)
    try:
        subprocess.run(["docker", "cp", container+":/usr/share/nginx/html", str(old_directory)], check=True)
    finally:
        subprocess.run(["docker", "rm", "-v", container], check=True, stdout=subprocess.DEVNULL)
    previous = json.loads((old_directory/"release-manifest.json").read_bytes())
    for entry in previous["files"]:
        name = entry["path"]
        if name in fresh:
            if name.startswith("assets/") and fresh[name] != entry:
                raise ValueError(f"Different file using the previous asset URL: {name}")
            continue
        if not re.fullmatch(r"assets/[\w.-]+-[\w-]{8}\.(js|css)", name, flags=re.ASCII):
            raise ValueError(f"Unexpected retired file: {name}")
        if checksum(old_directory/name) != entry["sha256"]:
            raise ValueError(f"Previous web image failed checksum: {name}")
        shutil.copyfile(old_directory/name, destination/name)
        fresh[name] = entry
    manifest["createdAt"] = BASELINE_TIME
    manifest["files"] = [fresh[name] for name in sorted(fresh)]
    manifest_file.write_bytes((json.dumps(manifest, ensure_ascii=False, indent=2)+"\n").encode())
    if checksum(manifest_file) != WEB_DIGEST:
        raise ValueError(f"Frontend manifest differs from daily baseline: {checksum(manifest_file)}")
    return build_image(context, WEB_BASE, "COPY frontend/ /usr/share/nginx/html/")

def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--module-volume", default="nt-backend-r01_gomod")
    parser.add_argument("--build-volume", default="nt-backend-r01_gobuild")
    parser.add_argument("--release", choices=("2026-11-26", "2026-11-27"), default="2026-11-26")
    parser.add_argument("--component", choices=("server","web","both"))
    args = parser.parse_args()
    latest = args.release == "2026-11-27"
    component = args.component or ("server" if latest else "both")
    if latest and component != "server":
        parser.error("The 2026-11-27 release contains only the server image.")
    parts = ("server","web") if component == "both" else (component,)
    if output("git","status","--porcelain","--untracked-files=normal"):
        raise SystemExit("Run the baseline build in a clean checkout.")
    with tempfile.TemporaryDirectory() as temp:
        for part in parts:
            bases = {"server": RECEIPT_BASE if latest else SERVER_BASE, "web": WEB_BASE}
            base = bases[part]
            if output("docker","image","inspect","-f","{{.Id}}",base) != BASE_IDS[base]:
                raise ValueError(f"Unexpected runtime base image: {base}")
            context = Path(temp)/part
            context.mkdir()
            image = build_server(context, args, base) if part == "server" else build_web(context)
            print(f"{part} payload verified, rebuilt image {image}", flush=True)

if __name__ == "__main__":
    main()
