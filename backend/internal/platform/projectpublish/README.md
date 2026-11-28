# Service-readable application publications

This internal Linux package bridges a root runner's private
[`projectfiles`](../projectfiles/README.md) candidates and an existing non-root
service account. It copies verified bytes into separate root-owned, group-readable
versions. It does not start a service, select a version, create accounts, or grant
remote deployment authorization.

## Trusted caller and filesystem contract

The caller supplies a root-owned 0755, GID 0 deployment parent opened as `*os.Root`.
Provisioning and protecting its ancestors is an installer responsibility: the
service must be able to traverse them, and untrusted users must not be able to
rename/replace them. A path from a browser must not be passed directly to this API.
The source is an already-open root runner's private staging directory, with a
trusted candidate receipt previously fixed by the authorized plan.

`Binding` fixes project ID, deployment-unit ID, application UID and service GID.
IDs are canonical nonzero UUIDs and numeric identities must be nonzero, below
2^31. Calls require effective UID 0 and the permissions/capabilities needed for
ownership changes, directory synchronization and cleanup. Account lookup, group
membership, safe dedicated account/group creation and UID/GID reuse checks belong
to the caller. The binding is a trusted scope assertion, not authentication or
proof that a source artifact belongs to that project.

Access is granted by **GID**, not by a per-user ACL. Every member of that service
group can read the publications. Use separate groups where projects require
isolation; recording a UID does not prevent a different member of the same group
from reading. The application must not have privilege to bypass DAC permissions.

The implementation targets local Linux filesystems with POSIX ownership/modes,
flock, directory fsync and renameat2 NOREPLACE support. Extended POSIX access and
default ACLs are rejected on the supplied parent, unit root, metadata and published
tree. File data is copied; ACLs, capabilities, archive ownership and other xattrs
are not copied. No claim is made for NFS/SMB ACL models, hostile root/mount owners,
SELinux policy compatibility or power-loss behavior of a particular storage stack.

## Layout and permissions

`Provision(ctx, parent, binding)` creates only `unit-<unit UUID>`, binds it once,
and returns its opened root. An existing foreign, incomplete or differently bound
directory is refused. An exactly matching provisioned root is verified and synced.

| Object | Owner/group | Mode | Purpose |
|---|---|---|---|
| Unit root | root/service GID | 0750 | Root-managed version namespace |
| `.binding.json` | root/root | 0600 | Project/unit/account binding |
| `.pending` | root/root | 0700 | Inaccessible preparation area |
| `release-<attempt UUID>` and payload directories | root/service GID | 0550 | Read/search, no application writes |
| Ordinary payload files | root/service GID | 0440 | Read-only data |
| Executable payload files | root/service GID | 0550 | Read/execute |
| `publication.json` in a version | root/root | 0600 | Private manifest and source binding |

The owner remains root; changing owner to the application would allow that
application to chmod its files. Publications are independent copies, not hard
links, and the original private source and its permissions remain unchanged.

## Publish, verify and confirm

`Publish(ctx, source, unitRoot, binding, sourceReceipt)` locks the unit directory,
verifies the source, and creates an exclusive attempt under `.pending`. It copies
bounded ordinary files with per-file digest checks, verifies the source again,
writes the bound manifest, seals file/directory permissions and synchronizes them.
The complete copy is verified before promotion. Even when sealed, it remains
inaccessible behind the root-only `.pending` directory until an atomic
NOREPLACE rename exposes `release-<attempt>`. Both rename parents are synced.

Duplicate final or pending attempts conflict. No existing version or pre-existing
pending reservation is overwritten or removed. Ordinary failures clean only the
copy created by that call and retain cleanup errors. After promotion, sync/errors
return the receipt and `ErrUncertain`, leaving the complete publication in place.
Always check the error; a returned receipt by itself is not a success result.

`Verify(ctx, unitRoot, trustedPublicationReceipt)` checks the exact canonical
manifest, scope/source binding, tree membership, hashes, permissions, ownership,
single-link regular files and absence of extended ACLs. It is a point-in-time
integrity check, not durability confirmation or application health.

`Confirm` additionally synchronizes the verified files, directories and both
promotion parents. It can resolve a retained complete version's uncertain sync
outcome. It never creates missing files, resumes an incomplete attempt or selects
a version. A reserved pending attempt blocks confirmation; a crashed private copy
requires explicit maintenance, not automatic replay or deletion.

Receipt paths are relative: `Directory()` identifies the published version and
`Payload()` its payload. The trusted installer/caller maps that root to a protected
absolute path for systemd. The opened root pins file operations, but cannot ensure
an absolute pathname still names the same directory after an administrator changes
ancestors. Authorization, asset locks and ancestor protection remain required.

## Verification and remaining integration

```powershell
python scripts/project-release/verify-systemd.py --compile-only-windows
```

The script runs publication tests inside the root build container, then real
systemd tests in a separate disposable manager. Actual credential-switched child
processes demonstrate authorized reads, denied writes/chmod/unlink/symlink,
inaccessible source/metadata and rejection of another group. Tests cover inherited
ACL rejection, corruption/link/permission checks, concurrency, interruption and
SIGKILL before/after promotion. The child helpers' top-level skips are deliberate;
their parents launch them as separate processes.

The systemd integration stages real Go ELF archives, publishes v1/v2/bad versions,
switches the private file selector, starts from each actual published directory,
then explicitly restores the v2 selector and service definition after failed
health. The application reads the version from its artifact file and cannot
rewrite it. All private and published copies remain verifiable afterward.

This is still test orchestration, not the production deployment state machine.
There is no disk quota/retention enforcement, writable-data provisioning, account
creation, remote grant handling, secret delivery or Windows ACL implementation.
Each publication consumes a second full payload copy. Linux arm64 and Windows
branches are compiled; this batch does not claim their native execution.

References: [Linux POSIX ACL semantics](https://man7.org/linux/man-pages/man5/acl.5.html)
and [Go rooted file APIs](https://go.dev/blog/osroot).
