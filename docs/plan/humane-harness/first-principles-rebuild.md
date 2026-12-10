# First-principles rebuild plan: interface physics, AST ledger, orchestration, and daltoki

This document combines the approved Wave 2 through Wave 4 interface physics, first-principles architecture cuts, `internal/driftgate`, adaptive AST diff, zero-token block ledger, unified Starlark orchestration, and `daltoki` taste guardian plans.

## Inspected repository facts

Anchor: John Carmack, David Parnas, Richard Feynman

### Terminal UI (`internal/dal/tui`, `internal/dal/diagram`)

- [review.go](../../../internal/dal/tui/review.go) lines 362 to 364 append `r.kittyUpload` inline on every `reviewView()` call, bypassing `uv.IndependentLine` and re-transmitting multi-100 KiB PNGs on every `j`, `k`, or mouse wheel tick.
- [review.go](../../../internal/dal/tui/review.go) lines 82 and 253 key review state by mutable slice index and `clear(r.wrapped)` at 256 lines, causing frame drops and stale entries on append.
- [update.go](../../../internal/dal/tui/update.go) line 647 concatenates `m.markOverlay()` (`\x1b[s...\x1b[u` and `OSC 1337`) directly into Bubble Tea v2 `View.Content`, which `uv.StyledString` strips (breaking iTerm2 marks 100%) while displacing Kitty image `i=2141` onto the status band.
- [blocks.go](../../../internal/dal/tui/blocks.go) line 164 flushes fenced code lines one block per line rather than keeping an open fence in a single tail block.
- [anchor.go](../../../internal/dal/tui/anchor.go) lines 70 and 237 park the visible cursor at `(0, 0)` during `settleDelay` and omit DEC `?2026` synchronized updates plus `?7l` autowrap guards during dock moves.
- [raster.go](../../../internal/dal/diagram/raster.go) lines 20 to 23 and 66 to 92 rasterize diagrams at `10x20` pixels per cell and select `mermaid.Dark` / `d2themescatalog.DarkMauve` purple palettes instead of the four [DESIGN.md](../../../DESIGN.md) palettes.
- [dock.go](../../../internal/dal/tui/dock.go) line 86 collapses multiline composer rows to 1 line when `/` or `@` popups open.
- [panels.go](../../../internal/dal/tui/panels.go) lines 286 to 289 allow panel footer rows to exceed the `78`-cell cap.

### Web PC and mobile (`web/src`, `web/checks`)

- [reducer.ts](../../../web/src/lib/reducer.ts) lines 565 to 574 (`shouldAutoScrollForUpdate`) return `false` when `previous.lastId === next.lastId`, halting transcript follow while tokens stream into the active item.
- [diagrams.ts](../../../web/src/lib/diagrams.ts) lines 49 to 78 re-render D2 and Mermaid SVGs without a content-hash LRU cache or 2D pan-zoom viewer.
- [app.html](../../../web/src/app.html) line 5 omits `interactive-widget=resizes-content`, and [App.svelte](../../../web/src/lib/components/App.svelte) lines 488 and 659 omit `window.visualViewport` sync and full 4-edge `env(safe-area-inset-*)` insets.
- [ChangedFilesDrawer.svelte](../../../web/src/lib/components/ChangedFilesDrawer.svelte) line 23 and [App.svelte](../../../web/src/lib/components/App.svelte) line 531 dock at `60rem` (`960px`), squeezing the transcript to roughly `385px`. [ApprovalCard.svelte](../../../web/src/lib/components/ApprovalCard.svelte) uses a 2-column button grid that overflows `320px` viewports, and coarse targets on `CompletionList`, `CommandPalette`, `<summary>`, and panel radios fall below `44x44px` ([target-size.js](../../../web/checks/target-size.js) line 22).

### Native Gio desktop (`internal/dalgona/gui`)

- [draw.go](../../../internal/dalgona/gui/chrome/draw.go) lines 88 to 94 paint `FocusRing` (`-grow..+grow` outside bounds) while called inside `widget.Clickable.Layout` clip rectangles (`clip.Rect{Max: size}`), clipping off 100% of keyboard focus rings across Native Gio.
- [button.go](../../../internal/dalgona/gui/chrome/button.go) lines 22 and 213 draw `InlineKeycap` borders with `inlineKeycapAlpha = 0x55` (`0x8c` / `0x55` low-alpha strokes failing 3:1 contrast against `surface`).
- [tag.go](../../../internal/dalgona/gui/shell/tag.go) line 82 calls immediate `op.InvalidateCmd{}` on every frame while `Working`, spinning at 60 to 120 Hz instead of pacing at `40ms` with cached figure draw ops.
- [figures.go](../../../internal/dalgona/gui/transcript/figures.go) lines 122 to 128 emit raw source rows `1..N` until row `0` renders, then collapse them (`return ..., true`), causing sudden upward scroll jumps.
- [commands.go](../../../internal/dalgona/gui/shell/commands.go) line 29 and [panels.go](../../../internal/dalgona/gui/panel/panels.go) line 27 block `/new` while any turn runs (`Needs: NeedsIdle`).
- [review.go](../../../internal/dalgona/gui/transcript/review.go) line 431 executes `key.FocusCmd{Tag: &r.focus}` on every enabled frame whenever no review child owns focus, stealing focus from an uncovered composer.
- [terminal.go](../../../internal/dalgona/gui/manage/terminal.go) lines 196 to 207 require separate workspace open and start clicks instead of one start action, and lines 1014 to 1023 advance fixed `scrollStep` rows per raw trackpad event.

### Keywords, plugins, orchestration, and `daltoki`

- [keywords.go](../../../internal/dal/keywords/keywords.go) lines 200 to 204 mask fenced blocks, inline backticks, and HTML tags, but do not exclude `[Paste #N]` attachment chips or `!/!!cmd` shell prefixes, allowing stray word matches inside pasted traces or shell commands.
- [plugin.go](../../../internal/dalgona/script/plugin.go) lines 24, 299 to 319, and 388 implement `Plugins.Commands()`, `RunCommand`, and `EventSessionStart` (promised in [README.md](../../../README.md) line 52 and [starlark.md](../../dal/spec/starlark.md) lines 182 to 183), yet [scripthost.go](../../../internal/dalgona/scripthost/scripthost.go) lines 48 to 109 never wire `Commands`, `RunCommand`, or `EventSessionStart` into the thread host.
- [graph/output.go](../../../internal/dalgona/graph/output.go), [postbox/postbox.go](../../../internal/dalgona/postbox/postbox.go), and `internal/dalgona/script` expose separate scheduling, mail, and workflow primitives without one shared topology compiler or standard built-in recipes for `boost`, `teamwork`, and `swarm`.
- [service.go](../../../internal/dalgona/daltoki/service.go) and [daltoki.md](../../dalgona/spec/daltoki.md) lines 40 to 88 admit open issues and `daltoki`-labeled issue fix jobs, requiring operator approval for all drafts without Ready-for-Review PR taste auto-posting, issue scope refusal drafting, or a self-verified taste node in fix graphs.
- [reporter.go](../../../internal/dalgona/report/reporter.go) provides consented GitHub failure reporting on `dalgona`, while standalone `dal`, Web, and Gio lack a zero-dependency `/bug` secret-masked clipboard bundle plus pre-filled GitHub New Issue URL fallback.
- The verified 116-candidate ideation ledger in [tui-flow-and-block-architecture.md](../../ideation/tui-flow-and-block-architecture.md) records 17 verified survivors (recallable block stubs, inline `/keywords` editing, AST test-oracle witness, hydrated compaction capsules, coalesced code-fence review, verified file restoration, shadow-sealed dual-channel compaction, turn-scoped keyword postures, fleet wave settlement, `Ctrl+O` AST diagrams and pin-to-composer steering, reverse caller cones, thrash detection, wire `structuralDelta` annotations, server-projected `AgentBlock` rollups, and `dalgona/flow/diff`) and 99 explicit rejections.

## First-principles cuts

Anchor: Dieter Rams, Italo Calvino, John Carmack

Six high-risk or over-engineered mechanisms are permanently cut and replaced by simpler primitives:

1. **LLM AST summaries and whole-repo call graphs on every edit:** Cut. Replaced by single-file `PreBlob` vs `PostBlob` Go tree-sitter header plus verbatim unified diff for `<= 24`-line edits, zero-symbol-delta intra-function edits, and languages where `HasGraph() == false`.
2. **Continuous background `smol` calls after every turn:** Cut. Replaced by zero-token Go algebraic block ledger on every turn plus one `smol` prose summary at `80%` context and 3-line recoverable stubs via `recall_block`.
3. **Five separate orchestration runtimes with Greek-mythology personas:** Cut. Replaced by one `internal/dalgona/orchestrate` runtime shipping `boost.star`, `teamwork.star`, and `swarm.star` as standard built-in Starlark recipes.
4. **Four-hue keyword highlights:** Cut. Keep `accent-text` underlines in [keywords.go](../../../internal/dal/keywords/keywords.go) with chip and shell fencing and fixed composer height.
5. **Runtime `1x1`-cell ASCII crack generation:** Cut. Replaced by pre-baked `0 FPS` static `>= 24px` SVG and PNG candy assets (`intact`, `hairline-crack`, `stamped-clean`).
6. **Silent post-delta credential or model switching:** Cut. Replaced by strict pre-delta-only two-tier fallback.

## Wave 2: Interface physics repairs, candy craft, keyword safety, and `internal/driftgate`

Anchor: John Carmack, Dieter Rams, Kenya Hara, Tony Hoare

### Shared interface places, affordances, and connections

- **Welcome place:** Shows the static Dalgona candy mark (`>= 24px`, `dalgona`) or one-color moon-and-rabbit mark (`dal`), `"The last software, made humane."` and `"Forged on hardcore systems. Tailored by nerd, crafted for humans."`, quick `/preset`, `/login`, and workspace actions, connecting directly into the transcript workspace on first submit.
- **Transcript stream place:** Renders immutable finished turn blocks with `<= 24`-line verbatim diffs or 1-line AST headers, clickable diagram cards, and clean thinking foldouts. Connects to the inspection drawer (`Ctrl+O` or card click) for `/flow` impact, full raw outputs, and 2D pan-zoom diagrams.
- **Fixed-height bottom dock place:** Houses the hairline divider, status band (including the 1-row `150ms`-coalesced subagent summary and status words beside the static candy mark), multiline composer with live keyword underlines, and ephemeral `/` or `@` completion overlays above the composer without shifting dock height.
- **Overlay and drawer places:** Connect composer commands to dedicated non-blocking panels (`/preset`, `/usage`, `/login`, `/agents` Topology Canvas, `/btw` zero-journal floating modal, `/bug`, `/rewind`, `/undo-files`) with `Esc` returning focus cleanly to the composer.

### Critical and high-priority interface physics repairs

- **TUI:**
  1. Upload Kitty diagram frames once per `(kittyID, gen)` via `tea.Raw` tracked in `outputState.kittyUploaded`. Send Kitty and iTerm2 brand marks via out-of-band `tea.Raw` / `tea.View.Images` outside `View.Content`.
  2. Keep open fenced code blocks in one mutable tail block. Hide the cursor during probe landing and wrap `relocateDock` and screen flushes in DEC `?2026` plus `?7l` (chunked at `16 KiB` under `TMUX`).
  3. Key review entries and wrap caches by stable `itemID` with FIFO bound. Rasterize diagrams at `20x40` cell HiDPI mapped strictly to the active [DESIGN.md](../../../DESIGN.md) palette (no purple or mauve themes).
  4. Preserve multiline composer row count when `/` or `@` popups open. Clamp panel footers to `panelRowWidth` (`<= 78` cells).
- **Web PC and Mobile:**
  1. Replace `shouldAutoScrollForUpdate` reliance on ID changes with a `ResizeObserver` on `.transcript-inner`, auto-disengaging on upward `wheel`, `touchmove`, or scroll delta from pixel zero.
  2. Add a content-hash SVG LRU cache in `diagrams.ts` and an interactive 2D drag and pinch pan-zoom `DiagramViewer.svelte` modal or drawer component.
  3. Update `app.html` (`interactive-widget=resizes-content`), sync `--vvh`/`--vv-offset` from `window.visualViewport` for iOS and Android soft keyboards, enforce 4-edge `env(safe-area-inset-*)`, raise drawer dock breakpoint to `70rem`, stack `ApprovalCard` actions below `28rem`, and enforce `>= 44x44px` hitboxes under `pointer: coarse` in `target-size.js`.
- **Native Gio:**
  1. Expand paint and clip bounds before painting `FocusRing` outside `ButtonBox` and `Clickable` bounds so 100% of keyboard focus rings render unclipped. Raise `InlineKeycap` border alpha to pass `>= 3:1` and `4.5:1` contrast.
  2. Throttle `Working` breath invalidation to `40ms` (`25 Hz`, `0` idle FPS when settled) and cache `figure.Canvas` `op.CallOp` macros between resizes.
  3. Reserve deterministic initial figure height on row `0` and suppress rows `1..N` of diagram fences from frame 1 to eliminate layout jump.
  4. Allow `/new` while another thread runs. Remove per-frame unconditional `FocusCmd` capture in `reviewer.focusOrder`. Unify `Terminal` workspace grant and start to 1 click and accumulate fractional wheel deltas before stepping rows.

### Static 3-state Dalgona candy craft and keyword safety

- **Static `>= 24px` 3-state Dalgona candy assets (`0 FPS`, `craft_detail = true` default on `dalgona`):**
  1. Render pre-baked static SVG and PNG variants (`intact`, `hairline-crack`, `stamped-clean`) strictly on `>= 24px` `dalgona` graphic slots (Web header and empty state, Native Gio header and empty state, out-of-band `tea.Raw` Kitty graphic mark), never inside `1x1` ASCII cells. Core `dal` retains its one-color moon-and-rabbit mark.
  2. Transitions follow [state-machine-workflow.md](state-machine-workflow.md) (`intact -> hairline-crack` when `contextPct >= 85` or `>= 3` consecutive failing verification turns, `hairline-crack -> intact` on `/compact`, `/new`, or green verify, and `intact -> stamped-clean` crisp rabbit-crescent groove separation upon green verified turn completion).
  3. Always pair the graphic state with explicit status-band words (`Ready`, `High context · 85%+`, `Stuck · 3 fails`, `Verified`), keeping [DESIGN.md](../../../DESIGN.md) brand hex colors (`Face #DA702C`, `Rim #9D4310`, `Highlight #FFFCF0 45%`).
- **Safe keyword fencing:**
  1. Reject 4-hue keywords. Keep `accent-text` underlines in [keywords.go](../../../internal/dal/keywords/keywords.go), add `/keywords` inline customization modal, apply keyword effort overrides strictly per turn, and mask `[Paste #N]` attachment tokens plus `!/!!` shell command lines out of keyword spans.
  2. Reserve constant space for Gio keyword captions inside the composer dock so activating a keyword never triggers a `24dp` vertical dock jump.

### Bidirectional drift gate (`internal/driftgate`)

Add `internal/driftgate` running fast repo-local bijection checks inside `just verify` so doc, CI, config, auth, command, script, and theme drift fail automatically before commit:

1. CI and web toolchain bijection: Node runtime version in [.github/workflows/ci.yml](../../../.github/workflows/ci.yml) MUST match [web-toolchain.md](../../dalgona/decisions/web-toolchain.md) (`go.mod` toolchain already matches [dependencies.md](../../dal/decisions/dependencies.md) via `internal/pingate`).
2. Configuration bijection: Every documented key in [config.md](../../dal/spec/config.md) MUST match exported Go TOML tags in `internal/dal/config` and `internal/dalgona/config`.
3. Provider and OAuth bijection: Every ID returned by `auth.Providers()` MUST have active coverage in [providers.md](../../dal/spec/providers.md) and [oauth.md](../../dal/spec/oauth.md).
4. Command parity: Shared slash commands registered across TUI, Web, and Gio command registries MUST stay aligned (explicitly listing intentional surface-only commands).
5. Starlark plugin surface parity: Every hook and command constant exported by [plugin.go](../../../internal/dalgona/script/plugin.go) (`EventSessionStart`, `Commands`, `RunCommand`) MUST be consumed by [scripthost.go](../../../internal/dalgona/scripthost/scripthost.go) or the thread command router.
6. Design token bijection: Core color and spacing constants across `internal/dal/tui`, `web/src/lib/theme`, and `internal/dalgona/gui/theme` MUST match [DESIGN.md](../../../DESIGN.md).

## Wave 3: Adaptive AST diff, zero-token block ledger, and unified Starlark orchestration

Anchor: Edward Tufte, Claude Shannon, Edsger W. Dijkstra, David Parnas

### Adaptive AST diff, zero-token block ledger, and `recall_block`

- **Adaptive inline diff:**
  - Show full verbatim unified diff inline whenever `changedLines <= 24`, when an intra-function diff changes zero AST symbol, call, or import nodes (protecting predicate, bound, or lock fixes from hiding), or when `HasGraph() == false` (18 of 23 grammars).
  - For multi-symbol refactors above 24 lines in Go, TypeScript, Python, Rust, or Java, parse `PreBlob` and `PostBlob` only (`<= 2` tree-sitter parses per file, `0` LLM calls, `0` full-workspace scan) to render a 1-line structural diff summary (`+2 funcs · ~1 signature · 3 calls`) expandable on `Enter` or click, or full inspection in `Ctrl+O` and `/flow`.
- **Zero-token Go algebraic block ledger and `recall_block`:**
  - On every finished turn, append deterministic Go metadata to the block ledger (`touchedFiles`, `editedSymbols`, `commands + exitCodes`, `decisions`, and immutable `blobs/<sha256>` refs) at `0` token cost.
  - Replace aged heavy tool outputs in prompt projection with deterministic 3-line pointer stubs containing item ID, summary metadata, and SHA-256 hash while retaining raw bytes in append-only blobs.
  - Only when live context crosses `80%` capacity, invoke `smol` once to summarize unlocked mid-thread history into structured narrative blocks while preserving raw tool and file bytes retrievable losslessly by the model via `recall_block`.

### Unified orchestration runtime, wired plugins, and live visual topology

- **Unified `internal/dalgona/orchestrate`:**
  - Unify `internal/dalgona/graph`, `internal/dalgona/postbox`, and `internal/dalgona/script` behind one clean interface (`Compile(recipe)`, `Run(ctx, spec)`, `TopologySnapshot()`).
  - Enforce acyclic `needs` dependencies, disjoint `writes` path globs across parallel `git worktree` sandboxes, atomic merge verification via `git apply --3way` (rejecting any out-of-territory write or merge conflict), turn-boundary `postbox` peer delivery, and Starlark `Plugins.Commands()`, `RunCommand`, and `EventSessionStart` wiring in [scripthost.go](../../../internal/dalgona/scripthost/scripthost.go).
  - Standalone `dal` exposes the same built-in `boost`, `teamwork`, and `swarm` recipes through an in-process `task` and `eval` runtime subset without importing `internal/dalgona`.
- **Three built-in Starlark recipes:**
  1. `boost.star`: `plan` (Lead) -> parallel cross-lens critique (`Advisor` plus taste lens) -> disjoint parallel territory build -> independent oracle and taste verification gate.
  2. `teamwork.star`: Lead coordinator plus typed specialist workers with explicit `writes` slices and turn-boundary postbox updates.
  3. `swarm.star`: Shared postbox message board plus explicit task lease claims (`MaxLeaseIdle`, heartbeat tracking, stagnation loop breaker after 3 identical verification failures).
- **Subagent dock and adaptive topology viewer:**
  - Bottom dock shows 1 fixed-height row coalesced at `150ms` (`[3 active · auth Editing oauth.go · test Running go test]`, promoting `Waiting` attention immediately with `0` idle redraws).
  - Interactive topology viewer (`/agents`, `Ctrl+O` Topology tab, Web and Gio 2D drag and pinch pan-zoom viewer) renders worker nodes, `needs` edges, `writes` paths, and `postbox` mail flows, falling back automatically to an ASCII and Unicode lane tree below `80` columns or over non-graphics SSH and `tmux`.

## Wave 4: `daltoki` PR taste guardian, safe tools, power pack, and `good-readme`

Anchor: Christopher Alexander, Richard Feynman, Dieter Rams

- **`daltoki` reviewer and autonomous PR taste guardian:**
  - Issue scope gatekeeper: Triages incoming feature issues against [SOUL.md](../../../SOUL.md) and [TASTE.md](../../../TASTE.md), drafting polite scope-refusal comments for operator approval.
  - Autonomous PR taste guardian: Triggers on ready-for-review PRs and `daltoki`-labeled draft PRs in `[daltoki] repositories` (debouncing rapid force-pushes), runs a read-only audit against [SOUL.md](../../../SOUL.md), [TASTE.md](../../../TASTE.md), [DESIGN.md](../../../DESIGN.md), [REVIEW.md](../../../REVIEW.md), and the 16 Spine anchors, and automatically posts or updates ONE idempotent `COMMENT` review per PR (`<!-- daltoki:taste:<pr> -->`) respecting `>= 1s` host spacing and an immediate HTTP `429`/`403` latch.
  - Three-node CAS fix graph: Upgrade fix graphs to `plan -> fix -> taste-verify` (requiring zero `.github/workflows` edits, valid schema output, passing verifier, and passing `taste-verify`), gated by operator `expectedRevision` SHA-256 CAS approval before pushing `daltoki/<job>` or opening a PR.
- **Humane command trio (`/btw`, `/undo-files`, 2-tier `/bug`):**
  - `/btw`: Zero-journal, tool-free modal overlay answer with 1-key copy or composer quote insert.
  - `/undo-files`: Separate from journal-only `/rewind` and `/tree`. Restores `PreBlob` snapshots atomically only when `0` mutating `ClassExec` ran, disk SHA-256 equals `PostSHA`, and `TargetBlob.Blob == TargetSHA`.
  - `/bug`: Tier 1 (all surfaces: `dal`, Web, Gio) builds a secret-masked Markdown diagnostic bundle, copies it to clipboard, and prints or opens a pre-filled GitHub New Issue URL. Tier 2 (`dalgona` with consented [reporter.go](../../../internal/dalgona/report/reporter.go)) offers optional 1-click queue submission.
- **Four-reference power pack:**
  - Editor and input: `Ctrl+G` `$EDITOR` launch with crash-safe thread draft restore, `!!cmd` context-excluded local shell, `Shift+Tab` effort cycle, journal-backed `Ctrl+R` prompt history, WebP and WSL clipboard image paste, image-capable `read`, and `@folder/`, `@path:L1-L2`, and `@Symbol` fuzzy mentions.
  - Workflow and export: `/handoff` context summary transfer, `dal export`, `/copy diff|transcript`, `--gate <cmd>` post-turn verification, and lease-bound background `exec` jobs with silent-subagent and stagnation breakers.
  - Search, memory, and integrations: provider-native `websearch`, opt-in `.dalgona/MEMORY.md`, `thread_search`, path-glob `.dalgona/rules/*.md`, `<home>/prompts/*.md` prompt templates, `dal` `SKILL.md` discovery, `/mcp` status and reconnect panel, opt-in `dalgona` read-only `lsp` diagnostics, and `--worktree` isolated threads.
- **Public [README.md](../../../README.md):**
  - Rewrite under `good-readme` 5 gates with `"The last software, made humane."`, `"Forged on hardcore systems. Tailored by nerd, crafted for humans."`, direct [`gosuda`](https://github.com/gosuda) (`bitcoin-rs`, `sloplint`, `LoGOs`, `portal-tunnel`, `gglint`, `gvx-serverless-actions-runner`) and [`metaphoric-dev`](https://github.com/metaphoric-dev) engineering citations, quickstart commands verified against built binaries, and curated directory packet.

## Verification gates

Anchor: Richard Feynman, John Carmack

- Run `SIGHUP=SIG_DFL just verify`, `just web-check`, `just live-tui-e2e`, and `PKG_CONFIG=/usr/bin/pkg-config just desktop-check-static`.
- Run headless Chrome CDP audit against `just web` across `1440x900` (night and day), `375x812`, and `320x640` mobile viewports verifying `scrollWidth <= innerWidth`, zero `target-size.js` failures under coarse pointer emulation, and live streaming scroll follow.
- Run `PKG_CONFIG=/usr/bin/pkg-config go test -tags gui,nox11,novulkan -race -count=1 -run TestRenderDir ./cmd/dalgona-gui/...` and inspect every rendered PNG confirming unclipped focus rings, crisp keycaps, `0` idle FPS, and 3-state candy assets.
