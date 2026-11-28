# Managed Compose application definitions

This internal package accepts typed Linux application settings and renders
deterministic Compose JSON. The project API stores the same configuration in
runtime settings and immutable plan snapshots. It does not accept arbitrary YAML,
host bind mounts, Docker sockets, build directives, privileged containers or
external networks. All images use explicit registry/repository@sha256 references.

Services have a nonzero numeric UID/GID, memory/CPU/PID limits, bounded command
arguments, restart policy and optional IPv4 TCP/UDP port mappings. Duplicate and
wildcard-overlapping host sockets are rejected. Root filesystems are read-only;
/tmp is a bounded tmpfs. Capabilities are dropped, no-new-privileges is set, and
Docker JSON logs rotate at 10 MiB with two files. Named persistent data volumes,
secret injection and registry pulls are not implemented by this adapter yet.

Render fixes the Compose project name to nt-pdr-<unit UUID>. Container labels bind
project, unit and typed configuration digest. The persistent default network
binds project and unit without a version digest so upgrades can reuse it. Dollar
signs in arguments are escaped for Compose interpolation; command arrays retain
argument boundaries and do not add a shell.

Client is a low-level adapter for a trusted local Docker daemon. The installer
supplies absolute Docker binary/config/work directories and a unix/npipe endpoint.
Deployment input cannot supply these paths. The client bounds command output,
deadlines and the inherited environment; it does not use remote TCP Docker
endpoints. Its callers must hold a durable unit lock and save intent/results.
Linux Agents can enable the adapter for a specific project and deployment unit. The file-release coordinator validates the ZIP manifest against the plan and holds the local execution lock across Apply and VerifyReady. See the [Agent deployment guide](../../../../docs/backend/acceptance/PDR-05-compose-agent-deployment.md).

- Apply requires digest-pinned images already cached on the target and checks
  Linux/architecture plus absence of image-declared anonymous data volumes.
  First deployment refuses existing resources. Updates require the trusted prior
  configuration and an unchanged set of service names.
- Inspect checks project/unit/configuration labels, actual image/user/command,
  privilege flags, mounts, capabilities and resource settings. It reports
  container status; it does not infer current application health.
- Stop retains containers and network. Remove explicitly removes only the
  verified Compose project, without deleting images or volumes.
- Mutation failures are uncertain: the caller must inspect, not automatically
  replay. A current running container may exit immediately afterwards. Compose
  up --wait without a healthcheck is not application readiness; the deployment
  workflow must separately verify process/app health before recording success.

Labels and local locks do not protect against a malicious Docker administrator.
The package does not provide remote fencing, authentication, durable operation
deduplication, automatic rollback or persistent data migration.

## Verification

Run python scripts/project-release/verify-compose.py from the repository root.
It renders the typed configuration in a network-disabled build container, then
uses fixed host CLI commands for one randomly allocated Compose project. No
Docker socket is exposed to a test container. The script verifies actual
non-root HTTP responses, literal arguments, unchanged-config reuse, v1/v2
replacement, real exit code 9, rollback, stop/restart and resource policies.
It feeds native container evidence back to the Go ownership checker in an
offline container, including rejection of changed ownership and privileges.

The Go client lifecycle test also runs against Docker Desktop's Linux daemon
from a native Windows test binary. It creates one randomized Compose project
and covers upgrade, stale-definition refusal, stop, restart, exit code 9 and
recovery. The release coordinator and TLS transport are verified separately in
the PostgreSQL integration test. See the Agent deployment guide for the tested
matrix.

The renderer follows the official [Compose services reference](https://docs.docker.com/reference/compose-file/services/);
native model verification uses [docker compose config](https://docs.docker.com/reference/cli/docker/compose/config/).
