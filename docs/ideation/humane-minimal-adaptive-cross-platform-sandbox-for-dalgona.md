# Ideation ledger: humane, minimal, adaptive cross-platform sandbox for dalgona

Date: `2026-12-12`
Related documents: [sandbox.md](../dal/spec/sandbox.md), [minimal-harness-sandbox.md](../dal/decisions/minimal-harness-sandbox.md), [exec-server.md](../dal/spec/exec-server.md), [config.md](../dal/spec/config.md), [journal.md](../dal/spec/journal.md), [recovery.md](../dal/spec/recovery.md), [search-index.md](../dal/decisions/search-index.md), [daemon.md](../dalgona/spec/daemon.md), [doctor.md](../dalgona/spec/doctor.md).

## Problem frame and binding constraints

- **Question:** How can `dal` and `dalgona` deliver truthful, minimal, adaptive sandbox confinement across Linux, macOS, and Windows 11? Confinement must preserve developer toolchains, avoid host NTFS ACL mutation, and show real state.
- **Target user:** Software engineers running CLI, TUI, Web, Gio GUI, or remote boxes in `dal` and `dalgona`. Workloads span bare hosts, containers, git worktrees, and Windows 11 workspaces.
- **Core invariant:** Per [minimal-harness-sandbox.md](../dal/decisions/minimal-harness-sandbox.md) and [sandbox.md](../dal/spec/sandbox.md), the harness sandbox stops accidental writes outside declared roots. It never claims to isolate hostile code and never runs unconfined silently.
- **Binding constraints:** Pure Go, zero CGo (`go.mod` keeps `go 1.27.4` with `toolchain go1.27.5` pinned, enforcing Go `1.27.5` while preserving `internal/pingate`). Strict package boundaries and complexity caps in `.golangci.yml` (`cyclop <= 9`, `gocognit <= 14`, nesting `<= 3`, `exhaustive`, `product-boundary`, `tui-imports-only-rpc`). Minimal visual chrome per [DESIGN.md](../../DESIGN.md). Append-only journal replay under [journal.md](../dal/spec/journal.md) and [recovery.md](../dal/spec/recovery.md).

## Locked user decisions

User adjudication locked six architecture decisions and the Go `1.27.5` toolchain pin (`go 1.27.4` plus `toolchain go1.27.5` in `go.mod` for `internal/pingate`):

- **Structured `[sandbox]` config and clean break:** Replace legacy top-level `sandbox` and `sandbox_writable_roots` keys with one structured 4-key `[sandbox]` table (`mode`, `writable_roots`, `network`, `on_unavailable`). Add real `read-only` mode. Fail closed on removed legacy keys with actionable migration errors and zero compat shims.
- **Windows 11 confinement (`wxc-exec.exe` + zero-NTFS-mutation fallback):** Delete the `693` LOC unproven NTFS ACL mutator (`seed.go`, `windows_acl_windows.go`, `windows_capability_windows.go`, `windows_token_windows.go`, and legacy `sandbox_windows.go`). Wrap signed Microsoft `wxc-exec.exe` (MXC v1.2.0) with a strict `--probe` rejecting AppContainer, ACL, and token fallbacks when present. Otherwise use the honest zero-NTFS-mutation fallback via `on_unavailable` plus Job Object hygiene (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` and `JOBOBJECT_BASIC_UI_RESTRICTIONS`).
- **Scoped cache subtree and conditional `shimEnv` steering:** Replace full `os.UserCacheDir()` write grants with `<UserCacheDir>/dalgona/sandbox-cache` (with host temp fallback). Steer cache and temp environment variables in `shimEnv` only when the inherited path sits outside writable roots.
- **Adaptive unavailable policy:** Set `[sandbox].on_unavailable = "adaptive"` as the default. Inside an outer container or sandbox, run calmly with a one-line notice. On bare hosts without local confinement, prompt the user (`ask`). Keep explicit `ask`, `prompt-each`, `allow`, and `fail` options.
- **Live thread switching and denial recovery:** Wire `/sandbox [mode]` and Web/Gio composer pickers to update the active thread via `turn/start` `sandboxPolicy` without mutating global `settings.toml`. Decouple `Shift+Tab` approval cycling from sandbox mode. Add cross-platform `[sandbox]` denial classification and thread-scoped directory-grant recovery (`sandbox.root_granted`).
- **Real `read-only` across all surfaces:** Enforce real `read-only` mode on Linux, macOS, Windows, `__search`, `--gate`, `command/exec`, remote `exec-server`, and UI status glyphs.

## Verified baseline defects

Direct verification against the pre-rebuild repository, `go-landlock v0.11.2`, and `golang.org/x/sys v0.51.0` confirmed these defects:

- **Silent fail-open modes and transport:** Pre-rebuild `internal/dal/runner/sandbox_linux.go` and `internal/dal/runner/sandbox_darwin.go` ran unconfined when `mode != SandboxWorkspaceWrite`. `internal/dal/runner/shim.go` (`splitRoots`) and `internal/dal/runner/local.go` (`encodeRoots`) failed open on JSON errors.
- **Child-environment root escape:** Pre-rebuild `internal/dal/runner/sandbox_{linux,darwin,windows}.go` evaluated `os.TempDir()` and `os.UserCacheDir()` inside the child environment, letting `TMPDIR=/` or `XDG_CACHE_HOME=/etc` widen writable roots.
- **Terminal and daemon isolation gaps:** Pre-rebuild `internal/dal/runner/terminal.go` leaked `DALGONA_SANDBOX_DENIED` into non-shim shells and skipped `UnavailableCause()` on Windows. `internal/dalgona/client/peer_linux.go` skipped peer checks under `NoNewPrivs`. `internal/dal/runner/seatbelt.go` checked control characters on denied sockets but not on `roots`.
- **Remote box-channel bypasses:** Pre-rebuild `internal/dal/runner/wire_server.go` checked the `-32602` floor only on `process/start` without clamping roots or `cwd`. `internal/dal/runner/terminal_server.go` rewrote mode silently instead of refusing `-32602`. Mutating `fs/*` RPCs ignored the floor.
- **UI lies and surface drift:** `internal/dalgona/gui/state/annotation.go` and `internal/dalgona/gui/shell/band.go` painted the confined glyph for unsandboxed `"accept"` and `"dangerously_accept"` threads. `internal/dalgona/gui/decision/request.go` hardcoded English label equality. `internal/dalgona/doctor/checks.go` omitted `"windows"`. `internal/dal/tui/state.go` hardcoded `"workspace-write"` fallback, and `internal/dal/tui/editor_ext.go` coupled `Shift+Tab` to global `settings.toml` `sandbox_mode`. `Escalated` was unwired in TUI and Web, `SandboxFallback` had zero UI consumers, and `internal/dal/rpcserver/exec.go` ignored `p.sandboxPolicy`.
- **Win32 memory-safety bugs:** `golang.org/x/sys/windows` mandates `runtime.Pinner` for `TrusteeValueFromSID` and `AdjustTokenPrivileges` requires checking `ERROR_NOT_ALL_ASSIGNED`. The removed `windows_token_windows.go` omitted `runtime.KeepAlive(descriptor)` and null-DACL checks, and `windows_acl_windows.go` rejected all `FILE_ATTRIBUTE_REPARSE_POINT`, breaking OneDrive and ProjFS.

## Generation audit and accounting summary

- **Independence and coverage:** Four read-only workers (architecture, Windows confinement, UX surfaces, reliability) generated `8` candidates each (`32` raw total) across disjoint axes with zero cross-visibility. One independent critic reviewed all `32` candidates, followed by one independent reviewer who spot-checked every surviving file citation against the live tree.
- **Single reviewer override (Win32 memory-safety fragment):** The reviewer moved the standalone Win32 memory-safety fragment from Critic `survive` to Final `reject` because it targeted the exact `WRITE_RESTRICTED` backend owned by the hardened restricted-token candidate and conflicted on desktop handling. Its verified Win32 memory-safety and OneDrive reparse-tag invariants folded into the hardened restricted-token candidate, while the Windows terminal check was resolved by typed capabilities and 3-mode algebra.
- **Exact accounting:** `32 raw = 21 survivors + 11 rejections` (Critic: `22 survive`, `10 reject`. Reviewer: `21 survive`, `11 reject`, `1` override). Zero omissions, zero duplicates, and zero invented entries.

| Stage | Axes | Raw | Survive | Reject | Overrides |
|---|---:|---:|---:|---:|---:|
| Parallel generation (architecture, Windows, UX, reliability) | 4 | 32 | n/a | n/a | 0 |
| Independent Critic | 4 | 32 | 22 | 10 | 0 |
| Independent Reviewer (final) | 4 | 32 | **21** | **11** | **1** |

## Complete 32-candidate final adjudication table

| Mechanism | Axis | Critic | Final | Override | Reason |
|---|---|---|---|---|---|
| Two-stage sandbox policy compiler | Architecture | survive | survive | no | Consolidates 6 drifted effective-sandbox checks and 4+ root canonicalizers into one shallow `PolicyInput -> CompiledPolicy -> OS Plan` seam. |
| Structured `runner.Capabilities` descriptor | Architecture | survive | survive | no | Replaces binary `UnavailableCause()` and scattered `runtime.GOOS` checks with typed `runner.Capabilities` across runner, agent, doctor, and RPC. |
| Narrow `wxc-exec.exe` wrapper without strict probe | Architecture | reject | reject | no | Duplicate of Seatbelt-style `wxc-exec.exe` wrapper without strict `--probe` AppContainer exclusion. |
| Static cache subtree without conditional steering | Architecture | reject | reject | no | Duplicate of scoped sandbox cache subtree (lacks conditional `shimEnv` steering and temp fallback). |
| Combined fail-open and Landlock patch | Architecture | reject | reject | no | Duplicate of fail-closed 3-mode algebra and ABI-adaptive Landlock builder. |
| Shared mode-and-floor helper | Architecture | reject | reject | no | Duplicate of 3-mode algebra and remote `exec-server` floor ordering. |
| Scope-separated execution profiles (`ProfileStrict` vs `ProfileWorkspace`) | Architecture | survive | survive | no | Separates strict helper profile (`__search-index`, no implicit temp or cache) from workspace profile with validated `--worktree` `.git` commondir derivation. |
| Disk-nonce daemon socket authentication | Architecture | reject | reject | no | Disk nonce is readable by confined children under [sandbox.md](../dal/spec/sandbox.md) global reads. |
| Pure-Go Windows 11 PSEC launcher (`processmodel.dll`) | Windows | survive | survive | no | High-risk zero-binary, zero-NTFS-mutation pure-Go Win11 PSEC option (deferred in favor of `wxc-exec.exe` + zero-NTFS fallback). |
| Seatbelt-style wrapper around signed Microsoft `wxc-exec.exe` | Windows | survive | survive | no | Thin wrapper around signed Microsoft `wxc-exec.exe` (MXC v1.2.0) with strict `--probe` excluding AppContainer fallbacks (selected Windows primary). |
| Hardened pure-Go `WRITE_RESTRICTED` restricted token | Windows | survive | survive | no | Hardened restricted-token option absorbing Win32 memory-safety and OneDrive invariants (superseded and deleted by zero-NTFS-mutation decision). |
| AppContainer and LPAC Windows confinement | Windows | reject | reject | no | Breaks MSYS2, Git-for-Windows, and standard user toolchains. |
| Low-integrity repo SACL and Job Object rate control | Windows | reject | reject | no | Low-integrity SACL lets browser renderers write to developer repos. Job Object rate control throttles rather than blocks network. |
| Dedicated local sandbox accounts plus WFP | Windows | reject | reject | no | Requires UAC admin setup, credential and uninstaller lifecycle, and high LOC violating minimal-harness charter. |
| WSL2 or Docker delegation for Windows local runner | Windows | reject | reject | no | Violates `sandboxsvc` separation and `.golangci.yml` `product-boundary`, breaks MSVC and PowerShell, and adds 9P latency. |
| Honest zero-NTFS-mutation Windows fallback | Windows | survive | survive | no | Refuses ACL-mutating backends, routes via `on_unavailable`, retains Job Object and env/cwd hygiene (selected Windows fallback). |
| Honest live-thread sandbox switching across TUI, Web, and Gio | UX | survive | survive | no | Thread-scoped live sandbox switching via `turn/start` `sandboxPolicy` and decoupling `Shift+Tab` from sandbox mode. |
| Cross-platform denial classifier and directory-grant recovery | UX | survive | survive | no | Cross-platform `[sandbox]` denial classifier and thread-scoped directory-grant recovery (`sandbox.root_granted`) instead of binary `off` escalation. |
| Resilient `[sandbox].writable_roots` path ergonomics | UX | survive | survive | no | `~` expansion, workspace-relative paths, non-fatal skip-with-warning for missing optional roots vs fail-closed `cwd`. |
| Scoped sandbox cache subtree and conditional `shimEnv` steering | UX | survive | survive | no | Scoped `<UserCacheDir>/dalgona/sandbox-cache` (with temp fallback) plus conditional `shimEnv` steering only when inherited cache or temp sits outside roots. |
| Adaptive outer-sandbox handling and calm `on_unavailable` UX | UX | survive | survive | no | Adaptive outer-sandbox detection (`on_unavailable = "adaptive"`) plus calm copy preserving `sandbox.chosen` replay and typed option matching in Gio and Web. |
| Truthful cross-surface sandbox observability | UX | survive | survive | no | Wires `Escalated` to TUI and Web, consumes `SandboxFallback`, fixes Gio confined-glyph bug on `"accept"`, adds `read-only` glyph. |
| Subagent choice inheritance and `--gate` / `command/exec` alignment | UX | survive | survive | no | Stops N+1 subagent prompt storms via session-root `sandbox.chosen` inheritance while aligning `--gate` and `!` / `command/exec` with sandbox modes. |
| Transparent sandbox inspector, deep `dalgona doctor`, and migration errors | UX | survive | survive | no | Read-only `/sandbox` inspector, deep `dalgona doctor` audit (adding Windows), and actionable TOML migration errors for removed legacy keys. |
| Trusted-host root computation and container `$HOME` resilience | Reliability | survive | survive | no | Closes child-env (`TMPDIR=/`, `XDG_CACHE_HOME=/etc`, `LOCALAPPDATA`) root escape on all 3 OSes by computing canonical roots once in trusted host. |
| Strict fail-closed 3-mode algebra and shim/terminal leak fixes | Reliability | survive | survive | no | Enforces fail-closed 3-mode algebra with `exhaustive` OS switches, fail-closed `splitRoots` and `encodeRoots`, `terminal.go` env leak fix, and `read-only` `__search`. |
| ABI-adaptive Linux Landlock V1..V11 builder | Reliability | survive | survive | no | ABI-adaptive Landlock V1..V11 builder with guarded `WithRefer()` (fixing V1 -> V0 downgrade), scoped V5/V6, and toolchain-safe surgical `/dev` rules. |
| Linux confined-daemon socket bypass fix and Seatbelt root validation | Reliability | survive | survive | no | Closes Linux confined-daemon socket bypass via `SO_PEERPIDFD` confined-shim subreaper ancestry plus Seatbelt root control-char check. |
| End-to-end remote `exec-server` box-channel floor enforcement | Reliability | survive | survive | no | Enforces remote `exec-server` `-32602` floor across all execution and mutating RPCs, clamps roots and `cwd` to `--root` via `os.OpenRoot`, fails closed at startup. |
| In-process search-index retry deduplication | Reliability | reject | reject | no | Partial duplicate of policy compiler and profiles. Contradicts [search-index.md](../dal/decisions/search-index.md) and `TestFailedBuildIsNotStartedAgainInProcess`. |
| Standalone Win32 memory-safety and OneDrive reparse patch | Reliability | survive | reject | **yes** | Subsumed fragment of hardened `WRITE_RESTRICTED` option (conflicts on desktop handling). Verified GC, Win32, and OneDrive invariants folded there. |
| Cross-OS paired negative-control conformance suite and telemetry | Reliability | survive | survive | no | Paired unconfined-vs-confined negative-control conformance suite across Linux, macOS, and Windows preventing silent `t.Skip` regressions plus per-run `EffectiveConfinement`. |

## Surviving direction cards (21 survivors)

Note on settled decisions: Pure-Go Win11 PSEC and hardened `WRITE_RESTRICTED` survived independent review as valid Windows options. User adjudication later locked Windows onto signed Microsoft `wxc-exec.exe` (`ProcessContainer`) plus the honest zero-NTFS-mutation fallback.

### 1. Two-stage sandbox policy compiler in `internal/dal/runner`

- **Problem statement:** Six call sites (`internal/dal/agent/effective_sandbox.go`, `internal/dal/agent/gate_cmd.go`, `internal/dal/agent/tools.go`, `internal/dal/agent/gate.go`, `internal/dal/agent/exec.go`, `internal/dal/tool/exec/exec.go`) computed effective sandbox state independently. Four sites canonicalized writable roots differently, and `internal/dal/runner/wire_server.go` and `internal/dal/runner/terminal_server.go` diverged on floor checks.
- **Recommended direction:** Build one shallow two-stage compiler (`PolicyInput -> CompiledPolicy -> OS Plan`) in `internal/dal/runner/policy.go`. Own mode resolution, root normalization, denied-socket derivation, and remote floor enforcement in one seam.
- **User value:** Users get identical confinement rules across agent turns, `--gate`, `!` commands, terminals, search, and remote boxes with no mismatches.
- **Feasibility and hardest risk:** Medium difficulty. Hardest risk is behavioral drift in approval or `yolo` ordering or `.golangci.yml` complexity limits (`cyclop <= 9`, `gocognit <= 14`).
- **MVP scope:** Compile `PolicyInput -> CompiledPolicy` for runner and agent callers with parity tests.

### 2. Structured `runner.Capabilities` descriptor and RPC exposure

- **Problem statement:** `runner.UnavailableCause() string` exposed only a flat string. Callers in `internal/dal/agent/tools.go`, `internal/dal/tool/search/index.go`, `internal/dal/runner/terminal.go`, and `internal/dalgona/doctor/checks.go` branched on `runtime.GOOS` and misreported Windows and feature support.
- **Recommended direction:** Expose a typed `runner.Capabilities` struct (`Backend`, `Available`, `UnavailableCause`, `Modes`, `NetworkEnforcement`, `NetworkDetail`, `SocketIsolation`, `OuterSandbox`, `OuterSandboxReason`, `Detail`) via `HostCapabilities()` and `dalgona/capabilities/read`.
- **User value:** Users and clients see exact, truthful sandbox capabilities on Linux, macOS, and Windows instead of platform guesses.
- **Feasibility and hardest risk:** Low-medium difficulty. Probing once per process (`sync.OnceValue`) avoids repeated subprocess spawns.

### 3. Scope-separated execution profiles (`ProfileStrict` vs `ProfileWorkspace` + git worktree commondir)

- **Problem statement:** Internal helper `__search-index` inherited `workspace-write`, granting unneeded writes to temp and user cache. Meanwhile `--worktree` threads failed `git` writes because the `.git` commondir sits outside `cwd`.
- **Recommended direction:** Split runner compilation into `ProfileStrict` (declared roots only, zero implicit temp or cache, for `__search-index`) and `ProfileWorkspace` with validated `.git` worktree commondir derivation (`HEAD` regular file plus `objects/` directory).
- **User value:** `git add` and `git commit` work inside `--worktree` threads without disabling the sandbox, while internal helpers stay least-privileged.

### 4. Pure-Go native Windows 11 PSEC launcher (`processmodel.dll` + FlatBuffer, deferred)

- **Problem statement:** Restricted-token sandboxing mutates persistent NTFS ACLs on every writable root and breaks MSYS2 and Schannel, while Microsoft MXC ships no Go SDK.
- **Recommended direction:** Call `processmodel.dll` (`CreateProcessSecurityEnvironment`, `CloseProcessSecurityEnvironment`) from pure Go via `golang.org/x/sys/windows` with `PROC_THREAD_ATTRIBUTE_SECURITY_ENVIRONMENT`.
- **Status:** Deferred in favor of the signed `wxc-exec.exe` wrapper plus honest zero-NTFS-mutation fallback to avoid undocumented FlatBuffer servicing churn.

### 5. Seatbelt-style wrapper around signed Microsoft `wxc-exec.exe` (selected Windows primary)

- **Problem statement:** Calling undocumented Windows PSEC internals directly risks OS-update breakage, while NTFS-mutating restricted tokens pollute developer repositories and break common Windows toolchains.
- **Recommended direction:** Mirror macOS `internal/dal/runner/sandbox_darwin.go` in `internal/dal/runner/sandbox_windows.go` and `internal/dal/runner/wxc_policy.go` by invoking Microsoft's signed `wxc-exec.exe` (MXC v1.2.0) with version-2 JSON policies (`readonlyPaths`, `readwritePaths`, `network`, `captureDenials`). Gate availability on a strict `--probe` requiring native `ProcessContainer` and rejecting AppContainer, ACL, and token fallbacks.
- **User value:** Windows 11 developers get Microsoft-maintained, zero-NTFS-mutation confinement with native denial diagnostics and working Git, PowerShell, Go, Node, and Schannel toolchains.

### 6. Hardened pure-Go `WRITE_RESTRICTED` restricted token (superseded and deleted)

- **Problem statement:** The legacy `693` LOC restricted-token backend had verified GC-pinning, `ERROR_NOT_ALL_ASSIGNED`, desktop DACL, and OneDrive reparse bugs alongside slow persistent NTFS ACL propagation.
- **Status:** Superseded and deleted by the zero-NTFS-mutation Windows decision.

### 7. Honest zero-NTFS-mutation Windows fallback (selected Windows fallback)

- **Problem statement:** Mutating persistent NTFS ACLs on developer repos and cache directories violates least surprise, stalls large checkouts, and leaves foreign SID ACEs when `wxc-exec.exe` is absent.
- **Recommended direction:** Refuse NTFS ACL mutation whenever native `wxc-exec.exe` `ProcessContainer` is absent, and route unavailability through `[sandbox].on_unavailable` and `sandbox.chosen`. Keep `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, `JOBOBJECT_BASIC_UI_RESTRICTIONS`, `DALGONA_HOME` stripping, `cwd` checks, and `doctor` hints.
- **User value:** Windows users avoid NTFS ACL rewrites and see honest confinement status and setup guidance.

### 8. Honest live-thread sandbox switching across TUI, Web, and Gio GUI

- **Problem statement:** Changing sandbox mode in TUI, Web, or Gio previously mutated global `settings.toml` while leaving open threads unchanged. `internal/dal/tui/state.go` hardcoded `"workspace-write"`, and `internal/dal/tui/editor_ext.go` coupled `Shift+Tab` to global `settings.toml` `sandbox_mode`.
- **Recommended direction:** Make `/sandbox [mode]` and composer pickers update the active thread via `turn/start` `sandboxPolicy` without mutating `settings.toml`. Honor server defaults on TUI start and decouple `Shift+Tab` from sandbox mode.
- **User value:** Users switch between `read-only`, `workspace-write`, and `off` mid-thread without affecting other threads or global defaults.

### 9. Cross-platform sandbox denial classifier and thread-scoped directory-grant recovery

- **Problem statement:** When confinement blocks a legitimate tool write, commands fail with cryptic OS errors (`EACCES`, `EPERM`, `0x80070005`, `SEC_E_NO_CREDENTIALS`), and the only recovery dropped confinement to `off`.
- **Recommended direction:** Implement `ClassifyDenial` in `internal/dal/runner/denial.go` inspecting exit status, output tail, and MXC `denials` JSON to append one concise `[sandbox]` diagnosis line. Offer thread-scoped directory-grant recovery journaled as `sandbox.root_granted`.
- **User value:** Users and models distinguish sandbox blocks from real bugs immediately and grant one directory while staying confined.

### 10. Resilient `[sandbox].writable_roots` path ergonomics

- **Problem statement:** Configured `writable_roots` did not expand `~` or resolve workspace-relative paths consistently, and any missing optional root failed every command in every repository.
- **Recommended direction:** Expand leading `~` using trusted host home and resolve relative `[sandbox].writable_roots` against thread `cwd`. Keep thread `cwd` fail-closed while recording missing optional roots in `SkippedRoots`.
- **User value:** Developers write portable paths like `["~/.cargo", "../shared"]` once in `config.toml` without breaking unrelated repositories.

### 11. Scoped sandbox cache subtree and conditional `shimEnv` steering

- **Problem statement:** Granting all of `os.UserCacheDir()` exposed unrelated application and browser caches to confined writes, while removing cache writes broke Go, npm, pip, and uv builds.
- **Recommended direction:** Replace full `os.UserCacheDir()` in default writable roots with `<UserCacheDir>/dalgona/sandbox-cache` (falling back to `<TempDir>/dalgona-sandbox-cache-<uid>`). Conditionally steer `XDG_CACHE_HOME`, `GOCACHE`, `npm_config_cache`, `PIP_CACHE_DIR`, `UV_CACHE_DIR`, `TMPDIR`, `TEMP`, and `TMP` in `computeEnvOverrides` / `shimEnv` only when the inherited path sits outside writable roots.
- **User value:** Toolchains keep fast local caches while personal caches outside dalgona stay protected from accidental writes.

### 12. Adaptive outer-sandbox handling and calm `on_unavailable` UX

- **Problem statement:** Inside containers (`/.dockerenv`, `/run/.containerenv`) or CI hosts lacking Landlock, users hit alarming `"Dangerously accept"` prompts. `internal/dalgona/gui/decision/request.go` and `web/src/lib/components/QuestionCard.svelte` matched hardcoded English labels.
- **Recommended direction:** Implement `[sandbox].on_unavailable` with `"adaptive"` default (`DetectOuterSandbox()` in `internal/dal/runner/outer.go`), plus `ask`, `prompt-each`, `allow`, and `fail`. Keep `sandbox.chosen` replay values (`"accept"`, `"dangerously_accept"`) and match prompts by typed option identity in Gio and Web.
- **User value:** Container and CI users stop hitting useless interactive blockers, bare-host users get calm guidance, and existing journals replay intact.

### 13. Truthful cross-surface sandbox observability (`Escalated`, `SandboxFallback`, `read-only` glyph)

- **Problem statement:** `rpcserver` emitted `Escalated` and `SandboxFallback`, yet TUI and Web ignored both. `internal/dalgona/gui/state/annotation.go` and `internal/dalgona/gui/shell/band.go` painted the confined glyph for unsandboxed `"accept"` threads, and all UIs lacked a `read-only` glyph.
- **Recommended direction:** Wire `Escalated` warnings into TUI and Web approval cards, render `SandboxFallback` in TUI, Web, and Gio bands, fix Gio's confined-glyph bug, and add the `read-only` glyph (`⊠` / `md-lock_outline`) across [DESIGN.md](../../DESIGN.md), TUI, Web, and Gio.

### 14. Subagent choice inheritance and `--gate` / `command/exec` sandbox alignment

- **Problem statement:** Child subagents triggered repeated sandbox-unavailable prompts without inheriting `sandbox.chosen`. `--gate` ignored `read-only` and retried on sandbox denials, and `internal/dal/rpcserver/exec.go` ignored `p.sandboxPolicy`.
- **Recommended direction:** Inherit the session root's `sandbox.chosen` into child threads (journaling it in the child journal for self-contained replay). Align `internal/dal/agent/gate_cmd.go` with `read-only` and denial short-circuiting, and wire `p.sandboxPolicy` in `internal/dal/rpcserver/exec.go`.

### 15. Transparent sandbox inspector, deep `dalgona doctor`, and legacy TOML migration errors

- **Problem statement:** Users could not inspect effective mode, resolved or skipped roots, or active backend. `internal/dalgona/doctor/checks.go` omitted `"windows"`. Removing legacy `sandbox` and `sandbox_writable_roots` keys needed clear migration errors.
- **Recommended direction:** Add a read-only `/sandbox` inspector, deepen `dalgona doctor` across Linux, macOS, and Windows ([doctor.md](../dalgona/spec/doctor.md)), and emit actionable TOML migration errors in `internal/dal/config/merge.go` and `internal/dal/config/settings.go` while failing closed.

### 16. Trusted-host root computation and container `$HOME` resilience

- **Problem statement:** Pre-rebuild `sandbox_{linux,darwin,windows}.go` ran `os.TempDir()` and `os.UserCacheDir()` inside the child or shim environment, allowing `TMPDIR=/` or `XDG_CACHE_HOME=/etc` to widen writable roots and breaking runs with unwritable `$HOME`.
- **Recommended direction:** Compute and canonicalize all writable roots (including host temp and scoped cache) once in the trusted host process in `internal/dal/runner/policy.go` before spawning `__shim`, falling back to host temp when user cache is unwritable.

### 17. Strict fail-closed 3-mode algebra and shim/terminal leak fixes

- **Problem statement:** Pre-rebuild Linux and macOS backends ran unconfined when `mode != SandboxWorkspaceWrite`. `splitRoots` and `encodeRoots` failed open on JSON errors, `internal/dal/runner/terminal.go` leaked `DALGONA_SANDBOX_DENIED`, and `__search` did not use `read-only`.
- **Recommended direction:** Enforce a strict 3-mode algebra (`read-only`, `workspace-write`, `off`) with `exhaustive` switches on every OS backend, make root encoding and decoding fail closed, strip runner env vars in `terminal.go`, and confine `__search` to `read-only`.

### 18. ABI-adaptive Linux Landlock V1..V11 builder (`go-landlock v0.11.2`)

- **Problem statement:** Pre-rebuild `internal/dal/runner/sandbox_linux.go` pinned `landlock.V3.BestEffort()` with wholesale `RWDirs("/dev")`.
- **Recommended direction:** Probe `LandlockGetABIVersion()` (V1..V11) and build rules adaptively in `internal/dal/runner/sandbox_linux.go`. Guard `WithRefer()` on ABI >= 2, use surgical `/dev` rules (keeping `/dev/null`, `/dev/zero`, `/dev/full`, `/dev/random`, `/dev/urandom`, `/dev/tty`, `/dev/ptmx`, `/dev/pts`, and `/dev/shm` in `workspace-write`), enable V5 `WithIoctlDev()` and V6 `Scoped`, support V4 TCP-only and V10 TCP+UDP `network = "deny"` (stating MPTCP exclusion honestly), and keep blanket V9 pathname-socket restriction off by default.

### 19. Close Linux confined-daemon socket bypass and Seatbelt root control-char gap

- **Problem statement:** When `dalgona` runs under `NoNewPrivs=1`, pre-rebuild `internal/dalgona/client/peer_linux.go` returned `nil` and let confined commands dial the daemon. `internal/dal/runner/seatbelt.go` checked control characters on denied sockets but not on `roots`.
- **Recommended direction:** Track active confined shim PIDs (`internal/dal/runner/confined_linux.go`) and reject Linux peers whose `SO_PEERPIDFD`-pinned `/proc/<pid>/stat` ancestry (up to depth 64, rejecting cycles) descends from a confined shim (`internal/dalgona/client/peer_linux.go`). Validate control characters on Seatbelt `roots` in `internal/dal/runner/seatbelt.go`.

### 20. End-to-end remote `exec-server` box-channel floor enforcement

- **Problem statement:** Pre-rebuild `internal/dal/runner/wire_server.go` enforced `-32602` only on `process/start` without clamping roots or `cwd`. `internal/dal/runner/terminal_server.go` rewrote mode silently, mutating `fs/*` RPCs ignored the floor, and `internal/dal/runner/execserver.go` started when confinement was unavailable.
- **Recommended direction:** Enforce the box-channel floor uniformly with `-32602` across `process/start`, `terminal/open`, `fs/writeFile`, `fs/rename`, and `fs/remove` (blocking mutating FS RPCs under `read-only`). Clamp `WritableRoots`, `cwd`, and `fs/*` paths inside `--root` via `os.OpenRoot`, and fail `exec-server` startup when `floor != off && UnavailableCause() != ""`.

### 21. Cross-OS paired negative-control conformance suite and `EffectiveConfinement` telemetry

- **Problem statement:** Native Windows acceptance was unproven, and tests calling `t.Skip` when confinement was missing could hide regressions.
- **Recommended direction:** Ship a paired unconfined-vs-confined negative-control conformance suite (`internal/dal/runner/sandbox_conformance_test.go`) across Linux, macOS, and Windows alongside per-run `EffectiveConfinement` reporting actual engine, mode, network, and roots.
