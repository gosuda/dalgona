# Harness sandbox

Run dalgona inside a lightweight outer sandbox (container, microVM, or a cloud sandbox runner). The harness sandbox only keeps commands from writing outside the workspace by accident. It is not a security boundary.

The harness sandbox applies only to the local runner and to an `exec-server` configured with a nonzero floor.

## Modes and profiles

`workspace-write` MUST be the default mode. `read-only` MUST block all filesystem writes outside safe devices. `off` MUST disable harness confinement. Unknown sandbox modes MUST fail closed. The shim MUST read an unset `DALGONA_SANDBOX_MODE` as `workspace-write` on every system. Approval mode `yolo` disables confinement only after mandatory checks and sandbox choice.

Network mode `allow` MUST be the default. Network mode `deny` MUST fail closed when the host backend cannot enforce network denial.

`CompilePolicy` compiles `PolicyInput` into `CompiledPolicy` in the trusted host process before spawning `__shim`. `ProfileWorkspace` is the default profile. `ProfileStrict` grants only declared `ExtraRoots` with zero implicit temp or cache directories, and is used by `__search-index`.

## workspace-write

A command MAY read any path. Network access MUST stay allowed unless `network = "deny"` is set. Under `ProfileWorkspace`, a command MAY write only under these canonical roots:

- the thread working directory
- trusted host `os.TempDir()`
- scoped cache directory `<os.UserCacheDir()>/dalgona/sandbox-cache`, or `<TempDir>/dalgona-sandbox-cache-<uid>` when unwritable
- the verified common Git directory of the current linked worktree
- each resolvable entry in `[sandbox].writable_roots` and thread-granted roots

The nearest `.git` marker MUST be a regular file naming `<common>/worktrees/<name>` with `gitdir: ` for a linked worktree grant. The administrative directory's regular `gitdir` file MUST resolve back to that exact `.git` marker. Its regular `commondir` file MUST resolve to the administrative directory's grandparent. The host MUST resolve relative paths from each file's directory and compare canonical paths. The common directory MUST contain a regular `HEAD` file and an `objects` directory. If any check fails, the host MUST omit the implicit Git grant.

The host MUST compute temp and cache roots before spawning `__shim` so child environment variables cannot widen writable roots. The runner MUST expand leading `~` via host home and resolve relative `[sandbox].writable_roots` against `cwd`. Every resolved root MUST pass through `filepath.EvalSymlinks`. Missing optional entries in `[sandbox].writable_roots` MUST be recorded in `SkippedRoots` rather than failing the command.

`computeEnvOverrides` and `shimEnv` MUST steer `XDG_CACHE_HOME`, `GOCACHE`, `npm_config_cache`, `PIP_CACHE_DIR`, `UV_CACHE_DIR`, `TMPDIR`, `TEMP`, and `TMP` into the scoped cache or temp directory. Steering MUST run only when the inherited value is empty or sits outside `WritableRoots`.

## read-only

Under `read-only`, the runner MUST ignore configured `writable_roots` and grant no filesystem writes outside safe devices. The working directory MUST resolve to an existing directory.

## Working directory

An `exec` call MUST resolve a relative `cwd` against the thread working directory to an absolute path before the runner starts. When the mode is `workspace-write`, the resolved directory MUST sit inside the writable roots above. The thread working directory counts as a writable root. Otherwise, the call MUST fail without starting. In `off` (including an approved escalation) a relative `cwd` MUST still resolve once against the thread working directory, and the command runs there. The runner MUST NOT add the command directory to the writable roots.

## Capabilities

`HostCapabilities()` MUST probe the host once per process and return `Capabilities` with `Backend`, `Available`, `UnavailableCause`, `Modes`, `NetworkEnforcement`, `NetworkDetail`, `SocketIsolation`, `OuterSandbox`, `OuterSandboxReason`, and `Detail`. `UnavailableCause()` returns `HostCapabilities().UnavailableCause`.

The agent MUST use one capability provider for availability, cause, supported modes, and network enforcement. It defaults to `HostCapabilities()`.

`DetectOuterSandbox()` detects an outer container or sandbox from `DALGONA_OUTER_SANDBOX=1`, `/.dockerenv`, `/run/.containerenv`, or cgroup markers (`docker`, `kubepods`, `containerd`, `libpod`, `crio-`, `lxc`) in `/proc/1/cgroup` and `/proc/self/cgroup`.

## Linux

The shim (`dalgona __shim` re-exec) MUST query `LandlockGetABIVersion()` and build an ABI-adaptive `go-landlock` policy (V1 through V11) before exec. Every confined mode MUST apply `landlock.RODirs("/")` plus surgical device rules for `/dev/null`, `/dev/zero`, `/dev/full`, `/dev/random`, `/dev/urandom`, `/dev/tty`, `/dev/ptmx`, and `/dev/pts`. On ABI v5+, device rules for `/dev/tty`, `/dev/ptmx`, and `/dev/pts` MUST include `WithIoctlDev()`. On ABI v6+, `Scoped` MUST enable `landlock.V6.Scoped`.

In `workspace-write`, the shim MUST add `/dev/shm` and `WritableRoots`, enabling `WithRefer()` only when ABI >= 2. In `read-only`, the shim MUST add neither `/dev/shm` nor `WritableRoots`.

For `network = "deny"`, ABI >= 4 MUST set `V4.HandledAccessNet` (TCP only) and ABI >= 10 MUST set `V10.HandledAccessNet` (TCP and UDP). Kernels below ABI v4 or without Landlock MUST fail closed on `network = "deny"`.

For `network = "deny"` on amd64 and arm64, the shim MUST install a seccomp filter after Landlock with `SECCOMP_FILTER_FLAG_TSYNC`.
The filter MUST refuse `socket` for every family except `AF_UNIX` with `EAFNOSUPPORT` and refuse `io_uring_setup` with `EPERM`.
A foreign audit arch MUST kill the process. On amd64 an x32 syscall MUST return `ENOSYS`.
This covers direct socket creation only. Loopback TCP and UDP, MPTCP, netlink, packet and vsock sockets are refused too.
If the filter cannot be installed, the shim MUST fail before exec.
Other Linux arches MUST fail closed on `network = "deny"`.
`NetworkDetail` MUST read `Landlock ABI vN plus seccomp deny direct creation of non-UNIX sockets` on supported kernels and architectures.
The filter MUST NOT restrict ptrace.
For `network = "allow"`, the shim MUST omit the socket filter and Landlock network rules.

`encodeRoots` and root decoding MUST fail closed on invalid JSON. Linux denies no socket path in Landlock. On Linux the daemon refuses a sandboxed peer instead.

## macOS

On macOS, the runner MUST start a confined command as `/usr/bin/sandbox-exec -p <profile> -- argv...`. The profile MUST start with `(version 1) (allow default)` followed by denied unix-socket literals, optional `(deny network*)`, and `(deny file-write*)`. In `workspace-write`, the profile MUST allow `(allow file-write* (subpath "<root>"))` for each canonical root. In `read-only`, it MUST emit no subpath write allowance. Both modes MUST allow writes only to `/dev/null`, `/dev/zero`, `^/dev/tty`, and `^/dev/fd/`.

The agent MUST add the daemon socket to the denied list for each confined exec call on Linux and macOS. On Windows the agent MUST NOT pass a denied list. The runner MUST pass no denied list when the mode is `off`. For each denied socket the profile MUST deny the cleaned path, the resolved path, and the canonical real-parent spelling. A missing socket MUST resolve through its real parent directory. The call MUST fail when the parent directory does not resolve. Each writable root and denied socket MUST escape `"` and `\` and MUST fail closed if it contains a control character.

## Windows

On Windows, the runner MUST locate signed Microsoft `wxc-exec.exe` (MXC v1.2.0) beside the executable or on `PATH`. Availability MUST be gated by `wxc-exec.exe --probe`. `parseWXCProbe` MUST require `supported == true` and `backend == "ProcessContainer"`, and MUST reject any backend mentioning `appcontainer`, `acl`, or `token`.

When `wxc-exec.exe` is available, `wrapWXCCommand` MUST write a version-2 JSON policy (`readonlyPaths`, `readwritePaths`, `network`, `captureDenials: true`) with mode `0600` and invoke `wxc-exec.exe --policy <path> -- argv...`. `read-only` MUST pass an empty `readwritePaths` slice. Paths containing control characters MUST fail closed.

When `wxc-exec.exe` is absent or unsupported, Windows MUST NOT mutate NTFS ACLs. `network = "deny"` MUST fail closed with `runner: Windows network deny requires wxc-exec ProcessContainer`. Otherwise unavailability MUST route through `[sandbox].on_unavailable`. Job Object hygiene (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` and `JOBOBJECT_BASIC_UI_RESTRICTIONS`), `DALGONA_HOME` stripping, and `cwd` validation MUST remain active. Native Windows acceptance remains unproven until Windows tests run on a matching host.

## No harness sandbox

Linux without Landlock, macOS without `/usr/bin/sandbox-exec`, and Windows without `wxc-exec.exe` `ProcessContainer` have no local harness sandbox. `[sandbox].on_unavailable` governs behavior and defaults to `adaptive`.

- `adaptive`: when `DetectOuterSandbox()` is true, run unconfined with a one-line notice. On a bare host, behave as `ask`.
- `ask`: ask once per thread before the first confined `exec` call.
- `prompt-each`: route each confined `exec` call to human approval without thread grants.
- `allow`: run unconfined under the thread approval mode.
- `fail`: fail closed before starting the command.

On a local-runner thread whose mode is `workspace-write` or `read-only` under `ask`, the first confined `exec` call MUST NOT start before the user chooses. This excludes advisor threads, which never ask for a sandbox choice. Child threads MUST inherit the session root `sandbox.chosen` value and journal it in the child journal for self-contained replay.

The server sends `warning` and then the sandbox question. `Accept` MUST send every later exec call of the thread that reaches this choice to human approval without thread grants. `Dangerously accept` MUST run exec calls without confinement under the thread approval mode. Static rules and hook denials decide an exec call before this choice. Hook allowance and yolo acceptance MUST NOT bypass this choice.

The agent MUST journal the choice as `sandbox.chosen` and reuse it. A cancelled, interrupted, or timed-out question journals no `sandbox.chosen`. Without a subscribed client, `ask` MUST decline with `declined: no client could choose how to run without a sandbox (<cause>); set [sandbox] mode = "off" to run without one`. Mode `off` MUST never ask. `command/exec` MUST NOT ask. The runner MUST NOT report an unsandboxed process as confined.

## Denial classification and recovery

`ClassifyDenial` inspects confined nonzero exits using MXC JSON `denials` output and cross-platform markers (`permission denied`, `operation not permitted`, `eacces`, `eperm`, `read-only file system`, `access is denied`, `0x80070005`, `sec_e_no_credentials`, `0x8009030e`, `unauthorizedaccessexception`). When a denial matches, the runner appends one concise `[sandbox]` hint line naming the blocked directory outside `WritableRoots`.

Instead of dropping confinement to `off`, the agent MAY offer a thread-scoped directory grant for the blocked directory. An approved directory grant MUST be journaled as `sandbox.root_granted` and added to the thread's writable roots for subsequent turns.

## Remote

The client-side remote runner ignores local thread sandbox mode and requests mode `off` because the box is the sandbox. Confinement on the websocket box channel is governed by the `exec-server` fixed startup floor from `DALGONA_SANDBOX_MODE`. When unset or `off`, the floor is `off`. `read-only` sets floor rank 2, `workspace-write` sets floor rank 1, and an unknown value normalizes fail-closed to `read-only` (rank 2).

When `floor != off` and `UnavailableCause() != ""`, `exec-server` MUST fail closed at startup. On the box channel, `exec-server` MUST refuse any request below its floor with `-32602` across `process/start`, `terminal/open`, and `fs/*`. Under a `read-only` floor, all mutating `fs/*` and `workspace/call` operations MUST fail with `-32602`.

`exec-server` MUST clamp `cwd`, `WritableRoots`, and `fs/*` paths inside its resolved `--root` using `os.OpenRoot`, returning `-32602` (`runner: path escapes exec-server root`) on escape. It MUST clamp `workspace/open` `root` and tokenless `workspace/call` `root` the same way. `initialize` MUST return `capabilities` from `HostCapabilities()`. Remote and box runners carry no deny list.

## Daemon socket visibility

The daemon socket (`<home>/dalgona.sock`, mode `0600`) MUST stay out of sandboxed child environments. The runner MUST strip `DALGONA_HOME`, `DAL_HOME`, and internal `DALGONA_SANDBOX_*` variables from confined child and terminal environments. With mode `off`, the runner MUST keep `DALGONA_HOME` and `DAL_HOME` in the child environment.

This hiding is best-effort, not a boundary. Landlock filesystem rules do not mediate `connect(2)` to an existing pathname unix socket. On Linux, the daemon MUST refuse peers with `no_new_privs`. When the daemon itself runs under `no_new_privs`, it MUST walk `SO_PEERPIDFD`-pinned `/proc/<pid>/stat` ancestry against registered confined shim PIDs (see [daemon.md](../../dalgona/spec/daemon.md)). On macOS, the Seatbelt profile MUST deny the connect itself.

## Failure

The shim MUST apply the policy before it starts the command. A policy error MUST write the error to `out`. The call MUST exit nonzero. The shim MUST still write `exit`. On Linux, the shim MUST perform the configured `DALGONA_SYNCFS` operation. On other systems the variable MUST have no effect.
