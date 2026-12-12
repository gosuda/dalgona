# Minimal harness sandbox

## Invariant

Where a harness sandbox is active, it MUST prevent accidental writes outside the allowed roots. It MUST NOT claim to isolate hostile code. [sandbox.md](../spec/sandbox.md) describes the outer sandbox.

Configuration MUST use the 4-key `[sandbox]` table with `mode`, `writable_roots`, `network`, and `on_unavailable`. Removed top-level keys `sandbox` and `sandbox_writable_roots` MUST fail closed with migration errors.

`workspace-write` MUST be the default local mode. `read-only` MUST block all filesystem writes outside safe devices on every supported OS. `off` MUST disable harness confinement. Reads and network access MUST remain allowed by default (`network = "allow"`), while `network = "deny"` MUST fail closed when the backend cannot enforce it. Approval mode `yolo` disables confinement only after mandatory checks and sandbox choice.

Default cache writes MUST be scoped to `<UserCacheDir>/dalgona/sandbox-cache` (with host temp fallback) rather than all of `os.UserCacheDir()`. `shimEnv` MUST steer cache and temp variables only when inherited paths sit outside writable roots.

On macOS, the harness sandbox is active when `/usr/bin/sandbox-exec` exists, is not a directory, and has an execute bit set. On Linux, it uses ABI-adaptive Landlock (`go-landlock` V1 through V11) and `SO_PEERPIDFD` confined-shim ancestry walks when the daemon runs under `no_new_privs`. On Windows, it MUST wrap Microsoft `wxc-exec.exe` (MXC v1.2.0 `ProcessContainer`) after a strict `--probe` that rejects AppContainer, ACL, and token fallbacks. When `wxc-exec.exe` is absent or unsupported, Windows MUST NOT mutate NTFS ACLs. It MUST report the sandbox unavailable and retain Job Object hygiene (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` and `JOBOBJECT_BASIC_UI_RESTRICTIONS`).

Default `on_unavailable` MUST be `"adaptive"`. Inside an outer container or sandbox, an unavailable local backend MAY run with a one-line notice. On a bare host without a harness sandbox, an agent command MUST NOT run unconfined before the user chooses so for that thread. A plugin hook allowance MUST NOT bypass this choice. Static denials precede hooks and yolo acceptance.

Confined nonzero exits MUST run through the cross-platform `[sandbox]` denial classifier. Thread-scoped directory grants MUST append a `sandbox.root_granted` journal event rather than dropping confinement to `off`.

## Scope

This decision applies to local execution in `internal/dal/runner`, sandbox configuration in `internal/dal/config`, and Linux peer checks in `internal/dalgona/client`. It does not add a second sandbox inside a remote box. [sandbox.md](../spec/sandbox.md) defines modes, roots, platform behavior, denial classification, and failure handling.

## Enforcement

Runner sandbox tests in `internal/dal/runner` check policy compilation, platform behavior, and paired negative controls. Config tests in `internal/dal/config` verify the `[sandbox]` table and legacy key refusals. Peer tests in `internal/dalgona/client` verify `SO_PEERPIDFD` ancestry walks. The shim MUST write a nonzero exit record when policy application fails. Review MUST reject any status or documentation that calls the harness policy a security boundary. `just test` runs the Go tests. Platform-specific behavior still requires the matching host.

## Rejected alternatives

- A container or virtual machine around every local command. It lost because this sandbox exists to stop accidental writes. Isolating hostile code is outside this sandbox, as the [decision index](../../README.md) says. [sandbox.md](../spec/sandbox.md) defines the write confinement.
- Blocking network access by default. It lost because installing packages and fetching sources are normal agent work, and the policy guards writes.
- Windows NTFS ACL mutation via `WRITE_RESTRICTED` tokens. It lost because persistent ACE writes stall large repos, leave foreign SIDs on disk, and break MSYS2, Cygwin, and Schannel.
- Windows AppContainer or LPAC fallbacks. It lost because they break Git for Windows, MSYS2, and standard user developer toolchains.
- Granting all of `os.UserCacheDir()` by default. It lost because it exposes unrelated application and browser caches when a scoped `sandbox-cache` subtree suffices.
- Silent fallback to an unconfined command on bare hosts. It lost because a user who expects confinement cannot see that it is gone.
- One choice for the host at start. It lost because a thread that never runs a command need not ask, and recovery must see the choice in the thread journal.
