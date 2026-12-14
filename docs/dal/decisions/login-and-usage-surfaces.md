# Login and usage surfaces

## Invariant

The `/login` surface MUST group targets into `Signed in`, `Providers`, and `Runners` sections from server-owned descriptors. Each provider row MUST present at most one `Sign in` action and one `API key` action. Built-in providers MUST NOT create duplicate rows for regional endpoints. Regional routing MUST use `<PROVIDER>_BASE_URL` or `KIMI_OAUTH_HOST` environment overrides and declarative `[providers.<id>]` configuration.

The `/usage` surface MUST render typed four-kind quota snapshots (`windows`, `balance`, `localOnly`, and `unavailable`) from `dalgona/usage/read`. Terminal `/usage` bars MUST use East Asian Narrow `▪` and `▫` glyphs. The `/usage` views MUST NOT display raw token counts. The `qwen` provider MUST authenticate with API keys only, MUST NOT scrape browser cookies or console HTML `SEC_TOKEN` values, and MUST report `localOnly` quota. All `/login` and `/usage` layouts MUST use existing [DESIGN.md](../../../DESIGN.md) tokens without unapproved schema edits.

## Scope

This decision applies to `dalgona/auth/*` descriptors, `dalgona/usage/read` snapshots, and the TUI, Web, and Gio `/login` and `/usage` panels. [oauth.md](../spec/oauth.md) defines the sign-in flows and the 19 built-in chat providers and eight additional decision-only sign-ins. [config.md](../spec/config.md) defines environment overrides and declarative provider tables.

## Enforcement

`internal/dal/tui/hygiene_test.go`, `internal/dalgona/gui/panel/usage_test.go`, `internal/dal/auth/usage_test.go`, and `web/src/lib/components/panels/UsagePanel.dom.test.ts` verify this contract. They check EAW-narrow `▪`/`▫` bars, zero raw token counts, four-kind quota rendering, and Qwen `localOnly` classification. `just verify`, `just web-check`, and `just desktop-check-static` run these checks.

## Rejected alternatives

- Add 18+ regional duplicate rows to `/login` for China and international endpoints. It lost because duplicate rows bloat the picker and `<PROVIDER>_BASE_URL` plus `KIMI_OAUTH_HOST` handle regional endpoints cleanly.
- Expose separate OAuth sub-flow buttons per provider in `/login`. It lost because binary `Sign in` and `API key` affordances keep every row uniform.
- Render a scalar `usedPct` for every provider in `/usage`. It lost because balance-only, local-only, and unavailable providers need honest typed states (`windows`, `balance`, `localOnly`, `unavailable`).
- Scrape Qwen browser `Cookie:` headers or console `SEC_TOKEN` HTML. It lost because cookie scraping is fragile and violates least-privilege credential boundaries.
- Display raw input and output token counts in `/usage` panels. It lost because spend totals, percentage windows, and relative reset times answer user questions with less noise.
- Edit `DESIGN.md` token schemas for `/login` or `/usage`. It lost because existing design tokens already cover both master-detail and quota layouts across themes.
