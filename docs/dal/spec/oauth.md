# OAuth flows

The `chatgpt` entry MUST take its client values from Codex `codex-rs/login/src/server.rs`. The `anthropic` entry MUST take its client values from pi `packages/ai/src/auth/oauth/anthropic.ts`. The `antigravity` entry MUST take its values from oh-my-pi `packages/catalog/src/compat/rules/auth/google-antigravity.kdl`. The `devin` entry MUST take its values from oh-my-pi `packages/catalog/src/compat/rules/auth/devin.kdl`. The `cursor` entry MUST take its values from oh-my-pi `packages/ai/src/registry/oauth/cursor.ts`. The `muse-code`, `xai`, `zai`, `openrouter`, and `kimi` entries MUST take their values from oh-my-pi `muse-code.kdl`, `xai-oauth.kdl`, `zai-coding-plan.kdl`, `openrouter.ts`, and `kimi.ts`. The `copilot` entry MUST take its client values from jcode `crates/jcode-base/src/auth/copilot.rs`.

The OAuth package (`internal/dal/auth/oauth`) MUST expose provider-neutral authorization flows. It MUST NOT import `internal/dal/auth`. `ProviderByID` MUST return entries for ChatGPT, Claude, Google Antigravity, Devin, Cursor, Copilot, Muse Code, xAI Grok, Z.AI, OpenRouter, and Kimi Code. Each entry MUST use the client identifiers, scopes, endpoints, and parameter names of its named donor.

The built-in chat roster MUST contain 19 providers. Those providers are `antigravity`, `anthropic`, `chatgpt`, `commandcode`, `copilot`, `cursor`, `deepseek`, `devin`, `google`, `kimi`, `minimax`, `moonshot`, `muse-code`, `openai`, `opencode-go`, `openrouter`, `qwen`, `xai`, and `zai`. `RunnerServices` MUST return `cloudflare`, `sandbox0`, and `sprites`.

`Providers` MUST also include `typesafe`, `subq`, `liquid`, `baseten`, `nace`, `perplexity`, `inception` and `cloudflare-workers-ai`.
The first seven MUST accept `TYPESAFE_API_KEY`, `SUBQ_API_KEY`, `LIQUID_API_KEY`, `BASETEN_API_KEY`, `NACE_API_KEY`, `PERPLEXITY_API_KEY` and `INCEPTION_API_KEY`, respectively.
Each MUST offer API key sign-in.
Sign-in MUST check each decision-only key once with the vendor's default decision model before saving it.
A failed check MUST leave stored credentials unchanged and explain how to retry.
Decision vendor API key prompts MUST show the vendor display name and sign-in hint.
Gemini, OpenAI and OpenRouter prompts MUST explain that one sign-in enables both chat and the decision model.
The OpenRouter browser prompt MUST explain this shared access without asking users to paste a key.
Workers AI MUST accept one value containing 32 lowercase hexadecimal account digits, a colon and a nonempty API token.
It MUST also accept `CLOUDFLARE_ACCOUNT_ID` with `CLOUDFLARE_API_TOKEN`.
The server MUST NOT accept either variable alone or a `cloudflare` runner credential for Workers AI.
The store MUST mask the combined credential and its parts.
An invalid value MUST fail with `Enter the account ID, a colon, then the API token`.

`Provider` describes authorization, token, device, poll, key-exchange, identity, and refresh endpoints. It also describes client credentials, scopes, loopback binding, advertised redirect URIs, port fallback, custom headers, and extra parameters. `PollURL` and `RefreshURL` MAY differ from `TokenURL`.

## Donor provenance

`ProviderByID` MUST take a provider id and return its `Provider` with a boolean. It MUST build an independent value on each call. It MUST share no mutable state between calls. An unknown id MUST return the zero value and false. In `internal/dal/auth`, `Providers` MUST return sorted unique ids and `APIKeyProviders`, `OAuthProviders`, and `RunnerServices` MUST return caller-owned data.

Each entry MUST take its client identifiers, scopes, endpoints, and parameter names from its named donor. Ports MUST NOT add runtime donor agreement checks. The table below names the donor source of each value group.

| Values | Donor |
|---|---|
| Anthropic client constants, PKCE, redirects, and grant exchange | `pi` `packages/ai/src/auth/oauth/anthropic.ts` |
| Anthropic identity mapping and refresh headers | `oh-my-pi` catalog compatibility rules and OAuth registry |
| Anthropic request authentication, compatibility headers, system identity, and billing | `oh-my-pi` provider modules for headers, fingerprint, and Anthropic |
| Antigravity client values, identity, project, discovery, headers, and envelope | `oh-my-pi` catalog rules, OAuth registry, discovery, and wire modules |
| Browser login methods plus paste normalization | `senpi` subscription login and provider modules |
| Muse Code, xAI Grok, Z.AI, and Devin seat identity flows | `oh-my-pi` catalog auth rules and OAuth registry |

Senpi provides browser login methods plus paste normalization. It MUST NOT imply a Senpi subscription OAuth flow. `dal/model/anthropic` and `internal/dal/auth/oauth` MUST remain pure-Go HTTP without subprocesses for API keys and `sk-ant-oat01-` setup-tokens. Anthropic subscription sign-in MUST route through the isolated `internal/dal/model/claudesub` bridge. That bridge uses `claude auth login --claudeai` in a `0700` `CLAUDE_CONFIG_DIR`, `claude --print --output-format stream-json`, and an ephemeral `127.0.0.1:0` per-turn-nonce HTTP JSON-RPC MCP tool bridge. The bridge MUST refuse a symbolic link at its configuration root or at any component below that root. The bridge follows symbolic links above the root, so a linked home directory and `/var` on macOS both work. `/login` MUST expose at most one `Sign in` action and one `API key` action per provider.

In noninteractive mode, the Claude CLI MUST allow only the Dalgona MCP tools advertised for the current request.
Built-in tools MUST remain disabled. Dalgona MUST apply its normal approval rules to each call.

`THIRD_PARTY_NOTICES.md` MUST carry MIT sections for `pi`, `senpi`, and `oh-my-pi`. Each section MUST copy the full donor license text and all copyright lines.

## Authorization code with PKCE

`PKCE` MUST generate a random verifier with at least 256 bits of entropy. It MUST derive the challenge as unpadded base64url of SHA-256 of the verifier. It MUST send `code_challenge_method=S256`. It MUST generate a random state. Claude MUST use the verifier as its state parameter.

The callback listener MUST bind the configured host and primary port. It MUST try the configured fallback port when the primary bind fails. Claude MUST try an ephemeral port as its fallback. The advertised redirect URI MUST use `RedirectHost`, the bound port, and `RedirectPath`. ChatGPT MUST use `/auth/callback`. If every callback port fails to bind, the flow MUST fail with an `oauth callback listen` error.

The package MUST open the authorization URL after the listener starts. The loopback callback MUST require an exact state match. The loopback callback MUST answer a state mismatch with HTTP 400 `invalid oauth callback`. The loopback callback MUST keep waiting after a mismatch. The paste path MUST fail a state mismatch with `OAuth state mismatch`. The callback MUST NOT exchange a code after a mismatch. A successful callback MUST return plain text `Login complete. You can close this tab.`.

The paste path MUST accept a complete redirect URL, a `code#state` value, a query string, or a bare code. A pasted state MUST match when present. A bare code carries no state and MUST follow the donor's manual-code path. An empty pasted code MUST fail. The authorization wait MUST time out after two minutes. Context cancellation MUST stop the wait and the callback server.

The callback server MUST finish each started response before closing. It MUST stop this drain after five seconds and close each remaining connection. `PKCE` MUST return only after the callback listener has closed.

## Token responses

`Token` contains access and refresh tokens, an expiry time, an account identifier, email, organization id, and organization name. A refresh response without a refresh token MUST retain the previous refresh token. An `expires_in` value MUST set the expiry relative to the exchange time. A token without an `expires_in` field MAY take its expiry from the JWT `exp` claim.

After Devin code exchange, the flow MUST query `SeatManagementService/GetUserStatus` to populate email, account id, and organization metadata. The request MUST send `dalgona` client metadata.

ChatGPT account extraction MUST read `chatgpt_account_id` below the `https://api.openai.com/auth` claim in the ID token payload. The package MAY decode the unsigned JWT payload with base64url and `jsontext`. This read extracts metadata only. This read MUST NOT validate signature, issuer, audience, or expiry. The provider access token remains the authority. For a token without `chatgpt_account_id`, the account MUST fall back to the ID token `email` claim, then to `sub`.

Token exchanges MUST reject non-success HTTP status codes, malformed JSON, non-object JSON, trailing JSON values, missing access tokens, and responses larger than 1 MiB. Each HTTP request MUST time out after 30 seconds. TLS certificate verification MUST remain enabled.

ChatGPT and Antigravity MUST use form-encoded authorization-code exchanges. Claude MUST use a JSON exchange that includes `state`. Devin MUST use a JSON exchange containing only `code` and `code_verifier`. Devin MUST set `NoRefresh: true` (`refresh: "none"`), store `token` as both access and refresh tokens when no separate refresh token is present, and support `DEVIN_API_KEY` in `APIKeyProviders`. Antigravity MUST include its donor client secret.

OpenRouter MUST use PKCE `S256` without `state` at `https://openrouter.ai/auth`, binding `127.0.0.1` port `54549` `/callback` with ephemeral port fallback. OpenRouter MUST exchange the code at `https://openrouter.ai/api/v1/auth/keys` for a durable API key and set `NoRefresh: true`.

`Refresh` MUST use the refresh-token grant. ChatGPT, Claude, and Cursor MUST send JSON refresh requests. Other providers MUST send form-encoded refresh requests. Cursor MUST use `RefreshURL`, not `PollURL`. Cursor MUST reject a response with `shouldLogout=true`, including an HTTP 200 response.

## Device authorization

`DeviceCode` MUST call the user-supplied display function with the user code and verification URL. A missing provider verification URL MAY come from `DeviceVerificationURL`. Polling MUST stop on context cancellation. The whole flow MUST stop after 15 minutes.

The standard device flow MUST use the RFC device-code grant. It MUST default to a five-second interval when the response omits `interval`. It MUST continue after `authorization_pending`. It MUST add five seconds to the interval after `slow_down`. It MUST accept pending and slow-down responses with non-success HTTP statuses. Any other OAuth error MUST fail the flow.

Copilot MUST use the standard device flow with scope `read:user`.
Its client id MUST be `Iv1.b507a08c87ecfe98`.
Its device endpoint MUST be `https://github.com/login/device/code`.
Its verification URL MUST be `https://github.com/login/device`.
Its token endpoint MUST be `https://github.com/login/oauth/access_token`.
Copilot login MUST print `Open <url> and enter the code <code> to log in to copilot.`.
Copilot MUST NOT use PKCE.
A GitHub token without an expiry MUST NOT refresh.
The `--device-auth` flag remains exclusive to ChatGPT.

ChatGPT MUST use its donor device endpoints instead of the RFC grant. The initial JSON request MUST contain `client_id`. The poll JSON request MUST contain `device_auth_id` and `user_code`. HTTP 403 and 404 poll responses MUST mean pending. A successful poll MUST supply an authorization code and verifier. The package MUST exchange them at `TokenURL` with `DeviceRedirectURL`.

Muse Code MUST use the RFC device flow with public client id `1031625952748946`. Its device and token endpoints MUST use `https://auth.meta.com/oidc/device/` with header `x-api-version: 1.0.0`. After device authorization, login MUST post `{"onboard":true}` to `https://api.meta.ai/muse-code/key` and store the minted subscription key. Inactive subscriptions MUST fail with `invalid_grant`. Stored Muse Code keys MUST be reused without re-minting on refresh.

xAI Grok MUST keep one unified `"xai"` provider ID for both `XAI_OAUTH_TOKEN` and `XAI_API_KEY`. It MUST use the RFC device flow with public client id `b1a00492-073a-47ea-816f-4c329264a828` and scopes `openid`, `profile`, `email`, `offline_access`, `grok-cli:access`, and `api:access`. OIDC discovery MUST accept only HTTPS endpoints on `x.ai` or subdomains of `x.ai`. Billing endpoints MUST accept only HTTPS endpoints on `grok.com` or subdomains of `grok.com`, using OAuth-only `X-XAI-Token-Auth: xai-grok-cli` headers. `XAI_BASE_URL` MUST pin OAuth JWTs to `https://*.x.ai` hosts, and `xai` MUST set `DisableCustomTools: true`. Refresh MUST discover `token_endpoint` from `https://auth.x.ai` when `RefreshURL` is unset.

Kimi Code MUST use the RFC 8628 device flow with public client id `17e5f671-d194-4dfb-9706-5516cb48c098`. It MUST default to `https://auth.kimi.ai` and honor `KIMI_OAUTH_HOST` for China (`https://auth.kimi.com`). Kimi requests MUST send `KimiCLI/1.0` and `X-Msh-*` headers with a persisted `0600` `kimi-device-id`.

Z.AI MUST use the authorization-code flow without PKCE using client id `client_P8X5CMWmlaRO9gyO-KSqtg`. Its default redirect URI MUST be `zcode://zai-auth/callback` and MAY be overridden by `ZAI_OAUTH_REDIRECT_URI`. Login MUST exchange the code at `https://zcode.z.ai/api/v1/oauth/token` and perform business login at `https://api.z.ai/api/auth/z/login`. Login MUST reuse or create an API key named `dalgona` and copy its secret as `<apiKey>.<secretKey>`. Z.AI minted keys MUST NOT refresh. HTTP requests in Muse Code, xAI, Z.AI, and Devin identity flows MUST NOT follow redirects.

## Multi-slot credentials and rotation pool

`auth.json` MUST accept either a single credential object or an ordered array of credential slots per provider. Each slot MAY record `email`, `account_id`, `org_id`, `org_name`, and `source`. Readers MUST also accept camelCase `accountId`, `orgId`, and `orgName` keys. Writing one slot MUST keep a single object for backward compatibility. Writing two or more slots MUST write a JSON array with mode 0600. Secret masking MUST redact every slot secret.

`Store.AdoptExternalChanges` MUST reload `auth.json` when its size, modification time, or file identity changes. `Store.RefreshSlotUnderLock` MUST acquire the store lock before `auth.lock`. Under `auth.lock`, it MUST reload disk state and reuse a fresh token from a sibling process instead of refreshing twice.

`internal/dal/auth/pool` MUST resolve credentials in `a/b/c` order. It MUST call `AdoptExternalChanges` before slot selection. Before any stream delta, a 401 or revoked 403 MUST refresh the current slot once before rotating to a sibling slot. Pre-delta 429, 529, 402, quota exhaustion, `subscription_expired`, `plan_expired`, `billing_not_active`, and `invalid_grant` responses MUST mark the slot cooled down or expired and rotate.

The pool MUST attempt each slot at most once per turn. Exhausted pools MUST return a per-slot status summary without raw secrets. Non-lead roles MUST respect the configured `usage_reserve_pct` on the lead slot. The default is 10 percent. A value of `0` disables the reserve. External re-login of a cooled-down slot MUST clear its block automatically. Rotation MUST NOT occur after any stream delta emits.

## Cursor deep link

`CursorPoll` MUST generate a PKCE verifier and a random RFC 4122 version 4 UUID. The deep link MUST contain `challenge`, `uuid`, `mode=login`, and `redirectTarget=cli`. The verifier MUST NOT appear in the deep link.

The poll MUST be a GET to `PollURL` with `uuid` and `verifier`. HTTP 404 MUST mean pending. The initial delay MUST be one second. Each pending response MUST multiply the delay by 1.2, up to ten seconds. Polling MUST stop after 150 attempts. Three consecutive transport, HTTP, or decoding failures MUST fail the flow. A successful response MUST read `accessToken` and `refreshToken`.

## Terminal login

Interactive clients MUST authenticate every provider through the `dalgona/auth/*` protocol family.
`dalgona/auth/providers` MUST advertise every flow supported by each provider in the current environment (`apiKey`, `browserCallback`, `manualCode`, `deviceCode`, `cursorDeepLink`).
The CLI `login <provider> --remote` command MUST support API-key providers and ChatGPT device login over `dalgona/auth/*`.
Without `--api-key` and without `--remote`, `login anthropic` MUST run the OAuth code flow of the pi donor.

## MCP discovery and resource binding

MCP OAuth applies to dalgona HTTP servers only.
`DiscoverResource` uses the `resource_metadata` challenge URL when present.
Otherwise it tries the path-specific protected-resource metadata URL, then the root URL.
The metadata resource MUST equal the canonical MCP URL.
Discovery uses the first authorization server.
HTTP endpoints MUST use HTTPS, except on loopback hosts.

`DiscoverServer` tries OAuth authorization-server metadata before OpenID metadata.
The returned issuer MUST equal the requested issuer.
The server MUST advertise PKCE `S256`.
Dynamic registration requests a public client named `dalgona` with authorization-code and refresh-token grants. The request MUST include `scope` only when a scope source supplies scopes.
Without a configured client identifier, a server without registration support MUST fail.

The authorization request, code exchange, and refresh MUST carry the canonical resource URL.
Configured scopes override resource metadata scopes.
When neither source provides scopes, requests MUST omit scope.
MCP credentials use `mcp-<name>` in the auth store.
Their account MUST equal the canonical resource URL.
Registration metadata lives in `mcp-oauth.json` with mode 0600.
Only login writes registration metadata.
The token source reloads registration before token access and refresh.
Resource and configured client mismatches MUST fail before credentials leave the host.
