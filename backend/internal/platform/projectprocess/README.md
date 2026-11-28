# Foreground application process primitive

This internal package starts an authorized, foreground Linux application as the
current **non-root** identity, checks startup health, and owns its lifetime. It
does not install systemd units, survive an Agent restart, create Windows services,
or expose an HTTP/Agent execution command. It is not an application sandbox.

## Caller contract

Use a private, caller-verified payload root, normally obtained from
[`projectfiles.OpenCurrent`](../projectfiles/README.md). Independently authorize
the actor, plan, artifact and asset; validate the intended executable and runtime;
reserve capacity and serialize deployment operations before calling `Start`.
There is no durable process ownership/replay record or cross-call resource lock.
Two calls to Start create two processes, even with identical specifications.

The payload root must belong to the effective UID with mode 0700. UID 0 is refused;
the package does not switch accounts or provision application identities. The
caller supplies exactly one executable:

- `PayloadExecutable`: a relative path to a native ELF in the verified payload.
- `Executable`: an absolute path to a trusted installed ELF runtime, such as
  Python or Node.js, with the payload script supplied as an argument.

There is no PATH search, implicit shell or shebang execution. Argument strings
are passed directly; no interpolation is done. Explicit interpreter commands can
execute arbitrary authorized application code. Environment entries are validated,
copied, bounded and complete: no platform environment is inherited. The command
and environment are not a secret delivery mechanism; runtime secrets still need
the future executioner's protected configuration flow.

The executable inode and working directory are pinned with open descriptors.
The binary executes through `/proc/self/fd/4`; argv[0] keeps the configured name
for interpreter compatibility. Go performs chdir before remapping ExtraFiles,
so chdir uses the inherited parent directory descriptor. `/proc` and executable
mounts must be available. Special/set-ID files and non-ELF entrypoints are refused.
Directory rooting controls preparation and working-directory selection only;
the application itself can access everything its UID and container allow.

## Lifetime and results

`Start(ctx, payload, spec)` returns a `*Process` after startup health succeeds,
or an error after cleaning up a failed startup. The context remains the lifetime
owner after Start returns. Cancel it or call `Stop`, then `Wait` before releasing
the reservation. `Stop` and `Wait` can be called concurrently and repeatedly.
The payload root may be closed after Start returns; the child has its own cwd.

The child runs in a new process group. Cancellation/startup failure sends SIGTERM,
waits StopTimeout, then escalates to SIGKILL. Exit observation uses waitid with
WNOWAIT: the leader remains unreaped until remaining group members have been
signaled, preventing reuse of the leader's process-group ID during cleanup. Only
the newly created child/group is targeted; no caller-supplied PID is accepted.
The direct child is reaped before completion. Orphaned descendants need the host's
init/subreaper; container acceptance uses `--init`.

The creating goroutine keeps its OS thread until reaping. Pdeathsig kills the
direct child if that thread or the supervisor process dies. It does not guarantee
cleanup of descendants after supervisor death, descendants that escape the group,
or a program that changes its own parent-death behavior. Full persistent service
containment requires the future systemd/cgroup adapter. Kernel uninterruptible
sleep can delay exit even after SIGKILL; StopTimeout is the escalation threshold,
not a hard guarantee of completed cleanup by that deadline.

`Result` records whether startup ever became ready, whether the leader required
forced termination, its exit code (-1 when signaled/unavailable), and a bounded
category error. Explicit Stop normally returns context cancellation. Natural
exit, including exit 0, is an exit event rather than proof of service health.
Readiness is a startup observation; it is not continuous health monitoring.
`Start` sends stdout and stderr to `/dev/null`.

## One-shot tasks

`RunTask(ctx, work, spec, stdout, stderr)` waits for a local foreground task
and its output collectors. Supply a private working directory, an explicit
program and environment, `Health{Kind: "none"}`, and a context with the
task's deadline. The same descriptor checks and process-group cleanup apply.
Provide bounded writers that return promptly. A nil writer discards its
stream. The caller controls how much output to retain and who can read it.

On ordinary exit, `Result.Err` is nil and `ExitCode` contains the program's
status, including nonzero codes. The caller applies the frozen success
conditions. Signal termination returns `ErrSignaled`. Cancellation and timeout
preserve the context error. `ErrCleanup` indicates incomplete collection or
process cleanup. After the group exits, each output pipe has a one-second
drain limit if another process still holds its write descriptor.

## Health checks

`WaitHealthy` supports TCP and HTTP(S) only on 127.0.0.1, with bounded retries,
per-attempt timeout and cancellable intervals. HTTP uses no environment proxy,
DNS, redirect following or automatic decompression. TLS verification is enabled.
Paths have no authority, query or fragment; response headers and body are each
bounded to 16 KiB. Returned errors contain no raw response, URL, command or env.
An optional response SHA-256 can check expected application/version evidence.

The first successful attempt is ready; Attempts and StartTimeout both limit
startup, and the first exhausted limit wins. Choose a retry budget that allows
cold interpreter startup. A port/status response alone does not establish socket
ownership or distinguish a different application already listening there. The
future adapter must check port allocation and stronger instance identity where
required. Even a successful probe and a live child cannot guarantee future health.

## Reproducible Docker verification

From the repository root, with Docker and the cached lab images/module volumes:

```powershell
python scripts/project-release/verify-processes.py
```

The script uses pinned images, no container network access, UID/GID 10001, no
capabilities, no-new-privileges, a read-only container root, and an isolated
executable tmpfs. It builds tests, runs Go and Python checks, runs Node.js checks,
and on Windows runs the native refusal test. Linux arm64 is compiled only.
Reports and logs go to `.local/pdr/phase1-lab/process-checks/`; only temporary
random-name test containers are removed. Existing lab services are untouched.

Integration tests stage a real Go ELF and v1/v2/bad payloads, select and start
each version, stop the owned process, reject the unhealthy version, explicitly
roll the file selector back, and restart v2. This sequence is test orchestration,
not a durable production deployment state machine. Separate tests cover Python
and Node.js, environment isolation, literal arguments, concurrent Stop, forced
termination, same-group descendants, and killing the supervisor process.

Implementation references: Go [`os/exec`](https://pkg.go.dev/os/exec),
[`SysProcAttr`](https://pkg.go.dev/syscall#SysProcAttr) and
[`http.Transport`](https://pkg.go.dev/net/http#Transport).
