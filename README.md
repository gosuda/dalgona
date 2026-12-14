# dalgona

<img src="assets/brand/dalgona.svg" width="80" align="right" alt="The dalgona mark: a caramel candy stamped with a crescent moon and a rabbit.">

**The last software, made humane.**
Forged on hardcore systems. Tailored by nerd, crafted for humans.

[![CI](https://github.com/gosuda/dalgona/actions/workflows/ci.yml/badge.svg)](https://github.com/gosuda/dalgona/actions/workflows/ci.yml) [![Built with Depot](https://depot.dev/badges/built-with-depot.svg)](https://depot.dev)

`dal` and `dalgona` give you a coding harness that keeps thread history append-only, terminal scrollback stable, and model fallback safe before any token streams. `dal` runs in-process without a daemon for local terminal, SSH, and `tmux` work. `dalgona` adds a per-user daemon, a desktop and mobile Web UI, a native Gio desktop client, Starlark orchestration workflows, remote runners, MCP tools, an Agent Client Protocol endpoint, and the `daltoki` GitHub coordinator. Both products keep separate homes and thread journals, so you can start with `dal` and adopt `dalgona` when you need multi-client or remote threads.

Built on the systems engineering discipline behind [`gosuda`](https://github.com/gosuda) ([`bitcoin-rs`](https://github.com/gosuda/bitcoin-rs), [`sloplint`](https://github.com/gosuda/sloplint), [`LoGOs`](https://github.com/gosuda/LoGOs), [`portal-tunnel`](https://github.com/gosuda/portal-tunnel), [`gglint`](https://github.com/gosuda/gglint), and [`gvx-serverless-actions-runner`](https://github.com/gosuda/gvx-serverless-actions-runner)) and [`metaphoric-dev`](https://github.com/metaphoric-dev). Project home: [dalgona.si](https://dalgona.si).

- **Two binaries:** `dal` runs standalone in your process under `~/.dal`; `dalgona` runs the daemon, Web UI, Gio desktop client, remote boxes, and `daltoki` under `~/.dalgona` while isolating core `dal` packages from UI dependencies.
- **Pre-delta fallback:** Supports 19 built-in model providers (`anthropic`, `antigravity`, `chatgpt`, `commandcode`, `copilot`, `cursor`, `deepseek`, `devin`, `google`, `kimi`, `minimax`, `moonshot`, `muse-code`, `openai`, `opencode-go`, `openrouter`, `qwen`, `xai`, `zai`), custom `[[providers]]`, and 5 runner services (`docker`, `sprites`, `modal`, `sandbox0`, `cloudflare`), rotating accounts or models only before the first stream delta emits.
- **Zero idle frames:** Locks committed terminal rows, holds fixed bottom dock height per panel, enforces `44x44px` coarse touch targets, and pairs 24px static 3-state candy marks with plain status words across TUI, Web, and Gio.
- **Append-only journal:** Records crash-safe JSONL journals with Pebble mirrors, keeps full diffs available in Ctrl+O review even when the terminal shortens the preview, runs zero LLM compaction below 80% occupancy before one `smol` pass at 80%, and restores SHA-256 snapshots via `recall_block`.
- **Unified orchestration:** Compiles built-in `boost`, `teamwork`, and `swarm` Starlark workflows in one shared engine with compile-time disjoint `writes` checks, isolated git worktrees, and atomic `git apply --3way` merges.

```sh
just build
bin/dal --version
# dal v0.0.0-20261211043212-19f738725ed9
bin/dal login | head -n 3
# anthropic
# antigravity
# baseten
just live-check-dal
# live-up-dal: env /tmp/dg-dal/env
# live-check-dal: ok
```

Contents:

- [Install](#install)
- [Quick start](#quick-start)
- [Features](#features)
- [Usage](#usage)
- [Commands and options](#commands-and-options)
- [Configuration](#configuration)
- [Development](#development)
- [License](#license)

## Install

Install these prerequisites before building from source:

- Go toolchain `1.27.5` (`go 1.27.4` with `toolchain go1.27.5` in [go.mod](go.mod))
- `just` to run repository tasks in [justfile](justfile)
- For the Web UI: Node.js `26.15.0` ([ci.yml](.github/workflows/ci.yml)) and `pnpm` `12.29.0` ([web/package.json](web/package.json))

Clone the repository and build both terminal binaries into `bin/`:

```sh
git clone https://github.com/gosuda/dalgona.git
cd dalgona
just build
```

Install `dal` and `dalgona` from the checked-out repository into your Go binary directory (`$GOBIN` or `$(go env GOPATH)/bin`):

```sh
go install ./cmd/dal ./cmd/dalgona
```

Build the embedded Web UI assets before building Go binaries when you want `dalgona web` enabled:

```sh
just web
just build
```

Without built web assets, `dalgona web` prints a notice that the Web UI is not built.

Build the native Gio desktop client (`bin/dalgona-gui`) with:

```sh
just desktop-build
```

## Quick start

Build both binaries, list available providers, and run the end-to-end smoke check against the bundled stub backend:

```sh
just build
bin/dal --version
bin/dal login
just live-check-dal
```

To use a live provider, sign in with `bin/dal login <provider>` or `bin/dalgona login <provider>`, verify your setup with `bin/dalgona doctor`, and launch `bin/dal --preset Balanced` or `bin/dalgona --preset Balanced` in any workspace. Because each product keeps its own home (`~/.dal` and `~/.dalgona`), sign in for each binary you plan to run. See [Usage](#usage) for provider sign-in, daemon startup, and remote boxes.

## Features

- Sign in with 11 OAuth providers (`antigravity`, `anthropic`, `chatgpt`, `copilot`, `cursor`, `devin`, `kimi`, `muse-code`, `openrouter`, `xai`, `zai`) or use API keys. The 19 chat providers and the decision model vendors overlap. For decision models, use `/login` to sign in to `typesafe`, `subq`, `liquid`, `baseten`, `nace`, `perplexity`, `inception`, `cloudflare-workers-ai`, `google`, `openai`, or `openrouter`. Add multi-slot credentials with `--add`, and rotate slots or cross-model fallback chains before the first stream delta emits.
- Switch between built-in `Balanced`, `Deep`, and `Light` 4-role presets (`default`, `slow`, `smol`, `advisor`) or custom `[presets.<name>]` ensembles with `/preset`, and inspect live quota bars, balance, or local-only status with `/usage`.
- Review compact AST summaries on multi-symbol refactors or inspect cross-file callers with `/flow`. At medium verbosity, the terminal shows up to 24 diff lines per file, plus one more if that would be the only line hidden. Press Ctrl+O for the full diff.
- Keep thread history in append-only JSONL journals with repairable Pebble mirrors, avoid background LLM compaction below 80% context occupancy, and restore original file snapshots with `recall_block`.
- Run `boost`, `teamwork`, and `swarm` Starlark workflows in isolated git worktrees with compile-time disjoint `writes` checks, live `/agents` topology views, and atomic `git apply --3way` merges.
- Work across TUI, desktop and mobile Web UI, and native Gio (`cmd/dalgona-gui`) with immutable committed rows, fixed dock height, zero idle redraws, and 24px static three-state candy marks paired with plain status words.
- Ask zero-journal, tool-free side questions with `/btw`, restore verified file snapshots with `ClassExec`-guarded `/undo-files` separate from journal-only `/revert` and `/tree`, and collect secret-masked diagnostic bundles with `/bug`.
- Triage issues and review pull requests with `daltoki` against [SOUL.md](SOUL.md), [INVARIANTS.md](INVARIANTS.md), and [TASTE.md](TASTE.md) using idempotent `<!-- daltoki:taste:<pr> -->` comments, 1s per-host spacing, HTTP 429/403 latching, and compare-and-swap head SHA checks.

## Usage

### Run local coding threads with `dal`

Sign in once, then open an interactive terminal thread or run a single headless turn inside any workspace:

```sh
bin/dal login anthropic
bin/dal --preset Deep
bin/dal -p "Explain this repository"
bin/dal --worktree --gate "just test"
bin/dal --resume <thread-id>
bin/dal -c
bin/dal export --format markdown <thread-id>
```

Press Esc twice to interrupt an active turn. Use `/resume` to open an earlier thread and `/new` to start a new thread. Read [docs/dal/spec/tui.md](docs/dal/spec/tui.md) for all terminal keybindings.

Type `/` or `@` and part of a name to see ranked matches. Check the highlighted row before pressing Tab. Type `/clear` and `/exit` in full to run them.

Type `@m:` to see active preset roles first, then available models. Press Tab or Enter to insert a role such as `@smol` or a model such as `@provider/model`. Add `:effort` if needed, for example `@provider/model:auto`. Ask explicitly to delegate work to that model. A mention alone neither starts a task nor switches your thread model. A matching workspace path wins.

At the default verbosity, the terminal shows a short preview of tool output and a line count for reasoning. Press Ctrl+O for full output and diffs. Press Esc, q, or Ctrl+O to return.

Run either terminal client in a herdr pane to report its status and resume command automatically. Headless runs do not report. Only `dalgona` can open subagent panes. See [herdr integration](docs/dal/spec/herdr.md).

### Run the daemon, Web UI, ACP, and Starlark workflows with `dalgona`

Sign in and start a multi-client thread with `--preset Balanced` (`dalgona` starts its per-user daemon automatically), or manage the background daemon directly:

```sh
bin/dalgona login
bin/dalgona --preset Balanced
bin/dalgona daemon
bin/dalgona service install
bin/dalgona service uninstall
```

Serve the built Web UI and open the printed URL:

```sh
bin/dalgona web
```

Configure the web listener, token, and TLS files under `[web]` inside `~/.dalgona/config.toml` ([docs/dalgona/spec/web.md](docs/dalgona/spec/web.md)).

Run Starlark workflows, attach an Agent Client Protocol editor, or diagnose your environment:

```sh
bin/dalgona run workflow.star --arg target=main
bin/dalgona acp
bin/dalgona doctor --online
```

### Run the native Gio desktop client

After building the backend and desktop binaries, launch the Gio app:

```sh
just build
just desktop-build
bin/dalgona-gui
```

`dalgona-gui` starts the `dalgona` binary beside it by default. Set `DALGONA_GUI_BACKEND` to point to a custom binary path. See [docs/dalgona/spec/native.md](docs/dalgona/spec/native.md) and [docs/dalgona/spec/native-platform.md](docs/dalgona/spec/native-platform.md) for desktop details.

### Run remote thread boxes and cloud daemons

Run tools inside a remote runner box while keeping orchestration local, then pull verified patches back with three-way merges:

```sh
bin/dalgona pull <thread-id>
bin/dalgona runner gc
bin/dalgona runner gc --yes
```

Or run the daemon itself inside a configured cloud box:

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
| No arguments | Open the terminal interface (requires a TTY on stdout, or pass `-p`). |
| `login [provider] [--api-key key\|-] [--add] [--device-auth]` | List providers or sign in (`-` reads key from stdin or prompt; `--add` adds a slot; `--device-auth` is for `chatgpt`). |
| `logout <provider> [--slot N]` | Remove stored credentials for one provider or one slot index. |
| `models` | List offered models for configured providers. |
| `run <boost\|teamwork\|swarm\|file.star> [prompt] [--arg k=v ...]` | Execute a built-in recipe (`boost`, `teamwork`, `swarm`) or `.star` file. |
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
| `--sandbox read-only\|workspace-write\|off` | Set the local harness sandbox mode. |
| `-C <dir>` | Change the working directory before starting. |
| `--help`, `--version` | Print usage help or build version. |

Run `dal failures` to list local failure records or `dal failures <id>` to write one report to a file. `dalgona` also accepts `--remote <name>` and `--local` to pick a daemon endpoint.

### Dalgona subcommands

| Command | Purpose |
| --- | --- |
| `dalgona daemon` | Run the per-user daemon. |
| `dalgona restart` | Restart the running daemon. |
| `dalgona service install\|uninstall` | Manage login-time daemon startup. |
| `dalgona web` | Serve the built Web UI. |
| `dalgona run <boost\|teamwork\|swarm\|file.star> [prompt] [--arg k=v ...]` | Execute a built-in recipe or durable Starlark workflow. |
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
| `/preset [name]` | Switch built-in (`Balanced`, `Deep`, `Light`) or custom 4-role presets and thread overrides. Open `/preset` and choose Decider to select and check a decision model, sign in to a missing provider, or return to Automatic. The decider is separate from the four chat roles. |
| `/model [id]` | Choose a model and reasoning effort. Where offered, `auto` lets the decider pick an effort the model supports. Set `reasoning = "auto"` at the top of `config.toml` for this default. `approval = "auto"` controls tool approval separately. |
| `/usage [refresh]` | Inspect provider quota bars, balance, or local-only status. |
| `/login [provider]` | Open grouped sign-in (`Signed in`, `Providers`, `Runners`) or sign in to a provider. For OpenAI decisions use an OpenAI API key, not ChatGPT sign-in. For Workers AI enter `<32 lowercase hex account digits>:<API token>`, not a Cloudflare runner credential. |
| `/resume [id]`, `/new` | Search or open an earlier thread, or start a new one. |
| `/clear` | Confirm while the thread is idle to reset model context. Keep the same thread and its history. Use `/new` for a separate thread. |
| `/exit` | Exit the terminal, disconnect this Web client, or close this desktop window. Other clients stay connected. You can exit during a turn. |
| `/rename <title>` | Name the active TUI thread. |
| `/run <target> [prompt]` | Run a built-in recipe (`boost`, `teamwork`, `swarm`) or `.star` workflow. |
| `/compact`, `/fork`, `/tree`, `/revert` | Compact context, fork, switch journal branches, or rewind journal pointers. |
| `/undo-files` | Restore verified `PreBlob` snapshots when zero mutating shell commands ran in the span. |
| `/btw [question]` | Ask a zero-journal, tool-free side question without mutating prompt cache prefixes. |
| `/flow [symbol\|path]` | Inspect cross-file AST symbol and one-hop caller impact. |
| `/agents` | Show subagent workers and open the live topology view. |
| `/handoff [goal]` | Hand off this thread to a new linked thread. |
| `/copy [code\|cmd]` | Copy an answer, code block, or command. |
| `/advisor [status\|reset]`, `/review` | Control the advisor or review uncommitted changes, a branch, or a commit. |
| `/mail [on\|off]`, `/machines [action]` | Check postbox mail status, toggle run-on-mail, or manage TUI machine connections. |
| `/mcp`, `/keywords` | Inspect or reconnect MCP servers, or inspect active magic keywords. |
| `/bug [note]` | Create a secret-masked diagnostic bundle and optional issue. |
| `/sandbox [mode]` | Inspect effective sandbox state or switch the active thread between `read-only`, `workspace-write`, and `off`. |
| `/settings`, `/help` | Inspect settings or view keyboard shortcuts. |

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

[sandbox]
mode = "workspace-write"
network = "allow"
on_unavailable = "adaptive"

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

Breaking change: native decision models in `[approval_decider] decider` use `decisions:<vendor>/<model>`. If you used `decisions:typesafe/jev-1.14` for OpenRouter, change it to `decisions:openrouter/typesafe/jev-1.14`. `decisions:typesafe/<model>` now goes directly to the TypeSafe API. To use TypeSafe, sign in there and choose `decisions:typesafe/jev-latest`. Clear the setting to restore automatic selection.

Dalgona-only tables such as `[daltoki]`, `[runners.<name>]`, `[remotes.<name>]`, `[mcp_servers.<name>]`, `[web]`, and `[edit_review]` load only in `~/.dalgona/config.toml`. `dal` rejects them on load. Read [docs/dal/spec/config.md](docs/dal/spec/config.md) for every configuration key and validation bound, and [docs/dalgona/spec/daltoki.md](docs/dalgona/spec/daltoki.md) for `daltoki` coordinator settings.

## Development

Install Go `1.27.5`, `just`, `uv` (for Python 3.15 style and hashline model checks), Node.js `26.15.0`, and `pnpm` `12.29.0`. Run the verification suites from the repository root:

```sh
just web
just build
just verify
just web-check
just desktop-check-static
just live-tui-e2e
```

For a browser check, start `just live-up-dalgona`, run `just live-browser-dalgona` with Chrome or Chromium installed, then stop the stack with `just live-down-dalgona`.

### Contributing

Read [CONTRIBUTE.md](CONTRIBUTE.md) before changing code, [REVIEW.md](REVIEW.md) before reviewing changes, and [AGENTS.md](AGENTS.md) for repository agent rules. Report security issues privately under [SECURITY.md](SECURITY.md).

Run `just hook-install` once after cloning. The pre-commit hook runs `just verify-hook` against the staged tree. Stage any edits to the hook files and `justfile` before committing. Run `just verify` before every commit, keep changes single-concern using the repository commit rules, and open pull requests targeting `main`.

## License

`dal` and `dalgona` are distributed under the Sustainable Use License, Version 1.0 in [LICENSE.md](LICENSE.md). This is a source-available, fair-code license that permits internal business, non-commercial, and personal use under its stated limitations. Read [LICENSE.md](LICENSE.md) before distributing modified or unmodified copies.

Third-party components keep their original licenses. See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and the GNU Unifont 18.0.01 (SIL Open Font License, Version 1.1) section in [LICENSE.md](LICENSE.md).
