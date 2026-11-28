# Project runner contract v1 — read-only probe subset

This package implements wire validation, exact request scope, capability checks,
receipt binding, an immutable attempt state machine, bounded framing and fixed
read-only host collection. Authentication and persistence live in the Agent,
connectivity and projectrelease integrations. It does **not** provide a runner
daemon, SSH adapter, logs or remote locks. No remote action is enabled by importing
this package. The application exposes authorized read-only probe run management;
deployment write operations remain unavailable.

## Wire contract

The protocol name is `project-runner.v1`. The only accepted operation is
`probe.host`. Commands, scripts, environment variables, connection credentials,
download URLs and process exit codes are not part of this subset. Unknown fields
and operations are rejected, rather than silently passed to an executor.

`Request` has these ordered fields, with exact JSON spelling:

| Field | Meaning |
|---|---|
| binding | protocol, requestId, projectId, planId, planSha256, runId, targetId, stepId, actorId, runnerId, leaseEpoch, in that order |
| operation | probe.host |
| platform | os, architecture, in that order |
| issuedAt | UTC issue time |
| deadline | Exclusive UTC deadline, after issuedAt and no more than 2 minutes later |

All IDs are nonzero, lowercase, hyphenated UUIDs. `targetId` identifies the fixed
**asset**, not an address supplied by a client. `runnerId` identifies the selected
authenticated execution identity. `requestId` identifies one immutable attempt;
`runId` and `stepId` are allocated by the durable run store. Epoch is a
positive int64. SHA-256 fields use 64 lowercase hex characters.

The typed platform vocabulary is linux/windows × amd64/arm64. This is a wire
vocabulary, **not** a tested deployment support matrix. `x64`, `aarch64` and other
inventory aliases must be deliberately mapped before creating the request.

Both messages have a 16 KiB limit. Decode rejects duplicate keys (including
escaped aliases), wrong key case, unknown keys, explicit null, invalid UTF-8,
trailing JSON and numeric overflow. Network adapters must additionally bound
reads before allocation; these decoders accept an already bounded byte slice.

`Request.Digest` computes SHA-256 over compact typed JSON in the field order above,
using UTC `Z` times with Go RFC3339Nano formatting (no redundant fractional zeros).
It does not hash the original wire formatting. Valid zero-offset timestamps are
normalized before hashing. There are no arbitrary maps in the canonical message.
Use this implementation on both Go peers or verify another implementation with
the canonical fixtures before interoperating.

## Trust boundary

Decoding and hashing do not authenticate a peer. A trusted integration must:

1. Resolve the actor, project/environment permission, immutable plan, asset and
   current access policy. Verify the IDs and digest against stored records.
2. Authenticate the runner and bind its identity to this asset. Resolve capability
   from that session; do not infer deployment ability from SSH/RDP inventory.
3. Create a fresh `Grant` for the exact binding, request digest, operation and
   platform. Its expiry must cover the entire request deadline. Never decode a
   Grant from a remote response or accept one from a browser.
4. Call `Authorize` before dispatch, and again with fresh trusted context when
   accepting the result. Identity, plan, request, target and epoch must match.

The capability subset currently requires exactly one operation, `probe.host`, and
the exact protocol version. A future extension must explicitly evolve validation.
Neither the grant nor a digest is a signature, remote fence or replay store.

## Receipts and state

A receipt repeats the binding and includes the full request digest, startedAt,
finishedAt, state, and either evidence or a bounded failure code. Successful
evidence contains the observed platform, service manager (systemd/scm/unavailable)
and, on Windows only, an explicit IIS-module-presence boolean. Missing evidence,
cross-platform evidence and arbitrary remote errors are rejected. `succeeded`
means this read-only probe completed; it does not mean deployment is ready.

Failure codes are `probe_failed`, `permission_denied`, `unsupported`. A transport
acknowledgement or HTTP success is never a successful receipt. No synthetic exit
code is created for a probe. Receipt times must fall inside the request window;
completion additionally checks them against local dispatch/receive times. Clock
skew fails closed; synchronized clocks and a policy for diagnosing skew remain
integration requirements.

| Event | From | To |
|---|---|---|
| Begin with valid scope | queued | running |
| Cancel before dispatch | queued | cancelled |
| Valid, timely completion receipt | running | succeeded / failed |
| Cancel after dispatch | running | unknown |
| Lost connection, lease, timeout or controller restart | running | unknown |

`Begin` must be durably committed **before** any network send. Running represents
possible dispatch, not proof that the program started. If the process crashes
between commit and send, recovery must still preserve unknown rather than guess.
`running` and `unknown` require conflict exclusion. Terminal states cannot be
restarted or overwritten; unknown cannot accept a late normal completion. A
separate reconciliation workflow must retain the original unknown event and
append authenticated evidence. Invalid/stale receipts leave state unchanged;
the caller must record Lost if it cannot obtain a valid timely result.

Attempt methods return values; callers must save the returned value. They are not
CAS operations or a concurrency guard. Future storage must atomically compare the
current state/epoch, persist transitions and audit, enforce unique request IDs,
hold resource locks and prevent old workers operating on the target. Repeated
calls on separate copies are not durable deduplication. This package deliberately
does not claim that the existing jobs database lease supplies a remote fence.

## Validation

Run `go test ./internal/platform/projectrunner -count=1 -cover` and
`go vet ./internal/platform/projectrunner` from backend. Fuzz targets are
`FuzzDecodeRequest` and `FuzzDecodeReceipt`; run each separately with `-run '^$'`
and a bounded `-fuzztime`. The tests perform no connections or service changes.

The controller-side `projectrelease.ProbeStore` persists single-target probe
runs, requests, receipts, events and conflict reservations in schema 123.
Schema 124 adds explicit Agent host binding in M05. `project-probe.v1` streams
reuse the authenticated Agent connection and carry a `ProbeMessage` containing
type, connectionEpoch and request. The connection epoch is separate from the
immutable attempt lease epoch. Four-byte big-endian framing rejects zero and
over-16-KiB lengths before allocation; the wrapper uses strict JSON validation.

The operator binding and local `Config.probeAssetId` must agree. A forwarding
route (`assets.agent_id`) is never a host identity assertion. The transport
checks live identity, binding/asset versions and current actor access before
sending, periodically during the stream, and after receipt. Errors after durable
dispatch become unknown and retain the asset reservation. The Agent's bounded
per-connection replay cache is not durable deduplication or a remote fence.

`CollectHost` reads the executable's OS/architecture, `/run/systemd/system` on
Linux, or SCM CONNECT access and fixed PowerShell module directories on Windows.
It runs no subprocesses and accepts no paths, addresses or commands. Module
presence does not prove IIS is enabled or a site can be published. Windows Agent
installation remains disabled pending private ACL and service lifecycle work;
native collector tests do not establish end-to-end Windows deployment support.

Operator binding settings are available under Agent gateways (capability revision
103); they require fresh password/MFA proof and matching binding/asset versions.
Revoked devices may be unbound to release the unique asset reservation. This does
not configure the Agent's local opt-in or trigger a probe.

Schema 125 adds a supervised, bounded controller expiry scan. Startup/resume scans
immediately, then waits five seconds between passes. Queue expiry cancels; dispatch
expiry preserves unknown reservations. Locked/corrupt records do not block later
pages. Shutdown rolls back pending transactions; no network work is replayed.

PDR-03 still needs remote output
logs, deployment reconciliation, Windows Agent installation and deployment-specific remote
locks. Do not register deployment routes until those gates have independent
implementation and acceptance evidence. See the [channel acceptance record](../../../../docs/backend/acceptance/PDR-03-agent-probe-channel.md).

The sibling [projectfiles package](../projectfiles/README.md) now provides Linux
candidate preparation, verification and a durable local file-version selector,
including explicit reconciliation, as internal building blocks. These do not
extend this wire protocol, accept remote grants or enable deployment dispatch.

The sibling [projectprocess package](../projectprocess/README.md) supplies
non-root foreground process supervision and startup health checks. Its Docker
acceptance exercises real Go/Python/Node.js processes and explicit file rollback;
it is not a durable service manager and is not dispatched by this protocol.

The [projectsystemd adapter](../projectsystemd/README.md) adds owned system-unit
installation and lifecycle operations, tested against a real disposable manager.
It remains internal: payload account access, durable deployment orchestration,
authorization and remote dispatch are not supplied by that adapter.

The [projectpublish package](../projectpublish/README.md) now bridges verified
private candidates to root-owned service-readable versions. It has real UID/GID
and systemd tests, but remains behind the same authorization/dispatch boundary.

The systemd adapter also has a local durable operation journal: request intent is
saved before calling the manager, duplicate successes return historical receipts,
and unresolved operations block successors. This does not extend this protocol,
provide remote fencing or enable deployment dispatch. See the
[journal acceptance](../../../../docs/backend/acceptance/PDR-04-service-operation-journal.md).
