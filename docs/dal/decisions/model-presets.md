# Model presets

## Invariant

The program MUST NOT ship a default thread model. The user MUST select the thread model. A role preset MUST NOT grant access to a model that the provider does not offer.

`Presets` in `dal/model/presets.go` MUST be the single source for thread roles, built-in presets, decision smol fallbacks and `model/list`.
The selection record dated 2026-12-13 uses the following sources.
An id MUST change only when two independent references from the same month agree on a newer version for that provider and tier.
This review counts December 2026 files only. Dates below give the month and day in 2026.

| Provider | default selection hint | smol | slow |
| --- | --- | --- | --- |
| `openai` | `gpt-6.2-sol` C116 + R39 | `gpt-6-luna` A93 | `gpt-6.3-astra` C42 + R36 |
| `chatgpt` | `gpt-6.2-sol` C116 + R39 | `gpt-6-luna` A93 | `gpt-6.3-astra` C42 + R36 |
| `anthropic` | `claude-opus-5-5` A8 | `claude-haiku-5-5` C87 | `claude-fable-5-2` B546 + C61 |
| `google` | `gemini-3.8-flash` B507 | `gemini-3.5-flash-lite` B541 | `gemini-4-argon` A51 |
| `xai` | `grok-4.6` xai:4 12-04 | `grok-4.20-0309-non-reasoning` C99 | `grok-4.7` C113 |
| `muse-code` | `muse-spark-1.3` muse-code:4 11-10 | `muse-ember-1.0` muse-code:60 11-10 | `muse-wonder-1.0` muse-code:100 11-10 |
| `devin` | `swe-1-6` devin:4 12-09 | `swe-1-6` devin:22 12-09 | `swe-1-6` devin:22 12-09 |
| `cursor` | `claude-opus-5-5` cursor:299 12-11 | `claude-haiku-5-5` cursor:216 12-11 | `claude-fable-5-1` cursor:205 12-11 |
| `antigravity` | `gemini-3.8-flash` antigravity-cli:62 12-08 | `gemini-3.5-flash-lite` antigravity-cli 12-08 | `gemini-4-argon` antigravity-cli:41 12-08 |
| `copilot` | `gpt-6.1-sol` github-copilot:5 12-13 | `gpt-6-luna-1m` github-copilot:42 12-13 | `gpt-6-astra-1m` github-copilot:35 12-13 |
| `zai` | `glm-5.3` C115 | `glm-5.3-flash` B519 | `glm-5.4` B563 |
| `openrouter` | `anthropic/claude-opus-5-5` openrouter:8 12-07 | `anthropic/claude-haiku-5-5` openrouter:8 12-07 | `anthropic/claude-fable-5-1` openrouter:8 12-07 |
| `deepseek` | `deepseek-v4-pro` C135 | `deepseek-v4-flash` S13 | `deepseek-v4-pro` C135 |
| `opencode-go` | `kimi-k3.1-pro` A13 + R35 | `deepseek-v4-flash` opencode-go:103 12-09 | `kimi-k3.1-pro` C76 |
| `commandcode` | `claude-sonnet-5` commandcode:7 11-16 | `claude-haiku-5-5` commandcode:858 11-16 | `claude-fable-5-1` commandcode:228 11-16 |
| `minimax` | `MiniMax-M4` minimax:4 12-03 | `MiniMax-M3.1-Flash` M7 | `MiniMax-M4` minimax:13 12-03 |
| `qwen` | `qwen3.7-plus` alibaba-token-plan:4 12-06 | `qwen3.8-flash` alibaba-token-plan:46 12-06 | `qwen3.8-max` alibaba-token-plan:29 12-06 |
| `kimi` | `k3.1-pro` A13 + R35/R67 | `k3` kimi-code:77 12-08 | `k3.1-pro` kimi-code:85 12-08 |
| `moonshot` | `kimi-k3.1-pro` A13 + R35 | `kimi-k3` moonshot:50 12-08 | `kimi-k3.1-pro` C76 |
| Other providers | First offered id | First offered id | First offered id |

Numbers after source codes identify lines. Provider names identify `providers/<name>.kdl` under `oh-my-pi/packages/catalog/src/compat/rules/`.

| Code | Source file | Date |
| --- | --- | --- |
| A | `oh-my-openagent/packages/model-core/src/agent-model-requirements.ts` | 2026-12-11 |
| C | `oh-my-openagent/packages/model-core/src/category-model-requirements.ts` | 2026-12-12 |
| B | `oh-my-pi/packages/catalog/src/compat/rules/runtime/behavior.kdl` | 2026-12-11 |
| M | `oh-my-pi/packages/catalog/src/compat/rules/auth/minimax-code.kdl` | 2026-12-03 |
| R | `senpi/packages/coding-agent/src/core/extensions/builtin/recommended-models/index.ts` | 2026-12-12 |
| S | `senpi/packages/coding-agent/src/core/extensions/builtin/websearch/websearch/search-model.ts` | 2026-11-29 |

Seven cells remain unchanged without confirmation: Google default and smol, Antigravity smol, Cursor slow and all three OpenRouter cells.
Their citations identify checks, not evidence of availability.
Kimi, Moonshot and OpenCode Go share their default and slow models. No two December references agree on a replacement for Kimi smol.

Provider catalogs supply capabilities. `presetCapabilities` supplies fallback data for OpenAI, ChatGPT, Anthropic and Google.
Under the same oh-my-pi root, `classes/openai.kdl:52-53,74-75` (2026-12-12) gives GPT efforts and configuration updates.
`providers/openai-codex.kdl:202` (2026-12-12) gives Astra efforts. The catalog resolves conflicting context limits.
`providers/anthropic.kdl:80` (2026-12-11) gives Fable 5.2 a million tokens. `dal/model/anthropic/effort.go:18-19` permits per-message effort.

An explicit `[roles]` value MUST override the preset. An unavailable role preset MUST fall back to the thread model and log `roles.<name> preset <id> is not offered; using <model>`. The `advisor` role MUST resolve through its explicit role, the explicit `slow` role, the provider slow preset, and then the thread model. Advisor effort MUST be `medium`, clamped according to [providers.md](../spec/providers.md#capabilities-and-roles).

## Scope

This decision applies to model selection and role resolution, not provider entitlement. [providers.md](../spec/providers.md) and [advisor.md](../spec/advisor.md) define runtime behavior. The `default` column is a model-picker hint, not a configured thread model.

`model/list` MUST report the preset roles that name each model, in the order `default`, `smol`, and `slow`. This report exposes the preset table on the wire. It MUST NOT grant access to a model that the provider does not offer.

## Selection evidence

The approved selection record dated 2026-11-08 cites the native model guides for [OpenAI](https://developers.openai.com/api/docs/guides/latest-model.md), [Anthropic](https://platform.claude.com/docs/en/models/overview.md), and [Google](https://ai.google.dev/gemini-api/docs/models). It selects Sol over Astra for the same recorded Terminal-Bench score at a lower price. It selects Opus over Fable for the default role. These are the recorded design inputs, not new measurements from this repository.

| Recorded comparison | Selection evidence |
| --- | --- |
| [Terminal-Bench 4.0](https://snorkel.ai/leaderboard/terminal-bench/), page dated 2026-10-27 | Opus 5.5 with Claude Code at max effort: 64.8 +/- 3.1. Sonnet 5.5: 61.8 +/- 2.9. Astra with Codex: 58.2 +/- 2.8. Sol with Codex: 58.2 +/- 3.1. |
| [SWE-bench Pro public](https://labs.scale.com/leaderboard/swe_bench_pro) | Muse Spark 1.1: 61.50 +/- 3.10. GPT-5.4 at xHigh: 59.10 +/- 3.56. The record notes no run date and a table that predates GPT-6. |
| [SWE-bench Verified](https://openai.com/index/why-we-no-longer-evaluate-swe-bench-verified/) | The record excludes this benchmark after OpenAI stopped reporting it on 2026-02-23 because of contamination. |
| [OpenRouter programming usage](https://openrouter.ai/collections/programming/), data through 2026-11-07 | DeepSeek V4.1 Flash: 26.4%. GLM 5.3 Flash: 6.3%. Step 5 Preview: 6.1%. These figures measure traffic, not quality. |

The record cross-checks native names against [OpenRouter's catalog](https://openrouter.ai/api/v1/models). OpenRouter identifiers MUST NOT replace native identifiers on a provider wire. Subscription availability MUST still follow the provider's offered list. The record cites [ChatGPT model documentation](https://learn.chatgpt.com/docs/models/) and [Claude Code model aliases](https://code.claude.com/docs/en/model-config/), not an endpoint allowlist.

## Enforcement

`TestResolveRole` in `dal/model/model_test.go` checks fallback. `TestChildThreadFallsBackToNearestLowerDeclaredEffort` and `TestTopLevelTurnRefusesUndeclaredMediumEffort` in `internal/dal/agent/request_effort_test.go` check effort handling. `TestCapabilitiesCoverEveryPresetModel` in `dal/model/model_test.go` checks the four providers with fallback capabilities. `TestPresetReadersAgreeWithProviderTable` in `internal/dal/rpcserver/model_list_test.go` checks all four readers against each provider row. `TestRoleResolutionUsesPresetsAndFallsBack` in `internal/dal/agent/misc_test.go` checks host role resolution. `TestRolesConfig_Configured` in `internal/dal/config/advisor_test.go` checks advisor role inheritance. `just test` runs these tests. None of these tests proves that a live account offers a preset.
