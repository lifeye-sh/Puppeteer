# Owned native Windows service adapter

This internal adapter implements typed service definition, installation, verified
inspection, stopped-only replacement, start and stop through the Windows SCM API.
It is not connected to Agent deployment dispatch. Public calls require the actual
LocalSystem process token; an elevated administrator is not treated as that
service identity. Applications use LocalService or NetworkService, never an
implicit LocalSystem default.

Physical service names include the unit UUID and a restricted logical name. The
SCM description binds project/unit IDs and the full definition digest. Inspection
also compares binary command line, account, display/start mode, own-process type,
service SID type and dependency/load-group settings. Recovery actions, recovery
commands, reboot messages and service triggers are refused. This detects drift
relative to a trusted caller's definition; it is not a signature against an SCM
administrator.

Executables use canonical absolute local .exe paths. UNC, device names, ADS,
traversal, quotes and percent expansion in executable paths are rejected.
Arguments use Windows backslash/quote escaping and preserve empty arguments;
percent signs are refused because SCM command lines must not expand environment
references. No shell or PowerShell is used. Arguments are visible in SCM settings
and are unsuitable for secrets. The adapter does not set an application working
directory or custom environment. A console/interpreter program still needs a
service wrapper; installation does not convert it into a native service.

A per-unit Global mutex serializes participating processes. The goroutine remains
on one OS thread while owning the Win32 mutex. An abandoned mutex reports an
uncertain outcome. Caller-owned durable intents and reservations are still
required; the mutex does not prevent a later caller from blindly retrying.

Updates require a stopped service with PID zero and no active dependent services.
New installation refuses a conflicting existing definition. Native creation is
followed by configuration updates; those steps are not atomic. Partial failures
retain the created service and return the intended receipt plus ErrUncertain,
rather than deleting evidence. Start/stop poll SCM state and preserve actual
Win32/service exit codes. Cancellation/deadline failure after a control request is
uncertain and does not prove the SCM operation was cancelled. Synchronous native
RPC calls themselves are not preempted by a Go context.

The installer must secure the application files and ancestor ACLs, bind the
correct service SID, and retain prior definitions. This adapter does not provision
accounts/directories, force-kill arbitrary PIDs, delete services or orchestrate
deployment rollback.

## Validation status

Portable validation/refusal tests pass on Linux. Windows amd64/arm64 compilation
and Windows-targeted go vet pass. An initial Windows amd64 native run passed
command-line round trips, pure SCM configuration drift checks and non-System
refusal without creating/changing services. After the additional percent-argument
and PID checks, portable tests/cross-compilation pass, but the rebuilt native test
executable was denied and then disappeared; the final native rerun is unverified.
No LocalSystem installation/start/stop/upgrade lifecycle is claimed as tested.

The original Docker Windows fixture remains a simulation, not a Windows kernel.
Actual SCM lifecycle and privileged worker integration remain acceptance gates.
The implementation uses the repository's golang.org/x/sys Windows APIs and the
official [CreateService contract](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/nf-winsvc-createservicew)
and [service startup semantics](https://learn.microsoft.com/en-us/windows/win32/services/service-startup).
