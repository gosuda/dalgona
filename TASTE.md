# Taste guide for dal and dalgona

Good defaults beat long option menus. This guide states the concrete design, interaction, orchestration, and code-review taste rules that keep `dal` and `dalgona` sharp across every surface.

## Opinionated defaults and bounded configuration

Users get working defaults on their first command without tuning flags.

- Pick one right answer for every decision and add no toggle just to dodge a choice ([AGENTS.md](AGENTS.md)).
- Keep interactive configuration bounded: `7` core settings, `4` setup doors (`/login`, `/preset`, `/mcp`, `/usage`), and one read-only `Advanced` view for full resolved TOML inspection.
- Keep `settings.toml` for interactive UI writes and preserve hand-curated `config.toml` verbatim under [config.md](docs/dal/spec/config.md).
- Name the concrete user task before adding any slash command, panel, or package.

## Spine anchors and design discipline

Every product choice aligns with these engineering and craft principles:

- **Steve Jobs:** Complete each feature end-to-end with strong defaults before adding the next one. Never delete a needed control, state, or error path and call the emptiness minimal.
- **Dieter Rams:** Every visible element earns its place. Remove decoration that carries no operational signal.
- **Kenya Hara:** Leave quiet empty space so the next human action stands out without shouting.
- **Christopher Alexander:** Build repairable wholes around strong structural centers rather than bolting on disconnected widgets.
- **Edward Tufte:** Maximize data-ink clarity with fixed-width tables, word-sized cues, and zero chartjunk.
- **John Carmack:** Respect frame pacing, cell budgets, and hardware physics. Never repaint unchanged rows or spin idle timers.
- **Tony Hoare and Edsger W. Dijkstra:** Enforce impossible states in types, separate orthogonal concerns, and keep abstraction layers shallow.
- **Richard Feynman and Claude Shannon:** Separate deterministic machine facts from stochastic model prose, and test every claim against a negative control.
- **Italo Calvino and Saul Bass:** Prefer lightness, economy of form, and unmistakable graphic marks over noisy ornament.

## Dalgona candy craft and surface restraint

Brand marks stay bounded to graphic slots and fixed palette tokens ([DESIGN.md](DESIGN.md)):

- **Static `>= 24px` 3-state Dalgona candy (`dalgona`):** Render pre-baked `0 FPS` static SVG and PNG assets strictly on `>= 24px` graphic slots (Web header and welcome screen, Native Gio header and welcome screen, and out-of-band `tea.Raw` Kitty graphic marks):
  - `intact`: resting and healthy active thread state.
  - `hairline-crack`: strain state when `contextPct >= 85` or `>= 3` consecutive failing verification turns occur. Heals back to `intact` on `/compact`, `/new`, or a passing verification turn.
  - `stamped-clean`: crisp rabbit-crescent separation on green verified turn completion.
- **Fixed brand palette:** Keep the [DESIGN.md](DESIGN.md) candy colors unchanged across all four themes (`Face #DA702C`, `Rim #9D4310`, `Highlight #FFFCF0` at `45%` opacity).
- **Zero ASCII clutter:** Never simulate cracks inside `1x1` ASCII terminal cells. Core `dal` retains its clean one-color moon-and-rabbit mark. Place at most one moon mark on a surface, and keep Gona silent in interface copy.
- **Words carry state:** Always pair every graphic state with explicit status words (`Ready`, `High context · 85%+`, `Stuck · 3 fails`, `Verified`).

## Humane model ensembles and quiet fallback

Raw provider model tables push implementation detail onto the user.

- **Dedicated `/preset`:** Expose three zero-config role ensembles (`Balanced`, `Deep`, `Light`) resolved against authenticated providers, plus custom `[presets.<name>]` entries mapping `Lead` (plus reasoning effort), `Smol`, `Advisor`, and optional fallback chains. Keep single-model `/model` separate for manual overrides.
- **Quiet pre-delta fallback:** When an account or API key hits rate limits, quota exhaustion, or subscription expiry before stream deltas start, rotate quietly across enrolled slots and fallback models with one `dim` status line naming the destination and reason. Never interrupt flow with modal popups or raw JSON error dumps.
- **Transparent `/usage`:** Pair exact journal USD spend with non-blocking `60s`-cached provider quota bars. Parse failures degrade cleanly to `unavailable` on that provider row.

## Fenced magic words and adaptive structural flow

- **Restrained keyword marks:** Keep bold underline `accent-text` marks in `internal/dal/keywords` and reject 4-hue rainbow text. Exclude fenced code blocks, inline backticks, HTML tags, `[Paste #N]` attachment chips, and `!/!!` shell lines from keyword matching. Reserve constant composer dock height so activating a keyword never jumps layout.
- **Adaptive inline diffs:** Show full verbatim unified diffs inline whenever `changedLines <= 24`, when an intra-function edit changes zero AST symbol, call, or import nodes (protecting subtle predicate or lock fixes), or when `HasGraph() == false`. Use single-file `PreBlob`/`PostBlob` AST structural headers (`<= 2` tree-sitter parses, `0` LLM calls) only on larger multi-symbol refactors, keeping full diffs one press away in `Ctrl+O` or `/flow`.
- **Zero-token algebraic memory:** Record touched paths, edited symbols, command exit codes, and `blobs/<sha256>` pointers in Go at `0` token cost on every turn. Replace aged heavy tool outputs with 3-line pointer stubs recoverable losslessly via `recall_block`, and invoke `smol` prose summarization only once live context crosses `80%`.

## Unified Starlark orchestration

Use one orchestration runtime and explicit recipes instead of sprawling multi-runtime persona frameworks.

- Run one `internal/dalgona/orchestrate` runtime shipping three standard Starlark recipes: `boost.star` (plan, cross-lens critique, disjoint build, independent verification), `teamwork.star` (coordinator plus typed territory workers), and `swarm.star` (shared postbox board with lease heartbeats and stagnation loop breakers).
- Expose the same three recipes in standalone `dal` through an in-process `task` and `eval` subset without crossing the `internal/dalgona` boundary.
- Keep live subagent progress inside one fixed-height bottom dock row coalesced at `150ms`, promoting `Waiting` states immediately with `0` idle redraws.
- Render detailed worker DAGs inside the interactive topology viewer (2D pan-zoom on Web and Native Gio, or width-fitted D2/SVG and Unicode lane tree below `80` columns and over plain SSH/`tmux`).

## Daltoki PR taste guardian rubric

`daltoki` applies this five-point rubric during issue scope gatekeeper triage, autonomous ready-for-review PR taste reviews (`<!-- daltoki:taste:<pr> -->`), and the `taste-verify` node inside three-node CAS fix graphs:

1. **Task and scope clarity:** Does the issue or PR solve a concrete user task within the product's charter ([SOUL.md](SOUL.md)), or does it add speculative knobs, duplicate layers, or off-charter bloat?
2. **Invariant compliance:** Does the diff uphold [INVARIANTS.md](INVARIANTS.md) (append-only journal, package boundaries, `cyclop <= 9`, `gocognit <= 14`, zero prose comments, zero compatibility shims, pin sync)?
3. **Interface physics:** Do UI edits preserve immutable terminal rows, fixed dock height, `0` idle FPS, paired status words, `>= 44x44px` coarse touch targets, and [DESIGN.md](DESIGN.md) token parity across TUI, Web, and Gio?
4. **Honest verification:** Do behavioral tests prove the fix against a real failure mode instead of pinning source text or mocking the system under test?
5. **Prose and error craft:** Are docs, labels, and errors written in direct plain English with zero slop words, zero em-dashes, zero exclamation marks, zero moon puns, and exact canonical terms (`thread`, `thread grant`, `thinking` vs `reasoning`, `interrupt`)?
