# Provider auth, two-tier fallback, presets, and usage plan

## Inspected repository facts

Anchor: Richard Feynman, David Parnas

- [auth.go](../../../internal/dal/auth/auth.go) lines 31 to 170 store one `Credential` entry per provider in `auth.json` protected by `LockHome` (`auth.lock`), lacking multi-slot rotation or `adoptExternalChanges` polling before credential use.
- [providers.md](../../dal/spec/providers.md) lines 52, 97, and 182 to 194 classify `429` quota codes (`insufficient_quota`, `credit_balance_exhausted`, `usage_limit_reached`, and organization spend limits) and `402`, `401`, and `403` responses as terminal errors without sibling slot or model fallback.
- [oauth.md](../../dal/spec/oauth.md) currently specifies `chatgpt`, `anthropic`, `antigravity`, `devin`, `cursor`, and `copilot`, leaving `muse-code`, `xai`, `zai`, and declarative `[[providers]]` endpoints unimplemented.
- Reference donor implementations verified during research hold exact flow contracts:
  - `anthropic` PKCE in [oauth.md](../../dal/spec/oauth.md) lines 18 to 48 and paste helpers in `.references/senpi/packages/ai/src/oauth.ts`.
  - `muse-code` RFC 8628 device flow in `.references/oh-my-pi/packages/catalog/src/compat/rules/auth/muse-code.kdl`, `.references/oh-my-pi/packages/ai/src/registry/oauth/muse-code.ts`, and `.references/oh-my-pi/packages/catalog/src/compat/rules/providers/muse-code.kdl`.
  - `xai` RFC 8628 device flow in `.references/oh-my-pi/packages/catalog/src/compat/rules/auth/xai-oauth.kdl` and `.references/oh-my-pi/packages/ai/src/registry/oauth/xai-oauth.ts`.
  - `zai` OAuth code exchange and key minting in `.references/oh-my-pi/packages/catalog/src/compat/rules/auth/zai-coding-plan.kdl`, `.references/oh-my-pi/packages/ai/src/registry/oauth/zai.ts`, and `.references/oh-my-pi/packages/catalog/src/compat/rules/providers/zai.kdl`.
  - `devin` identity and seat-status quota RPC in `.references/oh-my-pi/packages/ai/src/registry/oauth/devin.ts`, `.references/senpi/packages/ai/src/devin-provider.ts`, and `.references/oh-my-pi/packages/ai/src/usage/devin.ts`.
  - Credential rotation (`a/b/c` resolver, `CredentialPool`), role presets, and cross-model fallback chains in `.references/oh-my-pi/packages/ai/src/auth-retry.ts`, `.references/oh-my-pi/packages/ai/src/auth/pool.ts`, `.references/oh-my-pi/packages/coding-agent/src/session/retry-fallback-chains.ts`, and `.references/oh-my-pi/packages/coding-agent/src/config/model-presets.ts`.

## Proposed six subscription providers and custom endpoints

Anchor: David Parnas, Tony Hoare, John Carmack

All six subscription adapters MUST use documented OAuth, device-code, token-minting, or API-key flows only, with zero client-identity spoofing and zero tool-attestation spoofing:

1. **`anthropic`:** PKCE authorization code flow (paste normalization accepting redirect URL, `code#state`, query string, or bare code), plus `ANTHROPIC_API_KEY` multi-key support.
2. **`chatgpt` / `openai`:** Codex PKCE plus `--device-auth` code flow (`chatgpt-account-id` JWT payload metadata extraction), plus `OPENAI_API_KEY` and `OPENROUTER_API_KEY`.
3. **`muse-code`:** RFC 8628 device authorization using public client ID `1031625952748946` against `https://auth.meta.com/oidc/device/{authorization,token}/` (`x-api-version: 1.0.0`), exchanging the token via `POST https://api.meta.ai/muse-code/key` with `{onboard: true}` during interactive login, reusing the minted subscription key without re-minting on refresh, talking `openai-responses` to `https://api.meta.ai/v1` (omitting `tool_choice` and keeping `apply-patch` as a function tool rather than `custom`), plus `META_API_KEY`.
4. **`xai`:** RFC 8628 device authorization using public client ID `b1a00492-073a-47ea-816f-4c329264a828` on `https://auth.x.ai` (OIDC discovery verified strictly on `*.x.ai`, billing usage on `cli-chat-proxy.grok.com/v1/billing`), scopes `openid profile email offline_access grok-cli:access api:access`, plus `XAI_OAUTH_TOKEN` and `XAI_API_KEY`.
5. **`zai`:** Authorization-code flow using `client_P8X5CMWmlaRO9gyO-KSqtg` (`https://chat.z.ai/api/oauth/authorize` -> `https://zcode.z.ai/api/v1/oauth/token`, `zcode://zai-auth/callback` capture with manual paste fallback and `ZAI_OAUTH_REDIRECT_URI` override), `https://api.z.ai/api/auth/z/login` biz-token exchange minting or reusing a key named `"dalgona"` (`${apiKey}.${secretKey}`), GLM `5.2`/`5.3`/`5.4` Anthropic and coding routes, plus `ZAI_API_KEY`.
6. **`devin`:** Connect plus PKCE (`GetUserJwt` plus `GetCliModelConfigs` plus `SeatManagementService/GetUserStatus`), keeping `GetChatMessage` frame codecs and `"dalgona"` non-spoofed metadata unless explicit documented config overrides apply, plus `DEVIN_API_KEY`.
7. **Declarative `[[providers]]`:** User-defined endpoints selecting `wire = "openai-responses" | "chat-completions" | "anthropic-messages"`, `base_url`, `api_key_env`, and model capability and price overrides under [config.md](../../dal/spec/config.md).

## Deep module 1: `internal/dal/auth/pool` and `internal/dal/model/fallback` (`oh-my-pi` two-tier fallback)

Anchor: Tony Hoare, David Parnas, John Carmack

When multiple accounts or API keys are enrolled across one or more providers, fallback MUST obey the exact two-tier order selected (`A1`: provider-side first on the same model, then assigned cross-provider model fallback):

```text
Preflight request
   |
   +--> Tier 1 (Same model, provider-side first)
   |      1a. Wire-native server handoff (Anthropic content_block type="fallback"; drop pre-handoff declined tool_use)
   |      1b. auth.lock -> adoptExternalChanges -> sticky slot (a)
   |            - Pre-delta 401 / revoked 403 -> force refresh same grant once (b)
   |            - Pre-delta 429/529, 402/quota, or subscription_expired/plan_expired/billing_not_active/invalid_grant -> cooldown or mark slot expired + rotate next enrolled OAuth or API-key slot (c)
   |      1c. Same canonical model ID on alternate enrolled hosting provider / `provider/*` wildcard
   |
   +--> Tier 2 (Assigned multi-model / multi-provider chain)
          - Active `/preset` role fallback list (`lead`, `smol`, `advisor`) or `[retry.fallback_chains]`
          - Re-clamp thinking effort to target model ceiling
          - Project prior journal messages cleanly onto target wire (preserve raw signed blocks in journal, omit or summarize foreign signatures, biject tool call IDs to `[a-zA-Z0-9_-]{1,64}`)
          - Honor `fallback_revert = "cooldown-expiry"` (default) or `"never"`; reserve `usage_reserve_pct = 10` for interactive lead over subagents and `daltoki`
          - NEVER switch after any stream delta emits (Terminal if post-delta)
```

### Hard invariants for credential and model fallback

- Multi-slot storage: Extend `auth.json` backward-compatibly so each provider holds an ordered array of named OAuth account slots and API-key slots (`email`, `accountId`, `orgId`, `source`), loading legacy single-object entries cleanly during read without breaking older tools.
- Lock discipline: Acquire `auth.lock` (`LockHome`), run `reloadAuthIfChanged` (`adoptExternalChanges`) before reading slots, refresh expired OAuth tokens under lock, recheck freshness before refreshing so concurrent `dalgona` workers never double-burn a single-use refresh token, and write atomically (`0600`).
- One attempt per slot per turn: Each registered account and API key slot tries at most once per turn on pre-delta failures. If every enrolled Tier 1 and Tier 2 candidate fails, stop cleanly with a per-slot status summary naming which slots are rate-limited, quota-exhausted, or expired.
- Visible quiet cue: Every fallback hop prints one `dim` status line naming the destination slot or model and reason without modal blocking or alarm text.

## Dedicated `/preset` ensembles and `/usage` ledger plus 24 quota adapters

Anchor: Dieter Rams, Edward Tufte, Herbert Simon

- **`/preset` and `--preset <name>`:** Separate the three-role ensemble picker (`Lead` model plus reasoning effort, `Smol` fast utility model, `Advisor` reviewer model, plus optional role fallback list) cleanly from single-model `/model`. Ship three zero-config built-in presets (`Balanced`, `Deep`, `Light`) resolved against authenticated providers, plus `[presets.<name>]` in [config.md](../../dal/spec/config.md). Keep parity across TUI (`/preset` dock panel), Web, and Native Gio.
- **`/usage` command and panel:** Combine exact journal token, cache read and write, subagent, advisor, and `daltoki` USD spend calculations with on-demand non-blocking `60s`-cached quota fetchers covering the 24 providers in `.references/oh-my-pi/packages/ai/src/usage/`. Quota parse errors degrade to `"unavailable"` on that provider row and never block chat turns.

## Mandatory Wave 1 interactive live 6-subscription verification gate

Anchor: Richard Feynman, John Carmack

Offline `SIGHUP=SIG_DFL just verify` and mock-server adversarial tests MUST pass before requesting live user logins. Once offline verification is green, pause Wave 2 and interactively guide the user through live login and 6-point QC across all six subscriptions:

1. `Anthropic OAuth` (interactive PKCE plus `sk-ant-...` or pasted redirect flow).
2. `OpenAI OAuth` (Codex PKCE or `--device-auth` flow).
3. `Muse Code` (Meta device-code authorization plus `/muse-code/key` mint).
4. `Grok` (`xAI` `auth.x.ai` device-code plus `cli-chat-proxy.grok.com/v1/billing`).
5. `ZAI` (`chat.z.ai` code exchange plus `"dalgona"` key mint plus GLM 5.x routing).
6. `Devin` (Connect PKCE plus `GetCliModelConfigs` plus `GetUserStatus`).

For each provider, observe and record: (1) persisted slot metadata (`0600`, no raw secrets in logs), (2) streaming text deltas, (3) tool call execution round-trip, (4) reasoning effort clamp, (5) live `/usage` quota window output, and (6) simulated or real multi-slot and preset Tier 1 and Tier 2 fallback before stream start.

## Spec and boundary updates (same commit)

Anchor: Tony Hoare, David Parnas

- Update [providers.md](../../dal/spec/providers.md), [oauth.md](../../dal/spec/oauth.md), [config.md](../../dal/spec/config.md), and [THIRD_PARTY_NOTICES.md](../../../THIRD_PARTY_NOTICES.md) for `muse-code`, `xai`, `zai`, multi-slot pools, two-tier fallback, `/preset`, and `/usage`.
- Add a boundary decision in [docs/README.md](../../README.md#decisions) and [.golangci.yml](../../../.golangci.yml) if `internal/dal/auth/pool` or `internal/dal/model/fallback` adds cross-package imports (strictly zero `internal/dalgona` imports inside `internal/dal`).
