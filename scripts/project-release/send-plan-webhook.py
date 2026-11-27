#!/usr/bin/env python3
"""Request a production promotion draft from a configured project webhook."""
import argparse
import hashlib
import hmac
import http.client
import json
import os
import re
import ssl
import sys
import time
from urllib.parse import urlsplit


UUID = r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
ENDPOINT = re.compile(r"/api/project-hooks/(" + UUID + r")/deliver")
BODY = b'{"event":"promote"}'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("endpoint", help="HTTPS delivery URL from the project webhook")
    parser.add_argument("delivery_id", help="lowercase UUID, reused for retries of the same event")
    parser.add_argument("--ca-file", help="PEM CA bundle for an internal HTTPS endpoint")
    args = parser.parse_args()
    try:
        url = urlsplit(args.endpoint)
        port = url.port
        host = url.hostname
    except ValueError:
        parser.error("invalid delivery URL")
    route = ENDPOINT.fullmatch(url.path)
    if (url.scheme != "https" or not host or url.username is not None or url.query
            or url.fragment or not route or port == 0):
        parser.error("use the HTTPS delivery URL from the project webhook")
    if not re.fullmatch(UUID, args.delivery_id):
        parser.error("delivery_id must be a lowercase UUID")
    secret = os.environ.get("NT_PLAN_WEBHOOK_SECRET", "").encode("utf-8")
    if len(secret) < 32:
        parser.error("set NT_PLAN_WEBHOOK_SECRET to the configured project secret (at least 32 UTF-8 bytes)")

    timestamp = str(int(time.time()))
    prefix = f"pdr-plan-v1\n{route[1]}\n{args.delivery_id}\n{timestamp}\n".encode("ascii")
    signature = hmac.new(secret, prefix + BODY, hashlib.sha256).hexdigest()
    headers = {"Content-Type": "application/json", "X-NT-Delivery": args.delivery_id,
               "X-NT-Timestamp": timestamp, "X-NT-Signature": "sha256=" + signature}
    context = ssl.create_default_context(cafile=args.ca_file)
    connection = http.client.HTTPSConnection(host, port, timeout=30, context=context)
    try:
        connection.request("POST", url.path, body=BODY, headers=headers)
        response = connection.getresponse()
        if response.status != 200:
            sys.exit(f"Delivery failed (HTTP {response.status})")
        payload = response.read(4097)
    finally:
        connection.close()
    try:
        receipt = json.loads(payload) if len(payload) <= 4096 else None
        if (not isinstance(receipt, dict) or not isinstance(receipt.get("planId"), str)
                or not re.fullmatch(UUID, receipt["planId"]) or not isinstance(receipt.get("replayed"), bool)):
            raise ValueError
    except (ValueError, UnicodeError):
        sys.exit("Invalid webhook receipt")
    print(json.dumps({"planId": receipt["planId"], "replayed": receipt["replayed"]}))


if __name__ == "__main__":
    try:
        main()
    except (OSError, http.client.HTTPException) as exc:
        sys.exit(f"HTTPS delivery failed ({type(exc).__name__})")
