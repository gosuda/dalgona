# Origin dialogue for the humane dal and dalgona suite

This record distills the `2026-12-10` design dialogue that defined the humane philosophy, interface physics priorities, two-tier provider fallback, first-principles cuts, and `daltoki` taste guardian for `dal` and `dalgona`. Brief original Korean phrases appear in parentheses only where the original wording shaped a concrete product requirement.

## 1. Pre-tailored taste over config fatigue

The design started from one tension: coding agents already copy strong features from each other, yet most harnesses dump raw knobs, noisy prompts, and rough TUI chrome onto the user.

- **Core ask:** Wire the full `dal` and `dalgona` suite with strong pre-tailored Spine taste out of the box so users do not hunt through nits and verbose configs, while still keeping bounded configuration available when needed.
- **Human role:** Keep the human as a fresh generative seed for the work, neither exhausted by micromanaging every line nor pushed aside by runaway automation.
- **Positioning:** `"Natively human, scaled by agents."`
- **Public craft:** Put these principles directly into [README.md](../README.md), root charter documents ([SOUL.md](../SOUL.md), [INVARIANTS.md](../INVARIANTS.md), [TASTE.md](../TASTE.md)), and agent instructions ([AGENTS.md](../AGENTS.md)).

## 2. Hardcore systems grounding and hero voice

When choosing the public voice, the dialogue rejected soft wellness clichés and generic AI marketing in favor of calm craft backed by real systems engineering.

- **Hero catch:** `"The last software, made humane."` (reclaiming "Agents are the last software" with restraint).
- **Sub-catch:** `"Forged on hardcore systems. Tailored by nerd, crafted for humans."`
- **Real-world proof:** Ground the claim in concrete systems repositories built by [`gosuda`](https://github.com/gosuda) (`bitcoin-rs`, `sloplint`, `LoGOs`, `portal-tunnel`, `gglint`, `gvx-serverless-actions-runner`) and [`metaphoric-dev`](https://github.com/metaphoric-dev) ("이거 괜찮아보이면 metaphoric-dev 계정이랑 gosuda org에서 하고있는 내용 예시로 넣자").

## 3. Exciting TUI without slop or visual clutter

The user asked to make the terminal feel alive and rewarding during multi-day, multi-thousand-line coding runs while rejecting decorative clutter:

- **TUI goal:** `"Let's make our TUI excites, not boring. But not slop, or overly verbose."`
- **Interface physics across all three surfaces:** Scroll behavior, diagrams, TUI elements and anti-repaint design in both normal and fullscreen modes, smooth interaction flows in Native Gio, and clean PC plus mobile usability on Web ("UI는 스크롤부터 다이어그램, TUI에서 엘리먼트나 GUI에서 버튼, TUI 애니메이션이나 리페인트 방지 설계(풀스크린 모드에서도 일반 모드에서도), GUI에선 매끄러운 동선 설계. 웹에선 PC와 모바일 둘다 편리한 사용성. 등등이 아주 중요해. 모든 동선이 매끄럽고 보기 좋아야해.").
- **Craft constraint:** Keep `0 FPS` idle rendering, immutable finished transcript rows, fixed bottom dock height, and static `>= 24px` 3-state Dalgona candy marks (`intact`, `hairline-crack`, `stamped-clean`) paired with plain status words rather than ASCII cell cracks or 60 FPS terminal shaders.

## 4. Feature parity filtered through Spine taste

Rather than blindly porting external ecosystems or shipping an empty shell, the user requested deliberate parity gated by Spine taste:

- **Parity rule:** Cover the real workflows engineers expect from reference harnesses, shaped to `dal` and `dalgona`'s own architecture and invariants ("남들이 지원하는건 우리도 해야해, 하지만 우리 식으로").
- **Humane `/preset` ensembles:** Model presets are essential, yet raw technical model matrices feel unfriendly ("Model Preset은 꼭 필요해 보여. ... 근데 얘내들껀 humane하지가 않아. 우리 식으로 만들어봐 모델 프리셋도."). Separate three-role `/preset` ensembles (`Balanced`, `Deep`, `Light`, plus custom TOML) cleanly from raw `/model` overrides.
- **Uninterrupted multi-account fallback:** When an account's subscription expires or hits its usage limit and multiple accounts or API keys are enrolled, fall back automatically instead of halting cold ("그리고 계정에서 구독이 갱신이 안됐거나 사용량이 만료된 경우는 일단 fallback을 시도해. 그냥 멈추지 말고. (다계정 또는 다 API키가 등록되었을때)"). Enforce strict two-tier fallback (same-model provider slots and alternate hosts first, then assigned cross-model chain) strictly before the first stream delta emits, with zero spoofing.

## 5. Settled first-principles architecture decisions

Following technical research ([research/technical-tui-codebase-flow-and-agent-block-compaction-2026-12-10.md](../research/technical-tui-codebase-flow-and-agent-block-compaction-2026-12-10.md)) and a 116-candidate multi-agent ideation audit ([ideation/exciting-tui-codebase-flow-and-agent-block-architecture.md](ideation/exciting-tui-codebase-flow-and-agent-block-architecture.md)), the dialogue locked six simplifying cuts into the implementation plan ([plan/humane-harness/overview.md](plan/humane-harness/overview.md)):

1. **Single-file AST diff with verbatim small-edit fallback:** Parse `PreBlob` and `PostBlob` only for `> 24`-line multi-symbol edits in graph-capable languages; keep `<= 24`-line edits and zero-symbol-delta intra-function fixes verbatim inline so subtle logic bugs never hide behind collapsed headers.
2. **Zero-token Go algebraic block ledger:** Track touched files, symbols, command exits, and `blobs/<sha256>` handles deterministically at `0` token cost per turn, use 3-line stubs plus lossless `recall_block`, and call `smol` prose summarization only at `80%` context.
3. **One orchestration runtime plus three Starlark recipes:** Replace fragmented orchestration layers with `internal/dalgona/orchestrate` running `boost.star`, `teamwork.star`, and `swarm.star`, mirrored as an in-process subset for standalone `dal`.
4. **Fenced `accent-text` keywords:** Keep single-role `accent-text` underlines in `internal/dal/keywords`, reject 4-hue rainbow prose, and mask `[Paste #N]` attachment chips plus `!/!!` shell prefixes.
5. **Safe history commands:** Keep `/btw` zero-journal, keep `/rewind` and `/tree` journal-only beside explicit `ClassExec`-guarded `/undo-files`, and ship a 2-tier `/bug` diagnostic flow.
6. **Bounded `daltoki` PR Taste Guardian:** Add Issue Scope Gatekeeper triage, autonomous idempotent Ready-for-Review PR taste comments (`<!-- daltoki:taste:<pr> -->`, `>= 1s` host spacing, HTTP `429`/`403` latch), and a 3-node CAS Fix Graph (`plan -> fix -> taste-verify`) requiring operator `expectedRevision` SHA-256 approval before any branch push.

## Related documents

- [SOUL.md](../SOUL.md)
- [INVARIANTS.md](../INVARIANTS.md)
- [TASTE.md](../TASTE.md)
- [DESIGN.md](../DESIGN.md)
- [Humane suite overview plan](plan/humane-harness/overview.md)
