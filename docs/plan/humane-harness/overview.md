# Humane dal and dalgona suite overview plan

## Companion plan documents

Anchor: Christopher Alexander, David Parnas, Edward Tufte

Each subsystem lives in its own repository plan document so contributors and agents load only the contracts their wave changes:

- [Provider auth, two-tier fallback, presets, and usage plan](provider-auth-and-fallback.md): Wave 1 six-subscription OAuth ports, `oh-my-pi`-style two-tier fallback (`internal/dal/auth/pool` and `internal/dal/model/fallback`), `/preset`, `/usage`, and live QC.
- [First-principles rebuild plan](first-principles-rebuild.md): Waves 2 to 4 UI physics repairs across TUI, Web PC and Mobile, and Native Gio, static 3-state Dalgona candy marks, fenced keywords, `internal/driftgate`, adaptive AST diffs, zero-token block ledger and `recall_block`, unified Starlark orchestration (`boost`, `teamwork`, `swarm`) and live topology viewer, `daltoki` PR Taste Guardian, and Power Pack.
- [Confirmed three-tier state-machine specification](state-machine-workflow.md): States, entry conditions, 5-field guarded transitions, milestone outcomes, and five illegal transitions.
- [Autoplan task ledger](../../../tasks/autoplan-ledger.jsonl): Ordered monotonic task ledger continuing after the 35 baseline entries (`ENG-28..ENG-35`, `CEO-03..CEO-05`, `DES-04..DES-07`, `DX-04..DX-07`).
- [Origin dialogue](../../origin-dialogue.md), [cited technical research](../../../research/technical-tui-codebase-flow-and-agent-block-compaction-2026-12-10.md), and [116-candidate ideation ledger](../../ideation/exciting-tui-codebase-flow-and-agent-block-architecture.md): Grounding evidence, research citations, and verified survivor selection behind this plan.

## Product charter, brand proof, and non-negotiable invariants

Anchor: Christopher Alexander, Dieter Rams, Tony Hoare

### Positioning and catchphrases

- Hero catch: `"The last software, made humane."` (parodies "Agents are the last software" without puffery).
- Sub-catch (`Q21`): `"Forged on hardcore systems. Tailored by nerd, crafted for humans."`
- Real-world proof anchors (`Q21`): [README.md](../../../README.md) and [SOUL.md](../../../SOUL.md) ground this standard in systems work across [`gosuda`](https://github.com/gosuda) (`gosuda/bitcoin-rs`, `gosuda/sloplint`, `gosuda/LoGOs`, `gosuda/portal-tunnel`, `gosuda/gglint`, `gosuda/gvx-serverless-actions-runner`) and [`metaphoric-dev`](https://github.com/metaphoric-dev).

### Bounded consumers

1. Terminal engineers running standalone `dal` locally or over SSH and `tmux` (`cmd/dal`, `internal/dal/**`).
2. Multi-thread engineers operating `dalgona` daemon across Web browsers on PC and mobile phones (`web/src/**`) and the Native Gio desktop app (`cmd/dalgona-gui`, `internal/dalgona/gui/**`).
3. Maintainers running `daltoki` (`internal/dalgona/daltoki/**`) for issue triage, scope refusal drafting, autonomous PR taste review, and operator-approved fix PRs.

### Non-negotiable invariants

Full normative rules with scope and enforcement live in [INVARIANTS.md](../../../INVARIANTS.md):

- Journal integrity: Thread history MUST remain append-only under [journal.md](../../dal/spec/journal.md) and [recovery.md](../../dal/spec/recovery.md).
- Side questions: `/btw` MUST write `0` journal entries and mutate `0` prompt-cache prefixes.
- File rewind safety: `/rewind` and `/tree` MUST move journal branch pointers only. Explicit `/undo-files` MAY restore `PreBlob` snapshots only when `0` mutating `ClassExec` commands ran in the span, current disk SHA-256 equals `PostSHA`, and `TargetBlob.Blob == TargetSHA`.
- Provider honesty: OAuth and API-key adapters MUST use documented flows only, with `0` client-identity spoofing and `0` tool-attestation spoofing.
- Two-tier fallback safety: Credential and model rotation MUST happen pre-delta only, never mid-stream after text or tool-call deltas emit.
- Package boundaries: `internal/dal/**`, `dal/model/**`, and `cmd/dal/**` MUST NOT import `internal/dalgona/**`, and headless binaries `cmd/dal` and `cmd/dalgona` MUST NOT import `gioui.org/**` ([.golangci.yml](../../../.golangci.yml)). Complexity limits stay `cyclop <= 9` and `gocognit <= 14`.
- Zero prose comments: Source files MUST pass `internal/commentgate` and new direct `go.mod` pins MUST pass `internal/pingate` sync with [dependencies.md](../../dal/decisions/dependencies.md).
- Interface physics: Finished transcript rows stay immutable, bottom dock height stays constant across keyword highlights, subagent ticks, and `/` or `@` popups, idle FPS stays `0` across all three interfaces, status badges pair icons and marks with words, top headers show `0` raw token numbers, and coarse-pointer targets measure at least `44x44px` ([DESIGN.md](../../../DESIGN.md)).
- Outward GitHub safety: `daltoki` PR taste reviews MUST space writes `>= 1s` per host, update one idempotent comment (`<!-- daltoki:taste:<pr> -->`) in place, latch immediately on HTTP `429` or `403`, and wait for operator `expectedRevision` SHA-256 CAS approval before pushing any Fix PR branch.

## Grounded toolchain and dependency pins (2026-12-10)

Anchor: Richard Feynman, Tony Hoare, John Carmack

Values below match inspected manifests ([go.mod](../../../go.mod), [web/package.json](../../../web/package.json), [.github/workflows/ci.yml](../../../.github/workflows/ci.yml)) and Commit 6 (`e4751ed822365890f0ebbbd646dab2101254e9c1`) plus `2026-12-10` verified upstream Active LTS pins:

| Component | Baseline tree | Target pin | Source and security note |
|---|---|---|---|
| Go language / toolchain | `go 1.27.4` / `toolchain go1.27.5` | `go1.27.5` | [go.mod](../../../go.mod) lines 3 to 5, [dependencies.md](../../dal/decisions/dependencies.md) line 25 |
| Node.js CI runtime | `24` (CI) / `26.13.1` (doc) | `26.15.0` Active LTS | [.github/workflows/ci.yml](../../../.github/workflows/ci.yml) line 340, fixes `CVE-2026-143941`, `CVE-2026-143942`, `CVE-2026-143943`, `CVE-2026-143948` (`2026-12-09`) |
| `pnpm` | `12.28.0` | `12.28.0` | [web/package.json](../../../web/package.json) line 6 |
| `goldmark` | `github.com/yuin/goldmark v1.8.7` | `github.com/yuin/goldmark/v2 v2.1.17` | Commit 6 `e4751ed822365890f0ebbbd646dab2101254e9c1` |
| `bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`, `cvt` | `v2.3.0`, `v2.2.2`, `v2.1.1`, `v1.0.0` | Keep pinned | [go.mod](../../../go.mod) lines 15 to 19 |
| `chroma/v3`, `d2`, `go-mermaid`, `gioui.org` | `v3.1.0`, `v0.11.0`, `v0.1.6`, `v0.10.3` | Keep pinned | [go.mod](../../../go.mod) lines 21 to 48 |
| Svelte, Kit, Vite, Vitest, Biome, TypeScript | `5.60.2`, `3.5.2`, `8.4.2`, `5.1.2`, `2.6.10`, `6.0.3` | Keep pinned (`ts` stays `6.0.3`) | [web/package.json](../../../web/package.json) lines 28 to 43, [web-toolchain.md](../../dalgona/decisions/web-toolchain.md) line 5 |
| `@d2lang/d2`, `beautiful-mermaid`, `nomnoml` | `0.3.0`, `1.1.3`, `1.7.0` | Keep pinned | [web/package.json](../../../web/package.json) lines 19 to 26 |

## Ordered workstreams, waves, and verification gates

Anchor: Christopher Alexander, Tony Hoare, John Carmack

### Workstream A: Finish authorized dependency upgrade PR on `chore/upgrade-dependencies`

Anchor: Tony Hoare, Richard Feynman, John Carmack

1. Step A1 (Isolate `inits` `AGENTS.md` edit): Keep `chore/upgrade-dependencies` strictly dependency-scoped by stashing or holding the `AGENTS.md` charter rewrite for Workstream C Wave 0.
2. Step A2 (Land Commit 6): Cherry-pick Commit 6 (`e4751ed822365890f0ebbbd646dab2101254e9c1`, `goldmark/v2 v2.1.17`) onto `chore/upgrade-dependencies`.
3. Step A3 (Commit 7 Node `26.15.0` CI alignment and dependency docs): Update [.github/workflows/ci.yml](../../../.github/workflows/ci.yml) (`node-version: "26.15.0"`), [web-toolchain.md](../../dalgona/decisions/web-toolchain.md) (`26.15.0` Active LTS `2026-12-09` plus CVE list), and [dependencies.md](../../dal/decisions/dependencies.md) (`50`-query OSV batch summary) in one atomic commit.
4. Step A4 (Rebase, verify, publish PR): Rebase `chore/upgrade-dependencies` onto `origin/main`. Pass `SIGHUP=SIG_DFL just verify`, `PKG_CONFIG=/usr/bin/pkg-config just desktop-check-static`, and `just verify-shared`. Unset repo-local git identity, push `chore/upgrade-dependencies` (`>= 1s` host spacing, no force-push, no agent trailers), open PR `Upgrade Go, web, Cloudflare, and CI dependencies` against `main`, and verify via `gh pr view`.

### Workstream B: Apply approved `dstack-skills` updates `S1..S4` (`A2`, local-only)

Anchor: Dieter Rams, Italo Calvino, David Parnas

1. Step B1 (`S1` same-turn `ask_question` rule): Update `dstack-skills/plugins/dstack-core/skills/askme/SKILL.md` so a ready question frontier fires `ask_question` in the same turn and never ends with deferred prose.
2. Step B2 (`S2` pruned directory walk): Update `dstack-skills/plugins/dstack-planning/skills/prism/SKILL.md` to prune `.git`, `.references`, `node_modules`, `.outline`, `bin`, and `dist` via `os.walk` or `rg`/`fd` instead of unpruned `rglob`.
3. Step B3 (`S3` shard pools above 40): Update `dstack-skills/plugins/dstack-planning/skills/ideate-multiple-agents/SKILL.md` to split full-pool critic and reviewer inputs into `<= 25`-item sub-batches merged by a synthesizer when candidate pools exceed `40` items.
4. Step B4 (`S4` monotonic ledger IDs): Update `dstack-skills/plugins/dstack-core/skills/autoplan/SKILL.md` to inspect existing `tasks/autoplan-ledger.jsonl` maximum IDs per domain prefix before generating new IDs.
5. Step B5 (Local render, validate, cache sync): Run `just render && just check` inside `dstack-skills` (both exit `0`), sync the four updated `SKILL.md` files into local plugin caches, and push nothing to remotes.

### Workstream C: Build the humane `dal` and `dalgona` suite (`mode: local-only`)

Execute in isolated worktrees off updated `main`, landing each verified wave in order:

- **Wave 0: Charter, origin dialogue, cited research, 116-candidate ideation ledger, plan docs, and autoplan ledger**
  Anchor: Christopher Alexander, Richard Feynman, Italo Calvino
  1. Apply the tightened [AGENTS.md](../../../AGENTS.md) and publish [SOUL.md](../../../SOUL.md), [INVARIANTS.md](../../../INVARIANTS.md), and [TASTE.md](../../../TASTE.md) at repository root, linked from [docs/README.md](../../README.md) during integration.
  2. Publish [docs/origin-dialogue.md](../../origin-dialogue.md) in plain English with brief original Korean quotes in parentheses only where nuance matters (`A4`).
  3. Publish [technical research](../../../research/technical-tui-codebase-flow-and-agent-block-compaction-2026-12-10.md) (`>= 80%` cited prose), [116-candidate ideation ledger](../../ideation/exciting-tui-codebase-flow-and-agent-block-architecture.md) (`17` verified survivors plus `99` explicit rejections), and the four durable plan documents under `docs/plan/humane-harness/`.
  4. Append the 19 monotonic ledger rows (`ENG-28..ENG-35`, `CEO-03..CEO-05`, `DES-04..DES-07`, `DX-04..DX-07`) to [tasks/autoplan-ledger.jsonl](../../../tasks/autoplan-ledger.jsonl).
  5. Verify: `just docs-links && just spec-style && SIGHUP=SIG_DFL just verify` exits `0`.

- **Wave 1: Six subscription providers, `oh-my-pi` two-tier auth/model fallback pool, `/preset`, `/usage`, and live user QC**
  Anchor: David Parnas, Tony Hoare, John Carmack
  1. Deliver every contract in [provider-auth-and-fallback.md](provider-auth-and-fallback.md) and sync [providers.md](../../dal/spec/providers.md), [oauth.md](../../dal/spec/oauth.md), [config.md](../../dal/spec/config.md), [docs/README.md](../../README.md#decisions), and [.golangci.yml](../../../.golangci.yml).
  2. Verify offline: `SIGHUP=SIG_DFL just verify` exits `0` with adversarial mock-server negative controls for `401` single refresh, `429`/`529` cooldown rotation, `402`/quota exhaustion and expired-subscription rotation (`subscription_expired`, `plan_expired`, `billing_not_active`, `invalid_grant`, policy `403`), Tier 1c same-model alternate provider hop, Tier 2 cross-model wire-projection handoff, and post-delta mid-stream fallback prohibition.
  3. **Mandatory interactive pause**: Stop autonomous execution after offline Wave 1 passes and walk the user through interactive browser or device login and 6-point live QC (1. token save, 2. token stream, 3. tool round-trip, 4. reasoning effort clamp, 5. `/usage` live quota readout, 6. multi-slot and preset pre-delta fallback) across all 6 subscriptions (`Anthropic OAuth`, `OpenAI OAuth`, `Muse Code`, `Grok`, `ZAI`, `Devin`). Fix any live wire or quota parser mismatch before starting Wave 2.

- **Wave 2: P0/P1 UI physics repairs, `>= 24px` static 3-state candy assets, fenced keywords, and `internal/driftgate`**
  Anchor: John Carmack, Dieter Rams, Kenya Hara
  1. Execute every TUI, Web PC and Mobile, Native Gio, static 3-state Dalgona candy asset, keyword-fencing, and `internal/driftgate` change in [first-principles-rebuild.md](first-principles-rebuild.md), wired into [justfile](../../../justfile) `verify`.
  2. Verify: `SIGHUP=SIG_DFL just verify && just web-check && PKG_CONFIG=/usr/bin/pkg-config just desktop-check-static && just live-tui-e2e`, plus offscreen Gio `TestRenderDir` PNG visual inspection and headless Chrome CDP `320px`/`375px`/`1440px` audits (`scrollWidth <= innerWidth`, `44x44px` coarse targets, `0` idle FPS).

- **Wave 3: Adaptive single-file AST diffs, zero-token block ledger, unified Starlark orchestration, and live topology viewer**
  Anchor: Edsger W. Dijkstra, Claude Shannon, Edward Tufte
  1. Implement the adaptive AST diff plus `/flow` cross-file query, Go algebraic block ledger plus `80%` `smol` digest and `recall_block`, unified `internal/dalgona/orchestrate` plus `boost.star`/`teamwork.star`/`swarm.star` and standalone `dal` `task`/`eval`, wired Starlark `Plugins.Commands()`/`RunCommand`/`EventSessionStart` in [scripthost.go](../../../internal/dalgona/scripthost/scripthost.go), 1-row `150ms` subagent dock, and 2D pan-zoom / Unicode lane-tree topology viewer as specified in [first-principles-rebuild.md](first-principles-rebuild.md).
  2. Verify: `SIGHUP=SIG_DFL just verify && just live-tui-e2e && just web-check && PKG_CONFIG=/usr/bin/pkg-config just desktop-check-static` with property and adversarial tests covering disjoint `writes`, `git apply --3way` conflict rejection, lossless `recall_block` SHA-256 round-trip, and intra-function predicate diff visibility.

- **Wave 4: `daltoki` PR Taste Guardian, `/btw`, `/undo-files`, 2-tier `/bug`, Power Pack, `good-readme`, and full close-out**
  Anchor: Christopher Alexander, Richard Feynman, Dieter Rams
  1. Ship `daltoki` Issue Scope Gatekeeper plus Auto-Posted Idempotent PR Taste Guardian (`<!-- daltoki:taste:<pr> -->`) plus 3-Node CAS Fix Graph, `/btw`, `/undo-files`, 2-tier `/bug`, 4-reference Power Pack, and `good-readme` [README.md](../../../README.md).
  2. Run prose sweep across new user-facing Markdown, Live TUI (`tmux`), Web (headless Chrome PC and Mobile), and Gio (`TestRenderDir`) QC, simplification, independent review, 16-anchor Spine audit, and final completion verification.

## Pitfalls, negative controls, and re-plan triggers

Anchor: Richard Feynman, Tony Hoare, Herbert Simon

### Adversarial negative controls required before sign-off

1. Pre-delta vs post-delta fault injection: Confirm a mock provider emitting 1 text delta before dropping connection returns an explicit stream error and triggers `0` credential or model switches.
2. Intra-function logic-bug diff: Confirm changing a single conditional operator (`<=` to `<`) inside a 40-line Go function renders the full unified inline diff instead of collapsing behind an empty symbol header.
3. Disjoint territory collision: Confirm two parallel workers claiming overlapping paths fail compile time in `internal/dalgona/orchestrate`, and an un-merged patch conflict fails `git apply --3way` without partial workspace corruption.
4. `ClassExec` `/undo-files` block: Confirm any span containing a mutating shell command refuses `PreBlob` disk restore, while a pure `write_file`/`patch` span restores cleanly on matching `PostSHA`.
5. `daltoki` `429`/`403` latch and Fix PR CAS guard: Confirm HTTP `429` halts subsequent outward comments and stale `expectedRevision` returns `stale_revision` before `git push`.

### Re-plan triggers

Stop and re-plan immediately if any condition below occurs:

- Any OAuth provider (`muse-code`, `xai`, `zai`, `devin`, `anthropic`, `chatgpt`) requires browser CAPTCHA, undocumented binary attestation, or spoofed headers to obtain tokens (stop under security guidelines, document the exact HTTP error, and fall back to documented API-key auth).
- Cross-provider message replay fails HTTP `400` on a live Wave 1 subscription stream due to thinking-signature or tool-ID rules not covered in the wire projection table.
- Any shared core feature in `internal/dal/**` cannot satisfy requirements without importing `internal/dalgona/**` or `gioui.org/**`.
- Bubble Tea v2 (`v2.3.0`) `tea.Raw` escapes fail inside `tmux` passthrough during `just live-tui-e2e` (fall back cleanly to text mark and Unicode Box Art without corrupting terminal cursor state).
- Dependency upgrade rebase onto `origin/main` hits conflicting `go.mod` or `web/pnpm-lock.yaml` commits.

## Autoplan review disposition and task ledger

Anchor: Christopher Alexander, Richard Feynman, Edsger W. Dijkstra

- `CEO` review: Enforced `"The last software, made humane."` positioning, `gosuda` plus `metaphoric-dev` proof in [README.md](../../../README.md) and [SOUL.md](../../../SOUL.md), `>= 24px` 3-state static candy craft without ASCII clutter, and interactive 6-subscription verification.
- `Design` review: Enforced P0 UI physics fixes ahead of new surface chrome, `>= 44x44px` coarse touch targets, fixed dock height, status words beside every icon and mark, and 4-palette conformance.
- `DX` review: Separated `/preset` from `/model`, kept `/rewind` non-destructive beside explicit `/undo-files`, kept `/btw` zero-journal, and wired the 4-reference Power Pack cleanly behind Spine gates.
- `Engineering` review: Replaced speculative LLM background churn with zero-token algebraic block compaction and single-file AST headers, unified 5 orchestration modes into `internal/dalgona/orchestrate` plus 3 Starlark recipes, added `internal/driftgate` to `just verify`, and bounded `daltoki` auto-posts and CAS fix pushes.
- `Prism` (`P1..P4`) adversarial check: Eliminated mid-stream credential swapping, intra-function diff blindness, `100ms` subagent repaint thrashing, and unpruned directory walks.

All 19 monotonic continuation items (`ENG-28..ENG-35`, `CEO-03..CEO-05`, `DES-04..DES-07`, `DX-04..DX-07`) are recorded after the 35 baseline entries in [tasks/autoplan-ledger.jsonl](../../../tasks/autoplan-ledger.jsonl).
