# Web toolchain

## Invariant

The web UI MUST pin TypeScript 6.0.3. It MUST NOT use TypeScript 7.0.2 with the pinned Svelte tooling.

Scope: `web/package.json` and `web/pnpm-lock.yaml`. Enforcement: `just web` installs dependencies with `pnpm -C web install --frozen-lockfile` and builds the assets. `just web-check` runs Biome, Vitest, and svelte-check with the installed tools.

## Grounded pins

The web pins below come from the npm registry. The release date is the UTC date in that version's `time` entry. On 2026-12-14, the [OSV batch query](https://api.osv.dev/v1/querybatch) returned no advisories for the selected web and worker packages. Earlier checks remain under Evidence.

|Package|Pin|Released|Use|OSV batch|
|---|---|---|---|---|
|@d2lang/d2|0.4.0|2026-12-09|D2 diagram rendering|none|
|happy-dom|21.0.4|2026-10-20|DOM environment of the `dom` Vitest project|none|
|@testing-library/svelte|5.4.2|2026-06-23|renders Svelte components in tests, with its `svelteTesting` Vite plugin|none|
|@testing-library/dom|10.4.2|2026-09-13|queries that `@testing-library/svelte` uses|none|
|@testing-library/user-event|14.6.15|2026-12-10|user input in component tests|none|
|ajv|8.20.0|2026-04-24|JSON Schema check of the parsers in the schema test|none|
|@sveltejs/vite-plugin-svelte|7.3.3|2026-12-03|Svelte compiler plugin for the Vite build|none|
|@fontsource-variable/bricolage-grotesque|5.3.2|2026-12-12|Bricolage Grotesque for titles and control labels|none|
|@fontsource-variable/hanken-grotesk|5.3.1|2026-12-06|Hanken Grotesk for body text|none|
|pretendard|1.3.9|2023-11-05|Hangul fallback, loaded by unicode-range subset|none|
|marked|18.4.1|2026-12-08|Markdown rendering of model text|none|
|dompurify|3.5.1|2026-12-02|sanitizer for rendered Markdown|none|
|highlight.js|11.12.0|2026-08-12|syntax highlighting of code blocks, core build with a fixed language set|none|

## Tooling and framework pins

The web project and Cloudflare worker share a pnpm version. TypeScript stays at 6.0.3 in the web project because svelte-check 4.8.0 accepts TypeScript 5, 6 or 7.1 and later within 7.x, but not 7.0.2. The Node.js runtime is not an npm package.

|Package|Pin|Released|Use|OSV batch|
|---|---|---|---|---|
|pnpm (`web/package.json`, `deploy/cloudflare/package.json`)|12.29.0|2026-12-10|package manager|none (supplementary query)|
|Node.js (`.github/workflows/ci.yml`)|26.15.0|2026-12-09|CI Active LTS runtime. `https://nodejs.org/dist/index.json` lists v26.15.0 (`2026-12-07`, `lts: Lithium`), and the December 2026 Node.js security releases (`2026-12-09`) name v26.15.0 as fixing `CVE-2026-143941`, `CVE-2026-143942`, `CVE-2026-143943`, and `CVE-2026-143948`.|not queried|
|svelte|5.61.0|2026-12-13|UI framework|none|
|@sveltejs/kit|3.5.2|2026-12-08|app framework and build|none|
|@sveltejs/adapter-static|4.0.1|2026-10-29|static build output|none|
|svelte-check|4.8.0|2026-12-11|Svelte type check|none|
|typescript|6.0.3|2026-04-16|type check. The pin MUST stay at 6.0.3.|none|
|vite|8.4.2|2026-12-08|bundler|none|
|vitest|5.1.2|2026-11-25|unit tests|none|
|@biomejs/biome|2.6.10|2026-12-03|lint and format|none|

## Cloudflare worker pins

|Package|Pin|Released|Use|OSV batch|
|---|---|---|---|---|
|@biomejs/biome|2.6.11|2026-12-12|lint and format|none|
|@types/node|26.6.12|2026-12-10|Node.js declarations|none|
|@cloudflare/workers-types|5.20261210.1|2026-12-11|worker declarations|none|
|wrangler|4.173.1|2026-12-10|worker development and deployment|none|

## Evidence

On 2026-12-14, both manifests moved to pnpm 12.29.0. The [npm registry](https://registry.npmjs.org/pnpm) listed it as `latest` with `time["12.29.0"]` equal to `2026-12-10T00:47:55.497Z`. The exact-version OSV batch query returned no advisories.

On 2026-12-14, npm release dates for the web updates came from [D2](https://registry.npmjs.org/@d2lang%2fd2), [Bricolage Grotesque](https://registry.npmjs.org/@fontsource-variable%2fbricolage-grotesque), [user-event](https://registry.npmjs.org/@testing-library%2fuser-event), [Svelte](https://registry.npmjs.org/svelte) and [svelte-check](https://registry.npmjs.org/svelte-check). The [svelte-check peer dependencies](https://registry.npmjs.org/svelte-check/4.8.0) exclude TypeScript 7.0.2.

The same review checked [Biome](https://registry.npmjs.org/@biomejs/biome), [Node types](https://registry.npmjs.org/@types/node), [Workers types](https://registry.npmjs.org/@cloudflare/workers-types) and [Wrangler](https://registry.npmjs.org/wrangler) for the worker. The web project kept Biome 2.6.10 because 2.6.11 changes union formatting in three source files.

Official npm registry metadata read on 2026-11-15 gives these exact-version publication timestamps (UTC):

- [pnpm registry metadata](https://registry.npmjs.org/pnpm): `time["12.20.0"]` is `2026-11-12T00:23:01.043Z`.
- [Biome registry metadata](https://registry.npmjs.org/%40biomejs%2Fbiome): `time["2.6.7"]` is `2026-11-11T21:44:33.443Z`.
- [user-event registry metadata](https://registry.npmjs.org/%40testing-library%2Fuser-event): `time["14.6.10"]` is `2026-11-12T04:41:23.349Z`.

Official npm registry metadata read on 2026-11-19 gives these exact-version publication timestamps (UTC) for pins moved on that date:

- [Biome registry metadata](https://registry.npmjs.org/%40biomejs%2Fbiome): `time["2.6.8"]` is `2026-11-15T14:34:16.910Z`.
- [user-event registry metadata](https://registry.npmjs.org/%40testing-library%2Fuser-event): `time["14.6.12"]` is `2026-11-16T02:31:48.155Z`.
- [marked registry metadata](https://registry.npmjs.org/marked): `time["18.2.1"]` is `2026-11-16T17:22:22.604Z`.
- [dompurify registry metadata](https://registry.npmjs.org/dompurify): `time["3.4.18"]` is `2026-11-14T14:18:25.242Z`.
- [Kit registry metadata](https://registry.npmjs.org/%40sveltejs%2Fkit): `time["3.3.0"]` is `2026-11-17T16:29:48.894Z`.

On 2026-11-15, a supplementary `POST` to the [OSV batch query API](https://api.osv.dev/v1/querybatch) queried exact npm versions pnpm 12.20.0, @biomejs/biome 2.6.7, and @testing-library/user-event 14.6.10. Their response entries were `{}`, `{}`, and `{}`: no vulnerability was listed for those exact versions. These results do not reuse advisory results for older pins.

On 2026-11-19, a second drift refresh moved svelte 5.57.3 to 5.58.0, @sveltejs/kit 3.3.0 to 3.3.1, vitest 5.1.0 to 5.1.1, and @cloudflare/workers-types 5.20261117.1 to 5.20261118.1. Registry metadata read the same day gives [svelte registry metadata](https://registry.npmjs.org/svelte) `time["5.58.0"]` as `2026-11-18T06:56:08.671Z`, [Kit registry metadata](https://registry.npmjs.org/%40sveltejs%2Fkit) `time["3.3.1"]` as `2026-11-17T21:59:10.336Z`, [vitest registry metadata](https://registry.npmjs.org/vitest) `time["5.1.1"]` as `2026-11-18T07:35:25.218Z`, and [workers-types registry metadata](https://registry.npmjs.org/%40cloudflare%2Fworkers-types) `time["5.20261118.1"]` as `2026-11-18T01:04:49.597Z`. A `POST` to the OSV batch query API for those four exact versions returned empty vulnerability lists. `pnpm audit` in `web/` and `deploy/cloudflare/` reported no known vulnerabilities. TypeScript stayed at 6.0.3 because svelte-check 4.7.8 peered `^5.0.0 || ^6.0.0` and @sveltejs/kit 3.3.1 peered `^6.0.0`. Kit 3.4.0 and workers-types 5.20261119.1 needed `minimumReleaseAgeExclude` entries, so they waited for the next refresh.

Observed on 2026-11-08. SvelteKit 3.1.1 reads `ts.sys` at startup. TypeScript 7.0.2 does not expose `ts.sys`, so Vitest failed before it loaded a test. TypeScript 6.0.3 is the newest 6.x release that the SvelteKit 3.1.1 and svelte-check 4.7.8 peer ranges accept. OSV `POST https://api.osv.dev/v1/query` for npm `typescript` 6.0.3 returned `{}` on that date. TypeScript 7.0.2 MUST NOT be used with the pinned Svelte tooling.

Observed again on 2026-11-19. SvelteKit 3.3.0 with TypeScript 7.0.2 fails `pnpm -C web build` while `write_tsconfig` loads the user tsconfig: `TypeError: Cannot read properties of undefined (reading 'readFile')`. TypeScript 7.0.2 still does not expose `ts.sys`. The build and the full gate pass with TypeScript 6.0.3, which stays the pin. An OSV batch query for npm `typescript` 7.0.2 returned no vulnerability on 2026-11-19.

The [pnpm registry metadata](https://registry.npmjs.org/pnpm) gives `time["12.21.0"]` as `2026-11-13T21:01:11.515Z` (UTC). On 2026-11-15, an exact-version `POST` to the [OSV query API](https://api.osv.dev/v1/query) for pnpm 12.21.0 returned `{}`. Earlier empty OSV results for older pnpm pins do not cover 12.21.0, so that query ran for the 12.21.0 pin. On 2026-11-16, the npm `latest` tag named 12.21.0. That 2026-11-15 query covered the pinned package only. The 2026-11-15 audit reported one low advisory for transitive `deepmerge` 4.3.1, which had no patched version and was removed during the 2026-12-10 refresh.

Observed on 2026-11-15. `pnpm -C web install --frozen-lockfile` passes without `web/pnpm-workspace.yaml`, and `pnpm -C web build` passes in a copy without it. The file listed `vite@8.3.8` in `minimumReleaseAgeExclude`. The repository no longer holds the file.

Grounded on 2026-12-10 for Node.js `26.15.0`. `https://nodejs.org/dist/index.json` lists `v26.15.0` (`date: 2026-12-07`, `lts: Lithium`) as the newest 26.x release. `https://endoflife.date/api/v1/products/nodejs/` lists `26.15.0` as the latest Active LTS release (`2026-12-09`, `isLts: true`). The [December 2026 Node.js security releases](https://nodejs.org/en/blog/vulnerability/december-2026-security-releases) (`2026-12-09`) list `v26.15.0` as fixing `CVE-2026-143941`, `CVE-2026-143942`, `CVE-2026-143943`, and `CVE-2026-143948`. `.github/workflows/ci.yml` pins `node-version: "26.15.0"` for the `web` job.

On 2026-12-10, the dependency refresh moved `pnpm` to `12.28.0`, 12 `web/package.json` pins, transitive `ws` to `8.23.1`, and 3 `deploy/cloudflare/package.json` pins. Official npm registry metadata read on 2026-12-10 gives these exact-version publication timestamps (UTC):

- `pnpm` `time["12.28.0"]`: `2026-12-07T21:14:16.544Z`.
- `@biomejs/biome` `time["2.6.10"]`: `2026-12-03T09:22:10.052Z`.
- `@fontsource-variable/bricolage-grotesque` `time["5.3.1"]`: `2026-12-06T13:30:34.051Z`.
- `@fontsource-variable/hanken-grotesk` `time["5.3.1"]`: `2026-12-06T13:28:40.845Z`.
- `@sveltejs/kit` `time["3.5.2"]`: `2026-12-08T15:13:29.859Z`.
- `@sveltejs/vite-plugin-svelte` `time["7.3.3"]`: `2026-12-03T08:24:46.402Z`.
- `@testing-library/user-event` `time["14.6.14"]`: `2026-12-02T03:04:57.204Z`.
- `dompurify` `time["3.5.1"]`: `2026-12-02T11:06:40.950Z`.
- `marked` `time["18.4.1"]`: `2026-12-08T04:21:45.955Z`.
- `svelte` `time["5.60.2"]`: `2026-12-04T03:05:36.947Z`.
- `svelte-check` `time["4.7.9"]`: `2026-11-30T20:54:06.465Z`.
- `vite` `time["8.4.2"]`: `2026-12-08T08:02:45.290Z`.
- `vitest` `time["5.1.2"]`: `2026-11-25T11:52:10.118Z`.
- `ws` `time["8.23.1"]`: `2026-11-27T18:19:04.388Z`.
- `@cloudflare/workers-types` `time["5.20261207.1"]`: `2026-12-07T22:18:16.348Z`.
- `@types/node` `time["26.6.11"]`: `2026-11-26T00:49:59.710Z`.
- `wrangler` `time["4.172.1"]`: `2026-12-08T23:36:05.988Z`.

A `POST` to the [OSV batch query API](https://api.osv.dev/v1/querybatch) on 2026-12-10 queried all 17 exact npm versions above and returned `0` vulnerabilities for each. A positive control query for `ws` `8.18.0` returned `GHSA-37g9-w4hg-h9qr`, `GHSA-58qx-3vcg-4xpx`, and `GHSA-96hv-2xvq-fx4p`. `pnpm -C web audit --json` and `pnpm -C deploy/cloudflare audit --json` both report `0` advisories (`0` info, low, moderate, high, and critical across 165 web dependencies and 188 Cloudflare dependencies), with `deepmerge` removed from `web/pnpm-lock.yaml`.
