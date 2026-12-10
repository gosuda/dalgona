# dalgona

<img src="assets/brand/dalgona.svg" width="80" align="right" alt="The dalgona mark: a caramel candy stamped with a crescent moon and a rabbit.">

[![CI](https://github.com/gosuda/dalgona/actions/workflows/ci.yml/badge.svg)](https://github.com/gosuda/dalgona/actions/workflows/ci.yml)
[![Built with Depot](https://depot.dev/badges/built-with-depot.svg)](https://depot.dev)

**The last software, made humane.**
Forged on hardcore systems. Tailored by nerd, crafted for humans.

`dal` is a standalone local coding CLI and terminal interface that runs inside your process with no daemon. `dalgona` builds on the same core and adds a per-user daemon, a desktop and mobile Web UI, a native Gio desktop client, Starlark orchestration workflows, remote runners, MCP tools, an Agent Client Protocol endpoint, and the `daltoki` GitHub coordinator. Both products keep separate homes and thread journals, so you can start with `dal` and move to `dalgona` when you want multi-client or remote execution.

Built on the systems engineering discipline behind [`gosuda`](https://github.com/gosuda) ([`bitcoin-rs`](https://github.com/gosuda/bitcoin-rs), [`sloplint`](https://github.com/gosuda/sloplint), [`LoGOs`](https://github.com/gosuda/LoGOs), [`portal-tunnel`](https://github.com/gosuda/portal-tunnel), [`gglint`](https://github.com/gosuda/gglint), and [`gvx-serverless-actions-runner`](https://github.com/gosuda/gvx-serverless-actions-runner)) and [`metaphoric-dev`](https://github.com/metaphoric-dev). Project home: [dalgona.si](https://dalgona.si).

## Install

Install these prerequisites before building from source:

- Go toolchain `1.27.5` (`go 1.27.4` with `toolchain go1.27.5` in [go.mod](go.mod))
- `just` to run repository tasks in [justfile](justfile)
- For the Web UI: Node.js `26.15.0` (Node 26 LTS in [ci.yml](.github/workflows/ci.yml)) and `pnpm` `12.28.0` ([web/package.json](web/package.json))

Clone the repository and build both terminal binaries into `bin/`:

```sh
git clone https://github.com/gosuda/dalgona.git
cd dalgona
just build
```

To install `dal` and `dalgona` directly into your Go binary directory (`$GOBIN` or `$(go env GOPATH)/bin`):

```sh
go install github.com/gosuda/dalgona/cmd/dal@latest github.com/gosuda/dalgona/cmd/dalgona@latest
```

To include the embedded Web UI assets in `dalgona`, build the web bundle first and rebuild the binaries:

```sh
just web
just build
```

Without built web assets, `dalgona web` serves a message stating that the Web UI is not built.

To build the native Gio desktop client (`bin/dalgona-gui`), run:

```sh
just desktop-build
```

## Quick start

Build the binaries, sign in to a provider, and start a terminal session in your project directory:

```sh
just build
bin/dal --version
bin/dal login
bin/dal login anthropic
bin/dal --preset Balanced
```

Inside the terminal interface, type a task and press Enter. You can also run a single non-interactive turn from the shell:

```sh
bin/dal -p "Explain this repository"
```

To use the daemon-backed suite instead, sign in and launch `dalgona`:

```sh
bin/dalgona login
bin/dalgona --preset Balanced
```

`dalgona` starts its per-user daemon automatically. Sign in separately for `dal` and `dalgona`, because each product keeps its own home (`~/.dal` and `~/.dalgona`).

## Features

- **Subscription OAuth and pre-delta two-tier fallback:** Six primary subscription OAuth flows (`anthropic`, `chatgpt`, `muse-code`, `xai`, `zai`, and `devin`, alongside `antigravity`, `copilot`, and `cursor`) plus API-key providers. Lock-safe multi-slot rotation (`internal/dal/auth/pool`) and cross-model fallback (`internal/dal/model/fallback`) run strictly before the first stream delta emits.
- **Role presets and transparent usage:** Built-in three-role ensembles (`Balanced`, `Deep`, `Light`) and custom `[presets.<name>]` definitions via `/preset`, paired with journal spend and cached provider quota bars via `/usage`.
- **Adaptive AST diffs and structural flow:** Single-file tree-sitter diff headers (`internal/dal/syntax`) on large multi-symbol edits, verbatim unified diffs on edits of 24 lines or fewer and on intra-function logic changes, and cross-file caller impact via `/flow`.
- **Append-only journal and zero-token block ledger:** Crash-safe JSONL thread journals with repairable Pebble mirrors, deterministic turn metadata recorded at zero token cost, and lossless blob recovery through `recall_block`.
- **Unified Starlark orchestration:** One runtime (`internal/dalgona/orchestrate`) shipping built-in `boost`, `teamwork`, and `swarm` recipes with compile-time disjoint `writes` checks, isolated git worktrees, and atomic `git apply --3way` merges.
- **TUI, Web, and native Gio parity:** Shared protocol across terminal, desktop and mobile browsers, and native Gio (`cmd/dalgona-gui`) with immutable finished rows, fixed bottom dock height, zero idle redraws, and the static three-state Dalgona candy mark.
- **Humane recovery and support tools:** Zero-journal tool-free `/btw` side questions, explicit `ClassExec`-guarded `/undo-files` file restoration separate from journal-only `/rewind` and `/tree`, and secret-masked `/bug` diagnostic bundles.
- **`daltoki` PR Taste Guardian:** Issue scope gatekeeper against [SOUL.md](SOUL.md), [INVARIANTS.md](INVARIANTS.md), and [TASTE.md](TASTE.md). Auto-posts one idempotent `<!-- daltoki:taste:<pr> -->` PR review summary with 1s per-host write spacing and immediate HTTP 429/403 halt latching. Runs three-node `plan -> fix -> taste-verify` fix graphs with a `.github/workflows` denylist and `expectedRevision` head-SHA compare-and-swap before push.

## Usage

### Run local coding sessions with `dal`

Start `dal` inside any workspace, select a preset, run in an isolated git worktree, or enforce a post-turn verification gate:

```sh
bin/dal --preset Deep
bin/dal --worktree --gate "just test"
bin/dal --resume <thread-id>
bin/dal -c
bin/dal export --format markdown <thread-id>
```

Press Esc twice to interrupt a running turn. Use `/resume` to open an earlier thread and `/new` to start a fresh one. See [docs/dal/spec/tui.md](docs/dal/spec/tui.md) for all terminal keys.

### Run the daemon, Web UI, ACP, and Starlark workflows with `dalgona`

Run the per-user daemon directly or register it at login:

```sh
bin/dalgona daemon
bin/dalgona service install
bin/dalgona service uninstall
```

Serve the built Web UI and open the printed URL:

```sh
bin/dalgona web
```

Configure the web listener, token, and TLS files in `[web]` inside `~/.dalgona/config.toml`. See [docs/dalgona/spec/web.md](docs/dalgona/spec/web.md).

Run durable Starlark workflows or attach an ACP-compatible editor:

```sh
bin/dalgona run workflow.star --arg target=main
bin/dalgona acp
```

Check local configuration, sandbox status, MCP servers, and optional online provider checks:

```sh
bin/dalgona doctor
bin/dalgona doctor --online
```

### Run the native Gio desktop client

After building the backend and GUI binaries, launch the desktop client:

```sh
just build
just desktop-build
bin/dalgona-gui
```

`dalgona-gui` launches the `dalgona` binary beside it by default. Set `DALGONA_GUI_BACKEND` to point to another binary path. See [docs/dalgona/spec/native.md](docs/dalgona/spec/native.md) and [docs/dalgona/spec/native-platform.md](docs/dalgona/spec/native-platform.md) for platform status.

### Run remote thread boxes and cloud daemons

Run tools inside a remote runner box while keeping orchestration local, then pull changes back with three-way merge checks:

```sh
bin/dalgona pull <thread-id>
bin/dalgona runner gc
bin/dalgona runner gc --yes
```

Or move the entire daemon into a configured remote box:

```sh
bin/dalgona cloud up <name>
bin/dalgona --remote <name>
bin/dalgona cloud pull <name>
bin/dalgona cloud down <name>
```

Pass `--copy-auth` to `cloud up` only when you intentionally want to copy local `auth.json` credentials into the remote box. The local harness sandbox limits accidental writes and is not a hostile-code security boundary. Use a container, microVM, or remote runner box when you need outer isolation ([docs/dal/spec/sandbox.md](docs/dal/spec/sandbox.md)).

## Commands and options

### Shared client commands and flags

Prefix these commands and flags with `dal` or `dalgona`:

| Command or flag | Purpose |
| --- | --- |
| No arguments | Open the terminal interface (requires a TTY on stdout, or use `-p`). |
| `login [provider] [--api-key key] [--device-auth]` | List providers or sign in to one (`--device-auth` is for `chatgpt`). |
| `logout <provider>` | Remove stored credentials for one provider. |
| `models` | List offered models for configured providers. |
| `export [--format markdown\|json] <thread-id>` | Export a recorded thread as Markdown (default) or JSON. |
| `-p <prompt>` | Run one headless turn and exit. |
| `--json` | With `-p`, emit one JSON line per completed item and one result line. |
| `--resume <thread-id>` | Resume a recorded thread by id. |
| `-c` | Continue the latest thread (cannot be combined with `--resume`). |
| `-m <model-id>` | Select a single model for a new thread. |
| `--preset <name>` | Select a built-in (`Balanced`, `Deep`, `Light`) or custom preset. |
| `--gate <command>` | Run a post-turn verification command. |
| `--worktree` | Start the thread in an isolated git worktree under `.outline/worktree/`. |
| `--approval auto\|ask\|yolo` | Set the approval mode. |
| `--sandbox workspace-write\|off` | Set the local harness sandbox mode. |
| `-C <dir>` | Change the working directory before starting. |
| `--help`, `--version` | Print usage help or build version. |

`dal failures [id]` lists or formats local failure records. `dalgona` also accepts `--remote <name>` and `--local` to pick a daemon endpoint.

### Dalgona subcommands

| Command | Purpose |
| --- | --- |
| `dalgona daemon` | Run the per-user daemon. |
| `dalgona restart` | Restart the running daemon. |
| `dalgona service install\|uninstall` | Manage login-time daemon startup. |
| `dalgona web` | Serve the built Web UI. |
| `dalgona run <file.star> [--arg k=v ...]` | Execute a durable Starlark workflow. |
| `dalgona acp` | Serve Agent Client Protocol over stdio. |
| `dalgona pull <thread-id>` | Apply remote thread box changes locally via `git apply --3way`. |
| `dalgona runner gc [--yes]` | List or delete unused runner boxes. |
| `dalgona cloud up\|pull\|down <name>` | Manage a whole-daemon remote box (`--copy-auth`, `--yes`). |
| `dalgona exec-server [--listen addr] [--root dir] [--data dir]` | Serve process and file operations inside a box. |
| `dalgona bridge` | Bridge stdio to the local daemon. |
| `dalgona mcp login <name>` | Sign in to an OAuth MCP server. |
| `dalgona failures reporting on\|off\|login` | Manage consented failure reporting. |
| `dalgona onboard ssh <name> <host> [--artifact path]` | Register an SSH machine remote. |
| `dalgona pair issue\|join\|list\|revoke` | Pair or revoke remote devices (`--trust-account`). |
| `dalgona doctor [--online]` | Print `ok`, `warn`, or `fail` rows for setup checks. |

### Interactive slash commands

| Command | Purpose |
| --- | --- |
| `/preset` | Switch built-in (`Balanced`, `Deep`, `Light`) or custom role presets. |
| `/model [id]` | Choose or override a single model and reasoning effort. |
| `/usage` | Inspect journal USD spend and cached provider quota bars. |
| `/login [provider]` | Sign in to a provider. |
| `/resume [id]`, `/new` | Open an earlier thread or start a new one. |
| `/compact`, `/fork`, `/tree`, `/revert` | Compact context, fork, switch journal branches, or rewind journal pointers. |
| `/undo-files` | Restore verified `PreBlob` snapshots when zero mutating shell commands ran in the span. |
| `/btw` | Ask a zero-journal, tool-free side question without mutating prompt cache prefixes. |
| `/flow` | Inspect cross-file AST symbol and caller impact. |
| `/advisor [status\|reset]`, `/review` | Inspect advisor state or review diffs and commits. |
| `/mail [on\|off]` | Check postbox mail status or toggle run-on-mail. |
| `/bug` | Build a secret-masked diagnostic bundle for bug reports. |
| `/settings`, `/help` | Inspect or update interactive settings and keybindings. |

## Configuration

Each product loads `<home>/config.toml` first and `<home>/settings.toml` second. Interactive UI writes update `settings.toml` only and keep hand-edited `config.toml` intact. Command flags override both files, and unknown keys fail loading with file and line numbers.

| Product | Override variable | Default home |
| --- | --- | --- |
| `dal` | `DAL_HOME` | `~/.dal` |
| `dalgona` | `DALGONA_HOME` | `~/.dalgona` |

Example `~/.dal/config.toml` or `~/.dalgona/config.toml`:

```toml
preset = "review"
usage_reserve_pct = 10
approval = "auto"
sandbox = "workspace-write"

[presets.review]
default = "anthropic/claude-opus-5-5"
slow = "anthropic/claude-fable-5-1"
smol = "anthropic/claude-haiku-5-5"
effort = "high"
fallbacks = ["openai/gpt-6.1-sol"]

[memory]
enabled = true
max_bytes = 65536

[lsp]
enabled = false
servers = { gopls = { command = "gopls", args = ["serve"], languages = ["go"] } }

[[providers]]
id = "local"
wire = "chat-completions"
base_url = "http://127.0.0.1:8080/v1"
api_key_env = "LOCAL_API_KEY"
```

Dalgona-only tables such as `[daltoki]`, `[runners.<name>]`, `[remotes.<name>]`, `[mcp_servers.<name>]`, `[web]`, and `[edit_review]` load only in `~/.dalgona/config.toml`. `dal` rejects them on load. Read [docs/dal/spec/config.md](docs/dal/spec/config.md) for every configuration key and validation bound, and [docs/dalgona/spec/daltoki.md](docs/dalgona/spec/daltoki.md) for `daltoki` coordinator settings.

## Development

Install Go `1.27.5`, `just`, `uv` (for Python 3.15 style and hashline model checks), Node.js `26.15.0`, and `pnpm` `12.28.0`. Run the verification suites from the repository root:

```sh
just web
just build
just verify
just web-check
just desktop-check-static
just live-tui-e2e
```

Core charter, design, and specification documents:

- [docs/README.md](docs/README.md): full specification and decision index
- [SOUL.md](SOUL.md): product charter and explicit refusals
- [INVARIANTS.md](INVARIANTS.md): mandatory engineering invariants and enforcement gates
- [TASTE.md](TASTE.md): interface, orchestration, and `daltoki` review rubric
- [DESIGN.md](DESIGN.md): palettes, typography, spacing tokens, and surface physics

### Contributing

Read [CONTRIBUTE.md](CONTRIBUTE.md) before changing code, [REVIEW.md](REVIEW.md) before reviewing changes, and [AGENTS.md](AGENTS.md) for repository agent rules. Run `just verify` before every commit.

## License

`dal` and `dalgona` are distributed under the **Sustainable Use License, Version 1.0** in [LICENSE.md](LICENSE.md). This is a source-available, fair-code license that allows internal business, non-commercial, and personal use under its stated limitations. Read [LICENSE.md](LICENSE.md) before distributing modified or unmodified copies.

Third-party components keep their original licenses. See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and the GNU Unifont 18.0.01 (SIL Open Font License, Version 1.1) section in [LICENSE.md](LICENSE.md).
