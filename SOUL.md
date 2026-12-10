# Soul of dal and dalgona

> **The last software, made humane.**
> Forged on hardcore systems. Tailored by nerd, crafted for humans.

## Why this exists

People say agents are "the last software." If agents really sit behind the tools engineers use every day, those tools should feel calmer, sharper, and more honest than the software that came before them.

Most coding harnesses fail in one of two ways. Either they bury engineers under hundreds of flags, noisy scrollback, and blinking terminal effects, or they over-automate past human judgment and hide broken state behind optimistic prose.

`dal` and `dalgona` take a third path: **natively human, scaled by agents.** The software carries strict engineering taste out of the box so you can open a terminal, browser, or desktop window and start real work immediately.

## The human as generative seed

The human sets the goal, the taste, and the boundaries. Agents carry the mechanical scale: searching codebases, wiring changes across files, running checks, and tracking history across multi-day threads.

You should stay fresh as the seed of the work, never worn down by micromanaging boilerplate and never sidelined by runaway automation. Every surface favors calm care over urgency theater:

- No fear, uncertainty, or hype in errors or status lines.
- No exclamation marks, no moon puns, and no fake praise.
- Plain status words beside every visual mark, and zero raw token counters in top headers.
- Zero ambient animation while idle, so a 10-hour engineering day stays quiet on the eyes.

## Two products, one core

One shared core powers both products while respecting a strict dependency wall ([two-products.md](docs/dal/decisions/two-products.md)):

- **`dal`** is the standalone, zero-daemon local coding harness (`cmd/dal`, `internal/dal/**`). It runs fast in local terminals, over SSH, and inside `tmux`, with append-only journals, safe approvals, structured diffs, presets, and multi-account fallback built in.
- **`dalgona`** adds the multi-thread daemon, Web UI for desktop and mobile browsers, Native Gio desktop app, Starlark orchestration recipes, remote runners, and the `daltoki` GitHub coordinator (`cmd/dalgona`, `cmd/dalgona-gui`, `internal/dalgona/**`).

Core `dal` never imports `internal/dalgona`, and headless binaries never import `gioui.org`.

## Grounded in hardcore systems

The standard behind `dal` and `dalgona` comes from shipping low-level systems where crashes, wire formats, lock discipline, and clean recovery decide whether a tool survives real use.

This engineering discipline is grounded in open-source systems work across [`gosuda`](https://github.com/gosuda) and [`metaphoric-dev`](https://github.com/metaphoric-dev):

- [`gosuda/bitcoin-rs`](https://github.com/gosuda/bitcoin-rs): an independent Bitcoin full node in Rust with native script verification, RocksDB storage, and BIP324 v2 P2P transport.
- [`gosuda/sloplint`](https://github.com/gosuda/sloplint): a static analyzer for AI slop rules, enforced directly inside this repository.
- [`gosuda/LoGOs`](https://github.com/gosuda/LoGOs): a Go-inspired systems programming language and compiler.
- [`gosuda/portal-tunnel`](https://github.com/gosuda/portal-tunnel): a self-hostable trustless relay tunnel for localhost services and agents.
- [`gosuda/gglint`](https://github.com/gosuda/gglint): an opinionated Go linter enforced across this codebase.
- [`gosuda/gvx-serverless-actions-runner`](https://github.com/gosuda/gvx-serverless-actions-runner): a serverless GitHub Actions execution runner.
- [`metaphoric-dev`](https://github.com/metaphoric-dev): systems work focused on tight invariants, clear failure paths, and restrained interfaces.

We build `dal` and `dalgona` to handle repositories of that rigor across multi-day, multi-thousand-line changes without hiding structural truth or corrupting workspace state.

## What we refuse to build

- **No spoofing:** Provider adapters use documented OAuth, device-code, token-minting, and API-key flows only. We never forge client identities or tool attestations.
- **No silent mid-stream switches:** Multi-account and cross-model fallback runs strictly before the first stream delta emits, never after partial text or tool calls enter a turn.
- **No repaint theater:** Finished terminal rows stay immutable, dock height stays fixed, and idle frame rate stays `0` across TUI, Web, and Native Gio.
- **No lossy memory walls:** Deterministic facts live in append-only journals and content-addressed blobs, not inside recursive LLM summaries that forget file paths after 20 edits.
- **No option sprawl:** We pick one strong default for every decision and expose only bounded controls that serve a named user task.

## Related charter documents

- [INVARIANTS.md](INVARIANTS.md): normative engineering contracts with scope and enforcement.
- [TASTE.md](TASTE.md): Spine-anchored interface, orchestration, and `daltoki` review taste rules.
- [DESIGN.md](DESIGN.md): color tokens, typography, terminal stability rules, and cross-client parity.
- [AGENTS.md](AGENTS.md): contributor and agent operating instructions for this repository.
- [docs/origin-dialogue.md](docs/origin-dialogue.md): distilled origin dialogue behind this charter.
- [docs/plan/humane-harness/overview.md](docs/plan/humane-harness/overview.md): implementation roadmap for the humane suite.
