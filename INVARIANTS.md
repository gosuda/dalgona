# Invariants for dal and dalgona

This document defines the mandatory engineering invariants for `dal` and `dalgona`. The key words `MUST`, `MUST NOT`, `REQUIRED`, `SHOULD`, `SHOULD NOT`, and `MAY` are to be interpreted as described in RFC 2119.

## Journal authority, recovery, and side queries

### Append-only journal and repairable mirror

- **Invariant:** Thread journals MUST remain strictly append-only under [journal.md](docs/dal/spec/journal.md). Recovery MUST classify pending tool calls on halt or restart under [recovery.md](docs/dal/spec/recovery.md). Damaged threads MUST stay read-only, and unknown command outcomes MUST NOT rerun automatically as unexecuted.
- **Scope:** `internal/dal/journal/**`, `internal/dal/agent/**`, and Pebble `state.db` mirror projections.
- **Enforcement:** Journal authority decision ([journal-authority-and-mirror.md](docs/dal/decisions/journal-authority-and-mirror.md)), recovery tests under `just verify`, and Pebble mirror rebuild tests.

### Zero-journal side questions (`/btw`)

- **Invariant:** `/btw` side questions MUST remain tool-free, MUST write `0` journal entries, and MUST mutate `0` prompt-cache prefixes on the active thread.
- **Scope:** Ephemeral side-query RPC and client modals across TUI, Web, and Native Gio.
- **Enforcement:** Unit and race tests asserting unchanged journal sequence count and unchanged prefix SHA-256 before and after `/btw`.

### Safe rewind and explicit file restore

- **Invariant:** `/rewind` and `/tree` leaf switches MUST move append-only journal branch pointers only and MUST NOT silently overwrite disk files. Explicit `/undo-files` MAY restore `PreBlob` snapshots atomically only when `0` mutating `ClassExec` commands ran in the span, live disk SHA-256 equals `PostSHA`, and `TargetBlob.Blob == TargetSHA` (failing closed whenever secret masking altered stored blob bytes).
- **Scope:** `internal/dal/agent/**`, `internal/dal/runner/**`, and client confirmation panels.
- **Enforcement:** Adversarial `ClassExec` block tests, dirty-disk conflict tests, and secret-masking fail-closed tests.

## Secret masking and sandbox honesty

- **Invariant:** The runtime MUST mask raw secrets and `AGENTS.md` or `CLAUDE.md` snapshots before blob or journal storage under [secrets.md](docs/dal/spec/secrets.md). Documentation and UI copy MUST NOT describe the local harness sandbox as a hostile-code security boundary under [sandbox.md](docs/dal/spec/sandbox.md).
- **Scope:** `internal/dal/auth/**`, `internal/dal/agent/**`, `internal/dal/runner/**`, and all user-facing docs.
- **Enforcement:** Secret-masking tests ([secret-masking.md](docs/dal/decisions/secret-masking.md)), sandbox boundary decision ([minimal-harness-sandbox.md](docs/dal/decisions/minimal-harness-sandbox.md)), and review checks.

## Provider honesty and two-tier fallback

### Zero spoofing

- **Invariant:** All OAuth, device-code, token-minting, and API-key provider adapters MUST use documented flows only. Adapters MUST perform `0` client-identity spoofing and `0` tool-attestation spoofing.
- **Scope:** `internal/dal/auth/**`, `dal/model/**`, `internal/dal/model/**`, and declarative `[[providers]]` endpoints.
- **Enforcement:** [providers.md](docs/dal/spec/providers.md), [oauth.md](docs/dal/spec/oauth.md), and negative-control HTTP wire inspection tests.

### Lock-safe multi-slot pool and pre-delta fallback

- **Invariant:** Multi-slot credential reads and refreshes MUST hold `auth.lock` (`LockHome`), run `adoptExternalChanges` before slot selection, recheck token freshness under lock to avoid double-burning single-use refresh tokens, and write `auth.json` atomically with `0600` permissions. Two-tier fallback MUST execute strictly before the first text or tool-call delta emits. Tier 1 rotates same-model provider slots and alternate hosting providers. Tier 2 runs the assigned cross-model chain with effort re-clamping and wire projection. Once any stream delta emits, the runtime MUST NOT switch credentials or models mid-turn.
- **Scope:** `internal/dal/auth/**`, `internal/dal/model/**`, and `internal/dal/agent/**`.
- **Enforcement:** Mock-server pre-delta vs post-delta fault-injection tests with `go test -race` and the six-subscription live verification gate.

## Package boundaries, codecs, and complexity

### Product and dependency walls

- **Invariant:** `internal/dal/**`, `dal/model/**`, and `cmd/dal/**` MUST NOT import `internal/dalgona/**`. Headless binaries `cmd/dal` and `cmd/dalgona` MUST NOT import `gioui.org/**`. `internal/dal/tui` MUST import only `internal/dal/rpc`, `internal/dal/textinput`, and `internal/dal/diagram`. `gotreesitter` MUST stay confined to `internal/dal/syntax`, and copyleft grammars remain banned. Any new cross-boundary import MUST add a decision entry in [docs/README.md](docs/README.md#decisions) in the same commit. Decision files in `docs/dal/decisions/` and `docs/dalgona/decisions/` MUST NOT be deleted.
- **Scope:** All Go packages in [go.mod](go.mod).
- **Enforcement:** [.golangci.yml](.golangci.yml) `depguard` rules executed by `just verify` and `just desktop-check-static`.

### Serialization codecs and complexity bounds

- **Invariant:** Wire, journal, and hot-path JSON MUST use `encoding/json/jsontext`. Packages MUST restrict `encoding/json/v2` to cold configuration data. Protobuf wire codecs MUST use `protowire`. Provider adapters MUST use direct HTTP or streaming codecs instead of vendor SDKs. Go functions MUST stay within `cyclop <= 9`, `gocognit <= 14`, and control nesting `<= 3`.
- **Scope:** All Go packages in [go.mod](go.mod).
- **Enforcement:** [.golangci.yml](.golangci.yml) linters and `internal/pingate` synced with [dependencies.md](docs/dal/decisions/dependencies.md).

## Code hygiene, pins, and bidirectional drift gates

- **Invariant:** Source files (`.go`, `.ts`, `.js`, `.mjs`, `.cjs`, `.jsx`, `.tsx`, `.svelte`, `.py`) MUST contain zero prose comments and zero non-Go directive comments (`@ts-expect-error`, `biome-ignore`, `svelte-ignore`, `noqa`). Only permitted Go directives (`//go:build`, `//go:embed`, `//go:generate`, `//nolint:<linters> // <reason>`), contiguous cgo preambles, and registered legal notices MAY remain. Direct `go.mod` pins MUST stay synchronized with [dependencies.md](docs/dal/decisions/dependencies.md). Bidirectional CI, config, auth, command, script-plugin, and design-token mappings MUST stay synchronized across code and documentation.
- **Scope:** Entire repository.
- **Enforcement:** `internal/commentgate`, `internal/pingate`, `internal/driftgate`, `just docs-links`, and `just spec-style` inside `just verify`.

## Interface physics and accessibility

- **Invariant:** Finished terminal rows MUST stay immutable once committed. Bottom dock height MUST remain fixed per panel kind across keyword highlights, subagent ticks, and `/` or `@` popups. Idle frame rate MUST remain `0` across TUI, Web, and Native Gio. Every visual state mark and candy state MUST pair with plain status words, and top headers and transcript rows MUST show `0` raw token counts. Coarse-pointer touch targets MUST measure at least `44x44px`. `NO_COLOR`, `DAL_NO_MOTION`, and `prefers-reduced-motion` MUST preserve full state clarity without color-only or motion-only cues.
- **Scope:** `internal/dal/tui/**`, `internal/dal/diagram/**`, `web/src/**`, `internal/dalgona/gui/**`, and [DESIGN.md](DESIGN.md).
- **Enforcement:** `just live-tui-e2e`, `just web-check` (`target-size.js`), offscreen Gio `TestRenderDir` visual checks, and [DESIGN.md](DESIGN.md) drift tests.

## Orchestration isolation and outward GitHub safety

### Disjoint workspace orchestration

- **Invariant:** Unified orchestration graphs (`boost`, `teamwork`, `swarm`) MUST reject cyclic `needs` dependencies and overlapping parallel `writes` globs at compile time. Parallel worker patches MUST stay inside declared `writes` globs and MUST apply through atomic `git apply --3way`, rejecting the merge cleanly on any conflict.
- **Scope:** `internal/dalgona/orchestrate/**`, `internal/dalgona/graph/**`, `internal/dalgona/postbox/**`, and `internal/dalgona/script/**`.
- **Enforcement:** Compile-time overlap and cycle negative controls and `git apply --3way` conflict refusal tests.

### Bounded `daltoki` outward writes

- **Invariant:** `daltoki` outward GitHub writes MUST space requests at least `1s` apart per host, MUST upsert at most one idempotent `<!-- daltoki:taste:<pr> -->` review comment per PR on allowlisted repositories, and MUST latch immediately on HTTP `429` or `403` without retrying around rate limits. Automated fix graphs MUST prohibit `.github/workflows` edits and MUST wait for operator `expectedRevision` SHA-256 CAS approval before pushing a branch or opening a fix PR.
- **Scope:** `internal/dalgona/daltoki/**` and [daltoki.md](docs/dalgona/spec/daltoki.md).
- **Enforcement:** Mock GitHub `429`/`403` latch tests, stale-revision CAS tests, and workflow-edit refusal tests.

## Verification and commit discipline

- **Invariant:** Contributors MUST run `just verify` from [justfile](justfile) before every commit, plus `just desktop-check` or `just desktop-check-static` whenever `cmd/dalgona-gui` or `internal/dalgona/gui` changes. Every new behavioral test MUST pass an uncommitted mutation probe that fails on the injected defect and passes when restored. Commits MUST keep one concern per commit, use global git identity only, carry zero agent trailers, and MUST NOT run `git push`, publication, or deployment without explicit approval.
- **Scope:** All repository changes.
- **Enforcement:** [AGENTS.md](AGENTS.md), [CONTRIBUTE.md](CONTRIBUTE.md), [REVIEW.md](REVIEW.md), and CI checks in [.github/workflows/ci.yml](.github/workflows/ci.yml).
