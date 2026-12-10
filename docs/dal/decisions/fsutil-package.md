# Shared filesystem utilities

## Invariant

`internal/dal/fsutil` MUST hold the shared low-level filesystem primitives: pinned path traversal, non-blocking regular-file checks, exclusive synced file creation, and Windows transient rename retries with read-only target handling.
Callers in `internal/dal/journal`, `internal/dal/runner`, and `internal/dal/tool/patch` MUST NOT duplicate the Windows sharing-violation retry loop, read-only clear/restore logic, `openat` component walking, or `O_NONBLOCK` regular-file open checks.
The package MUST remain a pure leaf. It MUST import only the Go standard library and `golang.org/x/sys`, and MUST NOT import `github.com/gosuda/dalgona/internal/`, `github.com/gosuda/dalgona/dal/`, or `github.com/gosuda/dalgona/llmstub`.

## Scope

This decision applies to `internal/dal/fsutil`, the `fsutil-leaf` depguard rule in `.golangci.yml`, and its three core consumers: `internal/dal/journal`, `internal/dal/runner`, and `internal/dal/tool/patch`.

- Windows transient rename retry and read-only preservation: `RetryRename`, `ReplaceFile`, and `ReplaceInRoot` unify the retry loops previously duplicated across `internal/dal/journal/backuprename_windows.go`, `internal/dal/runner/replace_windows.go`, and `internal/dal/tool/patch/replace_root_windows.go`. Following `crush` (`internal/fsext/retry.go`), transient `ERROR_ACCESS_DENIED` and `ERROR_SHARING_VIOLATION` failures back off exponentially from `1ms` to `50ms` within the one-second ceiling in [Event journal](../spec/journal.md), [Local runner](../spec/runner.md), and [Edit styles](../spec/edit-styles.md). Directory destinations fail fast without retrying. Read-only regular targets clear temporarily and restore on failure, or stay read-only when the target mode lacks owner write.
- Pinned traversal and `openat` / `os.Root` helpers: `CleanRelative`, `OpenPinned`, `OpenNoFollow`, `LstatNoFollow`, `OpenRootDir`, and `OpenDirAt` unify directory validation across `internal/dal/runner` and `internal/dal/tool/patch`. They consolidate Linux `openat2` (`RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS`), Unix `openat` (`O_NOFOLLOW | O_DIRECTORY`) with `Fstatat` symlink checks, Windows `NtCreateFile` (`OBJ_DONT_REPARSE` with `FILE_OPEN_REPARSE_POINT` fallback), and `os.Root`.
- Non-blocking regular-file reads: `OpenNoFollow`, `ReadRegularAt`, and `ReadRegularRoot` open with `O_NONBLOCK` and check `Mode().IsRegular()` via `fstat` before reading. They refuse FIFOs, directories, devices, and symlinks without blocking, matching `hermes-agent` (`tools/file_operations_native.py`) and `oh-my-pi` (`crates/xfs/src/fs/native/unix.rs`).
- Exclusive synced writes: `WriteExclusiveAt` and `WriteExclusiveRoot` share `writeSyncedFile`. That helper creates an exclusive file, sets its mode, writes bytes, calls `Sync`, and closes (unlinking on mid-write failure), matching `mako` (`pkg/fsutil/atomicfile.go`).

## Enforcement

`just lint` enforces `fsutil-leaf` via `depguard`, failing if any file under `internal/dal/fsutil/**` imports `github.com/gosuda/dalgona/llmstub` or a package under `github.com/gosuda/dalgona/internal/` or `github.com/gosuda/dalgona/dal/`.
`internal/dal/fsutil` tests verify `CleanRelative` boundary escapes, symlink and trailing-symlink `ENOTDIR` refusals, `O_NONBLOCK` FIFO rejection, `WriteExclusiveAt`/`WriteExclusiveRoot` atomicity, and `synctest`-driven Windows exponential backoff (`1ms` through `50ms`) and one-second deadline boundaries.
Caller tests in `internal/dal/journal`, `internal/dal/runner`, and `internal/dal/tool/patch` exercise `RetryRename`, `ReplaceFile`, `ReplaceInRoot`, `OpenPinned`, `OpenNoFollow`, `OpenRootDir`, `ReadRegularAt`/`ReadRegularRoot`, and `WriteExclusiveAt`/`WriteExclusiveRoot` through each package's public seam.

## Rejected alternatives

- Retaining separate retry and traversal implementations in `journal`, `runner`, and `patch`. It lost because three Windows retry loops and two symlink-refusing traversal paths drifted in error mapping, backoff, and boundary behavior.
- Adopting `crush`'s two-second total retry budget directly. It lost because [Event journal](../spec/journal.md), [Local runner](../spec/runner.md), and [Edit styles](../spec/edit-styles.md) explicitly mandate a one-second Windows retry window.
- Exporting speculative path-based atomic-write wrappers not called by the consolidated packages. It lost because a shallow leaf package exposes only primitives that remove existing duplication.
- Allowing `internal/dal/fsutil` to import `internal/dal/tool` or `internal/dal/runner` for typed error wrappers. It lost because domain error classification belongs at each caller seam so `fsutil` stays a dependency-free leaf.
