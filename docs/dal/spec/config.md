# Configuration

The program MUST read `config.toml` and then `settings.toml` from its product home. Settings MUST override config values. Command flags MUST override both files. Defaults MUST apply when no layer sets a value.

`dal` uses `$DAL_HOME` or `~/.dal`. `dalgona` uses `$DALGONA_HOME` or `~/.dalgona`. The loader MUST expose the resolved home. The resolved home MUST be an absolute path. A relative home MUST resolve against the directory the process started in. The two homes MUST remain separate. Login guidance MUST name the running product's command so recovery updates the same home. On Windows the `dal` host start and the dalgona daemon start MUST reset the protected DACL on the product home. The same reset MUST apply to every file and directory inside the home. The same reset MUST NOT change a symlink or an irregular entry.

The loader MUST reject unknown keys. The error MUST report the file and its 1-based line. `dal` MUST reject `runner`, `remote`, `runners`, `remotes`, `mcp_servers`, `mcp_trusted_workspaces`, `discovery`, `herdr`, `web`, `edit_review`, `daltoki`, and `failure_reports` as dalgona-only settings. Presence MUST trigger this rejection, including an empty table or a false value. `tool_mode` and `[eval]` MUST load in both products.

If a layer cannot be read or fails validation, `Load` MUST return an error.

## Shell environment

`shell_env` defaults to `snapshot` in both products.
`inherit` disables login-shell capture and uses the current daemon environment.
After a successful `shell_env` write, the next local command MUST use the new mode without a restart, including commands in existing threads and `Host.Exec` calls.
Other values MUST fail with `<file>:<line>: shell_env must be one of snapshot, inherit`.

## MCP HTTP authentication

Each `[mcp_servers.<name>]` table MAY set these dalgona-only keys.

| Key | Default | Meaning |
|---|---|---|
| `bearer_token_env` | `""` | Environment variable that holds a bearer token |
| `oauth` | `false` | Enable resource-bound OAuth |
| `oauth_scopes` | `[]` | Requested scopes instead of resource metadata scopes |
| `oauth_client_id` | `""` | Registered client identifier instead of dynamic registration |
| `oauth_callback_port` | `54871` | Loopback callback port |

Authentication keys require an HTTP URL.
`bearer_token_env` and `oauth` exclude each other.
The environment variable name MUST use letters, digits, and underscores, without a leading digit.
OAuth server names MUST contain 1 to 32 lowercase letters, digits, underscores, or hyphens.
OAuth URLs MUST use HTTPS, except on loopback hosts.
The callback port MUST be between 1024 and 65535.
Validation errors MUST include the file, line, server table, and invalid key.

## Core defaults

The default approval mode is `auto`. The default `[sandbox]` table sets `mode = "workspace-write"`, `network = "allow"`, and `on_unavailable = "adaptive"`. The default tool mode is `eval-first` for both products. `tool_mode = "normal"` restores the full tool list. `tool_mode = "eval-only"` limits model-visible tools to `ask`, `yield`, and `eval`. The default runner is `local`. The default reasoning level is `default`.

`reasoning` MUST accept `default`, `auto`, `low`, `medium`, `high`, `xhigh`, and `max`.
`auto` requests [automatic reasoning effort](decide.md#automatic-reasoning-effort) and MUST NOT appear in a model's `efforts` capability.

The loader MUST reject `compaction_threshold` outside `[0, 1]`. Zero selects the default threshold.
The loader MUST reject negative `compaction_keep_tokens` values.

Dal and Dalgona accept two top-level stream timeouts as Go duration strings.
`stream_start_timeout` limits the wait for the first provider event and defaults to `"1m"`.
`stream_idle_timeout` limits inactivity on the provider stream and defaults to `"5m"`.
The loader accepts zero and negative durations but rejects malformed strings and values outside the signed 64-bit nanosecond range.
Providers can apply their own defaults or minimums.

## herdr settings

| Key | Type | Default | Product | Meaning |
|---|---|---|---|---|
| `herdr.subagent_panes` | Boolean | `false` | `dalgona` | Open a [herdr pane](herdr.md#subagent-panes) for each local subagent when herdr is active |

## Sandbox settings

The `[sandbox]` table configures local harness confinement in both products.

| Key | Values | Default | Meaning |
|---|---|---|---|
| `mode` | `read-only`, `workspace-write`, `off` | `workspace-write` | Local confinement mode |
| `writable_roots` | list of paths | `[]` | Extra writable directories for `workspace-write` |
| `network` | `allow`, `deny` | `allow` | Network access policy for confined commands |
| `on_unavailable` | `adaptive`, `ask`, `prompt-each`, `allow`, `fail` | `adaptive` | Policy when local confinement is unavailable |

Removed top-level keys `sandbox` and `sandbox_writable_roots` MUST fail closed with migration errors.
In `config.toml` or `settings.toml`, a top-level `sandbox` scalar MUST fail with `<file>:<line>: top-level key "sandbox" was removed; move it to [sandbox] mode`.
A top-level `sandbox_writable_roots` key MUST fail with `<file>:<line>: top-level key "sandbox_writable_roots" was removed; move it to [sandbox] writable_roots`.
Interactive setting keys use `sandbox.mode`, `sandbox.writable_roots`, `sandbox.network`, and `sandbox.on_unavailable`.
Writing legacy `sandbox` or `sandbox_writable_roots` via settings MUST fail with `top-level key "sandbox" was removed; use sandbox.mode` or `top-level key "sandbox_writable_roots" was removed; use sandbox.writable_roots`.

When no layer sets `edit_style`, every model MUST use the edit style `anchor`.

`[limits].max_subagent_starts` MUST be a positive integer.
Its default is 32 starts per root turn.
A zero or negative value MUST fail configuration loading with the file and line.

The approval mode MUST be the top-level scalar `approval`. Its allowed values are `auto`, `yolo`, and `ask`. The decider settings MUST use `[approval_decider]`:

```toml
approval = "auto"

[approval_decider]
decider = "decisions:openrouter/typesafe/jev-1.14"
threshold = 0.9
```

`approval_cfg` and `[approval]` are not valid configuration keys.

The decider MUST be `decisions:<vendor>/<model>` or `llm:<role or id>`. An empty value MUST restore automatic selection. A native selection MUST name a registered vendor and a nonempty model. Model names MAY contain slashes. The threshold MUST be in `(0, 1]`. Validation errors MUST name `[approval_decider] decider` or `[approval_decider] threshold`. For OpenRouter, users MUST replace `decisions:typesafe/jev-1.14` with `decisions:openrouter/typesafe/jev-1.14`. The former now selects the direct TypeSafe API.

The `[edit_review]` table MUST set the opt-in edit review, and it MUST be dalgona only. Its key `enabled` MUST be a boolean, and it defaults to `false`.

```toml
[edit_review]
enabled = true
feedback = ["lost_code", "placeholder", "incomplete"]
```

An absent `feedback` MUST select the built-in speaker set. An empty `feedback` MUST select no speaker. The `sound` question MUST NOT be a speaker.

## Daltoki coordinator settings

The `[daltoki]` table configures the Daltoki coordinator service. It MUST be dalgona-only. `dal` MUST reject it as a dalgona setting, including an empty table or a false value. The rejection error MUST read `<file>:<line>: daltoki is a dalgona setting`. Daltoki behavior is specified in the dalgona Daltoki topic.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Start the coordinator in the daemon |
| `app_id` | `0` | GitHub App numeric id |
| `private_key_file` | `""` | Path to the App RSA private key |
| `repositories` | `[]` | Allowlisted `owner/name` entries |
| `poll_interval_seconds` | `60` | Nonrelay poll interval in seconds |
| `webhook_secret_ref` | `""` | Secret-store reference for the relay webhook |
| `relay_url` | `""` | Relay base URL |
| `relay_token_ref` | `""` | Secret-store reference for the relay bearer token |
| `concurrency` | `2` | Maximum concurrent owned graphs |
| `jobs_per_day` | `20` | Admission cap per UTC day |
| `model` | `""` | Model used for triage and fix graphs |
| `profile` | `"hashline-light"` | Home profile for coordinator runs |
| `job_token_limit` | `100000` | Token reservation cap per job |
| `daily_token_limit` | `500000` | Token reservation cap per UTC day |
| `job_cost_limit_usd_micros` | `5000000` | Cost reservation cap per job |
| `daily_cost_limit_usd_micros` | `20000000` | Cost reservation cap per UTC day |

Enabled configuration requires a positive `app_id`, a nonempty `private_key_file`, a nonempty `model`, an existing home profile, and 1 to 100 allowlisted repositories. `poll_interval_seconds` MUST be 60 to 3600. `concurrency` MUST be 1 to 4. `jobs_per_day` MUST be 1 to 100. `job_token_limit` MUST be 1000 to 1000000. `daily_token_limit` MUST be at least the job cap and at most 10000000. Cost limits MUST be positive, and the daily limit MUST be at least the job limit.

Secret references MUST be exactly one recognized secret-store placeholder. Literal secrets MUST NOT appear in `webhook_secret_ref` or `relay_token_ref`. Relay keys are all-or-none: a partial relay table MUST fail loading.

The `[secrets]` table MUST load in both products. Its key `patterns` MUST be a list of RE2 patterns. Its key `builtin` MUST be a boolean, and it defaults to `true`. The masking contract is in [secrets.md](secrets.md).

```toml
[secrets]
patterns = ["token-[a-z0-9]{8,}"]
builtin = false
```

The table lists 18 interactive settings for `dalgona` and 15 for `dal`. Each product MUST use the keys listed for it.

| Key | Values | Default | Wire name | Products |
|---|---|---|---|---|
| `approval` | `auto`, `yolo`, `ask` | `auto` | `approval` | `dal`, `dalgona` |
| `sandbox.mode` | `read-only`, `workspace-write`, `off` | `workspace-write` | `sandbox.mode` | `dal`, `dalgona` |
| `sandbox.writable_roots` | list of paths | `[]` | `sandbox.writable_roots` | `dal`, `dalgona` |
| `sandbox.network` | `allow`, `deny` | `allow` | `sandbox.network` | `dal`, `dalgona` |
| `sandbox.on_unavailable` | `adaptive`, `ask`, `prompt-each`, `allow`, `fail` | `adaptive` | `sandbox.on_unavailable` | `dal`, `dalgona` |
| `tool_mode` | `normal`, `eval-first`, `eval-only` | `eval-first` | `tool_mode` | `dal`, `dalgona` |
| `edit_style` | `anchor`, `magic`, `hashline` | `anchor` | `edit_style` | `dal`, `dalgona` |
| `shell_env` | `snapshot`, `inherit` | `snapshot` | `shell_env` | `dal`, `dalgona` |
| `usage_reserve_pct` | `0`, `5`, `10`, `15`, `20`, `25`, `30`, `50` (`0` to `100` on write) | `10` | `usage_reserve_pct` | `dal`, `dalgona` |
| `verbosity` | `low`, `medium`, `high` | `medium` | `verbosity` | `dal`, `dalgona` |
| `theme` | `auto`, `auto-soft`, `night`, `soft-night`, `day`, `soft-day` | `auto` | `theme` | `dal`, `dalgona` |
| `icons` | `auto`, `unicode`, `nerd`, `ascii` | `auto` | `icons` | `dal`, `dalgona` |
| `status_hide` | `effort`, `approval`, `sandbox`, `folder`, `queue`, `cost`, `context`, `mark` | `[]` | `statusHide` | `dal`, `dalgona` |
| `edit_review.enabled` | `true`, `false` | `false` | `editReview` | `dalgona` |
| `memory.enabled` | `true`, `false` | `true` | `memory.enabled` | `dalgona` |
| `lsp.enabled` | `true`, `false` | `false` | `lsp.enabled` | `dalgona` |
| `notifications` | `true`, `false` | `true` | `notifications` | `dal`, `dalgona` |
| `reduce_motion` | `true`, `false` | `false` | `reduce_motion` | `dal`, `dalgona` |

The desktop MUST offer only the `usage_reserve_pct` options returned by `dalgona/settings/read`, in reply order.

Both products MUST accept `approval_decider.decider` in the [decision model grammar](decide.md).

Only `dalgona/decider/set` MAY write `approval_decider.decider` through the protocol. Generic writes MUST reject that key. The settings panel MUST NOT list it.

An empty model or decider selection MUST restore automatic selection. The next decision MUST use the saved settings without a restart.

The `auto` theme MUST follow the system and use `night` or `day`. The `auto-soft` theme MUST follow the system and use `soft-night` or `soft-day`. The `status_hide` key MUST NOT name `model`.

`Host.WriteSettings` MUST apply each interactive setting to the running host at once. A rejected edit MUST leave the running settings and `settings.toml` unchanged. A saved `approval` or `sandbox.mode` MUST NOT change a thread that is already running. Each thread keeps the values that its journal records. On the next settings read, the host MUST adopt externally changed writable settings using file validation rather than interactive picker choices.
Reloading MUST preserve file-only edit styles that the loader accepts. Deleted keys MUST fall back to `config.toml` or defaults, with startup flags taking precedence. Other configuration changes except `memory.max_bytes` MUST require a restart, including provider tables, declarative models and base URLs.

| Key | When the saved value takes effect |
|---|---|
| `approval` | New threads MUST inherit the saved approval default. Existing threads MUST retain their journaled policy. |
| `sandbox.mode` | New threads MUST inherit the saved sandbox mode. Existing threads MUST retain their journaled mode. |
| `sandbox.writable_roots` | The next sandbox policy compilation MUST include the current configured roots. |
| `sandbox.network` | The next sandbox policy compilation MUST use the current network mode. |
| `sandbox.on_unavailable` | The next sandbox availability check MUST use the current fallback policy. |
| `tool_mode` | The next tool selection MUST use the current visibility mode. |
| `edit_style` | Each turn MUST keep its resolved edit style across tool rounds. The next turn MUST resolve the current style, respecting explicit profiles and model rows. |
| `shell_env` | The next local command MUST use the current environment mode. |
| `usage_reserve_pct` | The next subagent routing decision MUST apply the current reserve without withholding that quota from interactive turns. |
| `verbosity` | Clients MUST apply the saved verbosity when processing settings. |
| `theme` | Clients MUST apply the saved theme when processing settings. |
| `icons` | Clients MUST apply the saved icon mode when processing settings. |
| `status_hide` | Clients MUST apply the saved status exclusions when processing settings. |
| `edit_review.enabled` | The next eligible edit or turn review MUST use the current review setting. |
| `memory.enabled` | New threads and subsequent project memory reads MUST honor the live memory setting. |
| `lsp.enabled` | The next daemon language server query MUST honor the current setting. |
| `notifications` | Clients MUST apply the saved notification preference when processing settings. |
| `reduce_motion` | Clients MUST preserve this setting on save. Only the terminal MUST apply it to motion. |
| `reasoning` | The next turn MUST use the current reasoning default (`model_reasoning_effort`) unless overridden. |

New threads MUST use the current `memory.enabled` value before reading project memory. Each disk read MUST take `memory.enabled` and `memory.max_bytes` from the same live settings snapshot.

Live setting writes MUST apply product restrictions before persistence. `dal` MUST reject dalgona-only roots and interactive settings, including `edit_review.enabled`, `memory.enabled`, and `lsp.enabled`. File loading in `dal` still accepts `[memory]` for compatibility.

When no layer sets `[approval_decider] threshold`, its value MUST be `0.9`.

The loader MUST validate approval, sandbox, reasoning, tool mode, durations, and runner options. Durations MUST use Go duration syntax. Invalid durations MUST fail loading. A sandbox0 runner MUST use a template and MUST NOT set an image.

The top-level `tls_ca_file` key names a PEM file of certificate authorities. Its default is the empty string. A relative path MUST resolve against the product home. Both products accept the key. `Load` MUST validate the file when the key is set. The file MUST exist, MUST be a regular file, MUST hold at most 1048576 bytes, and MUST hold a PEM certificate. The error MUST report the setting file, its 1-based line, and the resolved path. The message starts with `tls_ca_file` and the resolved path. It ends with `no such file`, `not a regular file`, `larger than 1048576 bytes`, or `holds no PEM certificate`.

A local `login` for an OAuth provider or with `--device-auth` MUST install `tls_ca_file` before its first request. The `models` command sends its request through the host. The host MUST install the setting when it loads its configuration. A `logout` and an API-key `login` send no request and do not read the setting.

A `[remotes.<name>]` table records a box daemon, legacy daemon relay, SSH machine, or paired device.
Its keys are `kind`, `service`, `image`, `template`, `url`, `box_id`, `token_file`, `ssh_destination`, `ssh_platform`, `ssh_install`, `machine_id`, and `public_key_pin`.
The `kind` value MUST be `box`, `daemon`, `ssh`, or `device`, with `box` as the default.
A `box` remote follows Mode B in [runners.md](../../dalgona/spec/runners.md#mode-b-the-daemon-in-a-box).
A `daemon` remote MUST set `url` and `token_file`.
It MUST NOT set `service`, `image`, `template`, or `box_id`.
A `box` remote MUST NOT set `token_file`.
Each key MUST merge across layers on its own.
A key present in a later layer MUST replace the earlier value, including an empty string.
An absent key MUST keep the earlier value.
Other keys inside the table MUST fail loading as unknown keys.

An `ssh` remote MUST set `ssh_destination`, `ssh_platform`, and `machine_id`.
The destination MUST be an OpenSSH host alias or `user@host`.
The platform MUST be `linux`, `darwin`, or `windows`.
The machine identity MUST contain exactly 64 lowercase hexadecimal characters.
An optional `ssh_install` MUST contain the SHA-256 digest that selects the installed artifact.
An empty `ssh_install` MUST select the trusted installed CLI on the remote path.
SSH remotes MUST NOT set box settings, relay settings, or a public-key pin.
Onboarding MUST establish the machine binding before it publishes this configuration.

A `device` remote MUST set `url`, `token_file`, `machine_id`, and `public_key_pin`.
The URL MUST be a canonical HTTPS origin without a path, user information, query, or fragment.
The machine identity and public-key pin MUST each contain exactly 64 lowercase hexadecimal characters.
Device remotes MUST NOT set box or SSH settings.
The device token file MUST contain a JSON-encoded bearer string.
The client MUST validate that file's ownership, type, permissions, size, and content at each dial.
A missing or invalid device token file MUST fail only that endpoint's connection.
It MUST NOT prevent local use or select the legacy daemon transport.

A daemon remote `url` MUST use `https` or `wss` and include a host.
It MUST NOT contain user information, a query, or a fragment.
The client MUST join `/rpc` to the configured URL path.
Both schemes use the same TLS-protected relay transport.

A relative `token_file` path MUST resolve against the product home.
The token file MUST be a regular file and MUST NOT be a symlink.
On non-Windows systems, the token file MUST NOT have group or other permission bits.
A daemon token file MUST contain at most 4096 bytes and a nonempty token after trimming whitespace.
`Load` MUST validate these file rules for a daemon remote.
Device token files MUST retain the same file safety and size limits at dial time.
The endpoint session MUST reread `token_file` at every dial.
Clients MUST use TLS 1.3 as the minimum version and trust the system pool plus `tls_ca_file` when set.
They MUST send the token in the `Authorization` header and MUST NOT expose it through a URL, log, or GUI restore state.

Reported errors MUST append these exact message bodies to the configuration file and line origin:

```text
remotes.<n>.kind must be one of box, daemon, ssh, device
remotes.<n>: a daemon remote takes only kind, url, and token_file
remotes.<n>.url must be an https:// or wss:// URL with a host and no user info, query, or fragment
remotes.<n>.token_file is required for a daemon remote
remotes.<n>.token_file applies only to kind = "daemon" or "device"
```

Reported `token_file` errors MUST use one of the following exact message bodies:

```text
remotes.<n>.token_file <path>: no such file
remotes.<n>.token_file <path>: not a regular file
remotes.<n>.token_file <path>: group or others have access; run chmod 600 <path>
remotes.<n>.token_file <path>: larger than 4096 bytes
remotes.<n>.token_file <path>: holds no token
```

## Declarative providers and model overrides

The loader MUST normalize provider IDs to lowercase before registering providers and their models.
Provider IDs in the same layer MUST be unique after normalization.

User-defined providers MAY use either `[providers.<id>]` tables or `[[providers]]` arrays of tables in a configuration file. Each `[[providers]]` entry MUST set a non-empty unique `id` and a valid `http` or `https` `base_url`. `wire` MAY be `chat-completions` (default), `openai-responses`, or `anthropic-messages`. `api_key_env` MAY name an environment variable matching `^[A-Za-z_][A-Za-z0-9_]*$`.

Built-in Tier-2 providers MUST use their environment keys and `*_BASE_URL` overrides for regional routing instead of duplicate provider entries.

| Provider | API key environment variables | Base URL override and default |
|---|---|---|
| `openrouter` | `OPENROUTER_API_KEY` | `OPENROUTER_BASE_URL` (`https://openrouter.ai/api/v1`) |
| `deepseek` | `DEEPSEEK_API_KEY` | `DEEPSEEK_BASE_URL` (`https://api.deepseek.com`) |
| `opencode-go` | `OPENCODE_API_KEY` | `OPENCODE_BASE_URL` (`https://opencode.ai/inference/go`) |
| `commandcode` | `COMMAND_CODE_API_KEY`, `COMMANDCODE_API_KEY` | `COMMAND_CODE_BASE_URL` (`https://api.commandcode.ai/provider`) |
| `minimax` | `MINIMAX_CODE_API_KEY`, `MINIMAX_API_KEY` | `MINIMAX_BASE_URL` (`https://api.minimax.io/anthropic`) |
| `zai` | `ZAI_API_KEY` | `ZAI_BASE_URL` (`https://api.z.ai/api/anthropic/v1`) |
| `qwen` | `ALIBABA_TOKEN_PLAN_API_KEY`, `BAILIAN_TOKEN_PLAN_API_KEY`, `DASHSCOPE_API_KEY` | `QWEN_BASE_URL` (inferred from key env when unset) |
| `kimi` | `KIMI_API_KEY` | `KIMI_BASE_URL` (`https://api.kimi.ai/coding/v1`) and `KIMI_OAUTH_HOST` (`https://auth.kimi.ai`) |
| `moonshot` | `MOONSHOT_API_KEY` | `MOONSHOT_BASE_URL` (`https://api.moonshot.ai/v1`) |

Nested `[providers.models.<model>]` or `[providers.<id>.models.<model>]` tables MAY override model capabilities and prices for `<id>/<model>`. Duplicate ids, unknown keys, invalid wires, invalid URLs, invalid environment variable names, and invalid model fields MUST fail with the file and 1-based line.

A `[models."<provider>/<model>"]` table sets values for one model. Its keys are `context_window`, `max_output`, `efforts`, `images`, `tool_choice`, `input_usd_per_mtok`, `output_usd_per_mtok`, `cache_read_usd_per_mtok`, and `cache_write_usd_per_mtok`. Each key MUST merge across layers on its own. An absent key MUST keep the earlier value. `context_window` and `max_output` MUST NOT be negative. Each entry in `efforts` MUST be `low`, `medium`, `high`, `xhigh`, or `max`.

The four price keys are TOML numbers in US dollars per million tokens. `Load` MUST round each price to a whole micro-USD per million tokens. A price MUST be between 0 and 10000. The error names the table and the key, as in `[models."<id>"] <key> must be between 0 and 10000`.

`input_usd_per_mtok` and `output_usd_per_mtok` MUST be set together. A cache key without both MUST fail with `[models."<id>"] input_usd_per_mtok and output_usd_per_mtok must be set together`. An absent cache key MUST price those tokens at the input rate. Each price error reports the file and its 1-based line.

Edit styles MUST be one of anchor, replace, hashline, hashline-light, hashline-enhanced, apply_patch, magic, simple, balanced, or strict. A scalar style MUST apply to every model. A style table MUST contain `default`. Model patterns MUST match the full model name without regard to case. `*` matches any run and `?` matches one character. The first row in TOML source order wins. The `magic` style takes no key of its own. Its apply model is the `[roles] smol` model, or the thread model when that role resolves to no other model.

A custom keyword name MUST match `^[a-z][a-z0-9_-]{1,31}$`. A custom keyword MUST set exactly one of `notice` or `text`. A notice path MUST be relative to the product home and MUST name an existing regular file. A built-in keyword override MAY set only selected fields, including `enabled = false`.

`WriteSettings` MUST update only `settings.toml`. It MUST apply all of its edits, or none. It MUST preserve `config.toml`. It MUST preserve the source order of existing `edit_style` rows. When `settings.toml` holds an `[edit_style]` table, a string edit for `edit_style` MUST update `default` and keep existing model rows. It MUST decode and validate the new document before replacing the file. Invalid keys and values MUST leave the prior file unchanged. It MUST write through a temporary file and rename it into place.

Workspace trust MUST persist as the top-level `mcp_trusted_workspaces` list of workspace paths in `settings.toml`. Only `WriteSettings` and `TrustWorkspace` write this key. An empty list means no workspace is trusted. Every entry MUST be a nonempty workspace path. `TrustWorkspace` MUST store the workspace it adds in canonical form (`filepath.Abs` plus `EvalSymlinks`, falling back to `Clean`). `dal` MUST reject the key as dalgona-only.

```toml
mcp_trusted_workspaces = ["/work/repo"]
```

## Presets, reserve, memory, and LSP

Both products MUST provide three built-in four-role presets named `Balanced`, `Deep`, and `Light`. Each preset maps the `default`, `slow`, `smol`, and `advisor` roles against authenticated providers. The top-level `preset` key selects the active preset name and MUST default to `""` when unset. The `--preset` flag MUST override the file value. An unknown preset name MUST fail configuration loading.

Custom presets MAY be defined under `[presets.<name>]` tables. Each preset name MUST start with a letter and use 1 to 32 letters, digits, underscores, or hyphens.

| Key | Default | Meaning |
|---|---|---|
| `default` | `""` | Primary model id in `provider/model` form |
| `slow` | `""` | Deep reasoning model id in `provider/model` form |
| `smol` | `""` | Fast utility model id in `provider/model` form |
| `advisor` | `""` | Advisor model id in `provider/model` form |
| `effort` | `""` | Default reasoning effort level |
| `fallbacks` | `[]` | Ordered fallback model ids in `provider/model` form |
| `roles` | `{}` | Optional per-role `default`, `slow`, `smol`, and `advisor` overrides |

Each per-role entry inside `roles` MAY set `model`, `effort`, and `fallbacks`. Model ids MUST use `provider/model` form. Preset and role effort values MUST be `auto`, `low`, `medium`, `high`, `xhigh`, or `max`.

For each preset role, the role name and `roles.<role>.model` set the same model. The higher layer MUST win regardless of form. Within one layer, `roles.<role>.model` MUST override the role name.

The top-level `[roles]` table MAY set global role overrides `smol`, `slow`, `advisor`, `smol_effort`, `slow_effort`, and `advisor_effort`. Role effort overrides MUST be empty or one of `default`, `auto`, `low`, `medium`, `high`, `xhigh`, or `max`.

The top-level `usage_reserve_pct` key sets the quota percentage reserved for interactive user turns over subagents. Its default MUST be `10`. Values outside `0` to `100` MUST fail configuration loading. A value of `0` disables the subagent reserve.

```toml
preset = "review"
usage_reserve_pct = 10

[presets.review]
default = "anthropic/claude-opus-5-5"
slow = "anthropic/claude-fable-5-1"
smol = "anthropic/claude-haiku-5-5"
effort = "high"
fallbacks = ["openai/gpt-6.1-sol"]
```

The `[memory]` table configures project memory loading in `dalgona`. `dal` does not load project memory.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `true` | Enable project memory loading |
| `max_bytes` | `65536` | Maximum memory size in bytes |

`[memory].max_bytes` MUST be a positive integer. Zero or negative values MUST fail configuration loading with the file and line. Disk reads clamp to the prompt injection ceiling so oversized files truncate cleanly.

Edit tools MUST refuse a call that would leave `.dalgona/MEMORY.md` larger than the effective memory read limit.
The refusal MUST leave the file unchanged and name both byte counts.
Edits in `dal` and with `memory.enabled = false` carry no limit.
The project memory block MUST appear whenever memory is enabled, even when the file is absent.

```toml
[memory]
enabled = true
max_bytes = 65536
```

The `[lsp]` table configures opt-in language server diagnostics.

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Enable read-only language server diagnostics |
| `servers` | `{}` | Map of language server definitions by name |

Each server name inside `servers` MUST use 1 to 32 lowercase letters, digits, underscores, or hyphens. Each server entry MUST set a nonempty `command` and MAY set `args`, `languages`, `root_markers`, and `env`.

```toml
[lsp]
enabled = false
servers = { gopls = { command = "gopls", args = ["serve"], languages = ["go"] } }
```

Command flags MUST accept `--preset`, `--gate`, and `--worktree`. The `export` subcommand MUST accept `--format markdown` (default) or `--format json` and one thread id. Local journal `export` MUST project the active path with the same replay semantics as `thread/read`, including tool calls, command outputs, file changes, and output spills.

Interactive preset and role changes MUST separate `global` and `thread` scopes. `global` updates persist to `settings.toml`. `thread` updates append `thread.preset_set` or `thread.role_set` to the thread journal. `Reset` clears a thread override and marks it `Inherited` from the active global preset.
