# Linux file releases

This package implements candidate preparation, verification and a durable local
file-version selector. No Agent operation or HTTP deployment route calls it yet.
It never runs archive contents, installs/restarts services or deletes old releases.
There is no `current` symlink: consumers explicitly call `OpenCurrent` to open the
selected payload. Non-Linux builds return `ErrUnsupported` before file access.

## Caller contract

The trusted caller supplies an already-open `*os.Root` for a dedicated staging
directory. The directory must belong to the effective UID, have mode 0700, and
have no setuid/setgid/sticky bits. Provisioning and protection of that directory
and its ancestors belong to runner installation. Do not pass a directory chosen
by an untrusted peer, a live application directory, or an arbitrary deployment
path directly from a browser.

The caller must independently authorize actor/project/plan/asset, pin the expected
artifact SHA-256 and attempt ID, bind the root to the deployment unit, enforce
total disk/concurrency quotas, and retain a trusted receipt. This package is not
a remote authentication boundary, grant or lease fence. Local switch requests
have durable replay records; Stage requests still return a conflict on duplicates.
It does not defend against a malicious process with the same UID, root access,
or mount administration. Payload files are intentionally private to the runner;
the [projectpublish package](../projectpublish/README.md) can create separate
root-owned, service-group-readable copies for application identities. It does not
change these private candidates or their permission contract.

## Stage

`Stage(ctx, root, Input{AttemptID, ArtifactSHA256}, zipBytes)`:

1. Validates a nonzero lowercase UUID and lowercase SHA-256, copies at most 32 MiB
   of supplied bytes, and checks the pinned digest before writing. The caller
   must not mutate the input concurrently during the copy.
2. Exclusively creates `pending-<attemptId>`. An existing pending or final path
   is `ErrConflict`, including a previous identical attempt. It is never erased,
   overwritten or interpreted as permission to retry.
3. Uses the same `artifactzip.Walk` validator as control-plane artifact inspection:
   at most 2,000 ZIP entries, 128 MiB expanded data, bounded central directory,
   portable names, depth 32, no links/special files, case collisions, traversal,
   ZIP64, split archives, encrypted entries, or invalid CRC/actual sizes.
4. Writes into `payload/` through rooted operations. Directories use 0700;
   ordinary files use 0600, or 0700 when the archive has any executable bit.
   Special bits, archive ownership and timestamps are not restored. A path
   accepted by the portable format may still fail the target filesystem's
   component-length or other native limits; that failure aborts preparation.
5. Saves sorted `manifest.json` containing the attempt/artifact binding and each
   explicit entry's path, kind, size, normalized mode, and file SHA-256. The
   manifest is capped at 16 MiB. The receipt also pins its SHA-256 and counts.
6. Synchronizes files and directories, then promotes the pending directory to
   `stage-<attemptId>` with Linux `renameat2(RENAME_NOREPLACE)`. There is no
   destructive fallback on unsupported filesystems. Finally syncs the root.

Ordinary failures clean only the pending directory created by that call;
cleanup failures remain in the returned error. Cancellation is checked during
reading, between entries, while syncing directories and before promotion. Once
promotion starts, a late cancellation does not undo it.

If promotion succeeds but the final root sync fails, Stage returns the receipt
**and** `ErrUncertain`; it retains the candidate. Do not treat directory presence
or a subsequent successful Verify as resolving a failed durability sync. The
future orchestration layer must keep the run uncertain and reconcile it. Process
termination may leave a pending directory or a final candidate without a saved
receipt; this package does not automatically clean or replay either case.

## Verify

`Verify(ctx, root, trustedReceipt)` reads the bounded manifest, checks its digest
and binding, and walks the exact expected tree. It rejects missing/extra paths,
soft links, nonregular files, hard-linked files, wrong owner/permissions, changed
sizes or file contents. The manifest itself is also rehashed during the walk.
No payload is executed. The result is a read-only integrity check, not a lock or
a guarantee that another privileged writer cannot change files afterward.

Callers must persist the receipt through a trusted control-plane/runner record;
do not construct it from attacker-controlled metadata and call that verification.
The local version selector below revalidates a target before selecting it. Remote
release execution still needs authorization, leases, service lifecycle and health
evaluation.

## Select and roll back a file version

`InitRelease(ctx, root, ReleaseOwner{ProjectID, UnitID})` exclusively initializes
the root's owner and empty history. Both IDs must be nonzero lowercase UUIDs.
An existing root cannot be reassigned by supplying a different owner. This is a
trusted caller's scope assertion, not proof of authorization.

`SwitchRelease(ctx, root, SwitchRequest{RequestID, Owner, ExpectedRevision,
Action, Candidate})` accepts `activate` with a trusted candidate receipt, or
`rollback` without a candidate to select the previous receipt. It verifies the
target before changing state. Rollback swaps current/previous; it does not delete
either payload. A damaged current payload can still be rolled back to a valid
previous candidate. Service state is outside this operation.

All release metadata operations lock the directory inode with Linux `flock`;
waiting observes context cancellation. The lock covers participating processes,
not arbitrary writers. A revision compare-and-swap prevents stale changes. The
same request ID and exact request return the original historical result, even
after newer switches; a changed request with that ID conflicts. Use
`InspectRelease` for the current metadata and pending request ID.

The canonical `release-state.json` contains the owner and up to 128 transition
records. Current/previous are derived from that single history; no independent
pointer file can drift. New requests are refused at capacity, including rollback;
old requests remain replayable. There is no history eviction, archival or release
retention cleanup yet. Plan capacity before exposing this primitive to users.

Each mutation writes and syncs a private temporary file, atomically renames it,
then syncs the parent directory. Before changing state, `release-intent.json`
records the request and hashes of the exact before/applied/not-applied states.
Only after synchronizing the new state is the intent removed and the root synced.
Metadata must be canonical JSON, regular single-link files, owned by the runner
with mode 0600, and bounded to 256 KiB. Unexpected or inconsistent metadata blocks
operations. Crashes can leave temporary files; no automatic scavenging is done.

`OpenCurrent` refuses an unresolved intent, verifies the current payload, and
returns an opened payload root plus its revision. New consumers see the selected
version; existing handles remain pinned to the earlier directory. It does not
reload an existing application or revoke old handles. Integrity is checked at
open time, not continuously.

## Explicit reconciliation

An error after the intent may return `ErrUncertain`. While an intent exists, new
switches and `OpenCurrent` fail with `ErrReleasePending`. Call
`ReconcileRelease(ctx, root, owner, requestID)` only for the intended request:

- Exact before-state: record `not_applied` without executing the switch.
- Exact applied-state: confirm the existing `applied` result.
- Exact not-applied-state: finish an interrupted reconciliation.
- Any mismatch: fail closed and preserve evidence; do not guess from directories.

Reconciliation syncs the state and root before removing the intent. Both applied
and not-applied decisions consume one revision; retrying an aborted request keeps
its original not-applied result. A later attempt needs a new ID and revision.
Repeated reconciliation of a completed request synchronizes and returns its
historical outcome. This API reconciles selection metadata, not application health
or the earlier Stage promotion. `applied` never means that an application started
or became healthy. Payload verification still occurs on a subsequent open/switch.

## Validation

From `backend`:

```sh
go test ./internal/platform/artifactzip ./internal/platform/projectfiles ./internal/modules/projectrelease -count=1
go vet ./internal/platform/artifactzip ./internal/platform/projectfiles ./internal/modules/projectrelease
# With an isolated NT_TEST_DATABASE_URL:
go test ./internal/application -run '^TestProjectArtifactDownloadToFileCandidate$' -count=1
```

Linux tests create real temporary files and exercise cancellation, concurrent
attempts, late ZIP failure, filesystem creation failure, ancestor renaming and
content/link/permission tampering. Selector tests cover HTTP consumers reading
v1/v2/rollback, pinned handles, replay, conflicting requests, capacity, cancellation,
metadata corruption and real subprocess SIGKILL at three switch boundaries. An
interrupted abort is reconstructed separately. Both normal and non-root Docker
execution were verified. Tests do not demonstrate power-loss recovery, disk-full
behavior, network filesystem durability, or a real Agent deployment.

The rooted-file boundary follows the Go [os.Root documentation](https://pkg.go.dev/os#Root)
and [traversal-resistant API guidance](https://go.dev/blog/osroot). `os.Root` does
not itself prevent mount traversal or make a directory immutable.
