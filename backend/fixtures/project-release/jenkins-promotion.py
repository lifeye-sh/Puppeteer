"""Run inside the isolated Jenkins freestyle build, using the shipped sender twice."""
import datetime
import json
import os
from pathlib import Path
import subprocess
import sys
from urllib.parse import urlsplit
import uuid


def canonical_uuid(value):
    return isinstance(value, str) and str(uuid.UUID(value)) == value


def run():
    credentials = Path("/run/pdr12")
    config = json.loads((credentials / "hook.json").read_text(encoding="utf-8"))
    hook_id = config["hookId"]
    delivery_id = config["deliveryId"]
    url = urlsplit(config["url"])
    if (not canonical_uuid(hook_id) or not canonical_uuid(delivery_id)
            or url.scheme != "https" or url.netloc != "pdr12-control:18443"
            or url.path != f"/api/project-hooks/{hook_id}/deliver" or url.query or url.fragment):
        raise ValueError("unexpected isolated fixture endpoint")
    env = dict(os.environ)
    env["NT_PLAN_WEBHOOK_SECRET"] = (credentials / "secret").read_bytes().decode("utf-8")
    args = [sys.executable, "-B", "/fixtures/send-plan-webhook.py",
            config["url"], delivery_id, "--ca-file", str(credentials / "ca.pem")]
    deliveries = []
    for replayed in (False, True):
        result = subprocess.run(args, env=env, capture_output=True, timeout=40, check=False)
        if result.returncode != 0:
            # The public sender emits only a fixed class of error or HTTP status here.
            detail = result.stderr.decode("utf-8", "replace").strip()
            if detail.startswith("Delivery failed (HTTP ") or detail.startswith("HTTPS delivery failed ("):
                print("PDR12: " + detail[:90], file=sys.stderr)
            raise RuntimeError("delivery failed")
        receipt = json.loads(result.stdout)
        if not canonical_uuid(receipt["planId"]) or receipt["replayed"] is not replayed:
            raise ValueError("unexpected replay receipt")
        deliveries.append({"httpStatus": 200, "planId": receipt["planId"], "replayed": replayed})
    if deliveries[0]["planId"] != deliveries[1]["planId"]:
        raise ValueError("different production drafts")
    evidence = {"job": os.environ["JOB_NAME"], "build": int(os.environ["BUILD_NUMBER"]),
                "finishedAtUtc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
                "hookId": hook_id, "deliveryId": delivery_id, "deliveries": deliveries}
    Path("promotion-receipt.json").write_text(json.dumps(evidence, indent=2) + "\n", encoding="utf-8")
    print("PDR12: two HTTPS deliveries returned the same draft")


if __name__ == "__main__":
    try:
        run()
    except (OSError, UnicodeError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError) as exc:
        sys.exit("PDR12: promotion acceptance failed (" + type(exc).__name__ + ")")
