# Owned systemd service adapter

This internal Linux adapter installs and controls a dedicated system service.
The public Agent protocol and HTTP deployment routes do not call it. It requires
a trusted root caller and an existing non-root application account. An optional
durable operation journal now surrounds service calls; this is not a complete
deployment transaction, user authorization, account creation or payload access
provisioning.

## Definition and ownership

`Render(Spec)` produces deterministic unit bytes and a SHA-256 receipt. Physical
names are `nt-pdr-<unit UUID>-<logical name>.service`; the header binds both project
and unit UUIDs. A logical name is not an arbitrary native system service name.
The caller must retain the trusted receipt and the previous Spec for recovery.

Definitions use Type=exec, a non-root User/Group, explicit executable and working
directory, restart policy, startup/stop limits, control-group termination and a
fixed restart rate limit. They also set NoNewPrivileges, PrivateTmp, ProtectHome,
ProtectSystem=strict, empty capability sets, UMask=0077 and requested memory/task/
CPU limits. Unit files contain no shell wrapper. Arguments are quoted with
separate escaping for systemd specifiers and variable expansion. Empty arguments,
spaces, quotes, backslashes, dollar signs and percent signs were verified against
the real manager. Control characters are refused. Executable/directory paths
must be canonical absolute paths without dollar signs, quotes or backslashes.

No environment or credential material is embedded by this interface. Arguments
and paths appear in a root-owned **0644** unit file and are not suitable for
secrets. stdout/stderr are disabled until a protected logging design is connected.
The service receives systemd's normal manager environment, not a guaranteed empty
environment. Account lookup currently follows the Go build's local account lookup;
the resolved UID and primary/configured GID must be nonzero.

The application must already be accessible to its service account and compatible
with a read-only system filesystem and private temporary directory. This is not
the same as handing systemd the root runner's private 0700 staging directory.
The [projectpublish package](../projectpublish/README.md) now supplies separate
root-owned, service-group-readable versions from trusted private candidates, with
a real systemd integration test. The caller must resolve the correct account/GID,
protect deployment ancestors and connect publication to the durable execution
flow. Writable data directories and automatic account creation remain pending.

## Operations

- `Install`: refuses an existing different file, loaded vendor/runtime unit,
  alias or transient unit. Saves a new definition exclusively and reloads the
  manager. Identical installed definitions are observed without restarting them.
- `Inspect`: verifies the receipt against current file bytes, root ownership,
  mode, single-link regular-file status, and the loaded manager's fragment path,
  aliases, transient flag and drop-ins. Any externally loaded override is refused.
  Reports states, PID, invocation ID, restart count, reload flag and pending job.
- `Start` / `Stop`: operate only on the verified service, using job-mode=fail so
  an existing job is not silently replaced. Starting an already running service
  returns its observed state; this does not mean its application is healthy.
- `Replace`: compares the old receipt, requires a stopped/failed unit with no
  main/control PID, job or retained cgroup, then atomically replaces its definition
  and reloads. The project/unit/name identity cannot change through this operation.
- `SetEnabled`: explicitly enables/disables boot links for the verified unit;
  neither operation implicitly starts or stops it.
- `Reload`: explicitly reconciles a valid installed definition with manager
  configuration after a reload failure/interruption. It does not restart a service.

Calls lock the `/etc/systemd/system` directory inode to serialize participating
adapter processes. This is not a lock against administrators or other root
writers. The directory must be root-owned, non-symlink and not group/world
writable. Unit reads reject links and unexpected metadata. File updates use an
exclusive temporary inode, file sync, atomic rename and parent-directory sync;
new installs use renameat2 NOREPLACE. Temporary files from process death are not
automatically scavenged. No unit deletion, automatic adoption or reset-failed
operation is exposed.

## Uncertain outcomes and deployment integration

The systemctl process receives bounded output capture, an explicit environment
and a 90-second command limit, additionally bounded by the caller context.
Killing or timing out the client does **not** cancel a systemd job already queued.
Mutation command failures return `ErrUncertain`; inspect the actual state before
deciding what to do next. A pending job prevents a new action. An unresolved
daemon reload can leave a new definition on disk; retain its returned receipt
and explicitly Inspect/Reload rather than deleting evidence or blind retrying.

The direct adapter calls do not record request IDs. Use the optional journal below
to persist service intents and results. The caller must still retain prior
definition/boot state, hold the asset lease, and arrange upgrade/rollback
sequencing. For a healthy upgrade it must stop the
old service, change verified application files and definition, start, then check
application health separately. On failure it must stop the candidate, restore
the previous verified definition/files, start the old version and recheck it.
Boot enablement during an upgrade is a separate policy decision. Do not infer
application/version identity or health merely from ActiveState=active.

Systemd owns the service beyond the adapter process's lifetime. The adapter does
not infer a PID from a file or signal arbitrary PIDs. Requested resource limits
are rendered policy, not proof that host controllers can enforce them; remote
preflight still needs to validate controllers and resources. No untrusted-code
sandbox, malicious-root defense or power-loss durability claim is made. Boot link
durability is managed by systemd and has not been power-loss tested.

## Durable local service operations

The journal APIs are Linux-only and require effective UID 0. A trusted installer
must supply one stable local-filesystem root per deployment unit, owned by
root/root with mode 0700 and no POSIX access/default ACL. Protect its ancestors;
never accept a caller-selected directory from an HTTP request. All cooperating
executors for a unit must use the same directory inode. Switching roots, deleting
records or restoring an older backup loses deduplication and is not a supported
recovery operation.

- InitOperations binds an empty directory to the exact project/unit/service
  identity. Existing journals are validated, never rebound or reset.
- ExecuteRecorded accepts install, replace, start, stop and reload. It records
  request/run/step UUIDs, plan digest, expected revision, intended receipt and
  definition/previous receipt. Those values are trusted correlation data, not
  authentication or a signed plan. No arbitrary script or boot-enablement action
  is accepted by this interface.
- Before calling the adapter it saves a running intent by file sync, atomic
  rename and parent sync. A directory flock spans admission, execution and result
  persistence. A successful call then stores the adapter snapshot as succeeded.
  Revision counts admitted operations; completing one does not increment it again.
- An exact duplicate returns its historical successful record without invoking
  systemd, even after later operations or restart. Changed data under the same
  request ID and stale revisions are rejected. Historical success is not current
  service state, application health or proof that a particular version is running.
- Any error after admission is conservatively unknown, including adapter errors
  that may have occurred before a side effect. Lost completion persistence retains
  the intent. InspectOperations waits for the executor lock; a running intent
  found after acquiring it is returned as unknown without rewriting the evidence.
  Neither inspection nor initialization calls systemd.
- An unresolved tail blocks every new operation. Duplicates of that request
  return ErrUncertain, never replay it. There is deliberately no clear/resume
  API yet. A systemctl subprocess or manager job may outlive a killed caller;
  observing an idle service alone cannot safely clear the reservation.

The root-only 0600 operations.json holds canonical, bounded JSON. Reads reject
unknown/duplicate fields, incompatible scope, invalid history, links and unsafe
metadata. This is corruption detection, not a signature against malicious root.
Before returning a replay or admitting a successor, the current file and parent
are synchronized, including a prior rename whose sync may have been interrupted.
History is limited to 128 operations and 4 MiB, with completion space reserved
before admission. Capacity exhaustion refuses new work and retains old receipts;
there is no automatic pruning or temporary-file scavenging.

Caller input must not be mutated concurrently. Arguments/definitions are stored
in the private journal but also rendered into 0644 service files; they remain
unsuitable for secrets. File selectors, publication, application health and boot
links are not atomically committed with this journal. This is local serialization,
not remote fencing, an asset lease, controller run persistence, automatic rollback,
or a power-loss guarantee. Direct adapter calls bypass this journal and must not
be mixed into an eventual managed execution flow.

## Acceptance

From the repository root:

```powershell
python scripts/project-release/verify-systemd.py --compile-only-windows
```

The script resolves the locally cached `puppeteer/deployd-systemd-test:local`
image to its immutable ID (override with `--systemd-image`). It uses a temporary
manager container with no network, private cgroup namespace, SYS_ADMIN/SYS_RESOURCE
and an unconfined seccomp profile for systemd's namespace operations. It does not
use privileged mode, a host Docker socket, host cgroup mounts or host bind mounts
in the manager container. The build container uses the repository and existing Go
caches. Only the script's random-name containers are removed.

Real systemd 257 acceptance covers native parser verification, Go service lifecycle,
literal arguments, non-root execution, crash restart, upgrade, unhealthy candidate
rollback, modified/unowned unit rejection, stop timeout reconciliation, Python
interpreter hosting, and enabled-service recovery after container restart. That
sequence is test orchestration, not a production automatic rollback state machine.
The publication upgrade/rollback fixture now records and replays all 11 service
operations through the journal. A separate test verifies that these records and
historical deduplication survive manager-container restart. Real SIGKILL tests
cover durable intent before start and actual service start before completion
persistence; both retain unknown and block duplicate/successor effects. Local
tests also cover concurrency, corrupt history, capacity, cancellation and failed
completion serialization. See the [operation journal acceptance](../../../../docs/backend/acceptance/PDR-04-service-operation-journal.md).

`--compile-only-windows` explicitly keeps Windows native verification unverified;
the Windows test executable is built and checked inside the Linux builder. Omit
it on a Windows host to also attempt the native refusal tests. Linux arm64 is
compiled only. Reports/logs are under `.local/pdr/phase1-lab/systemd-checks/`.

References: [systemd.service](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html),
[systemd.exec](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html),
[manager interface](https://www.freedesktop.org/software/systemd/man/latest/org.freedesktop.systemd1.html).
