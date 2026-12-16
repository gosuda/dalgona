# Dependencies

## Invariants

- Wire codecs MUST NOT use reflection. JSON on the wire, in the journal, and on hot paths MUST use `encoding/json/jsontext`. Protobuf MUST use `google.golang.org/protobuf/encoding/protowire`.
- `encoding/json/v2` reflection MAY decode or encode cold data that the program reads once, such as config-shaped files.
- The module MUST NOT import a provider SDK. Each provider adapter speaks HTTP and SSE with `net/http` and `jsontext`.
- Code MUST NOT copy or allocate where a slice, a reused buffer, or a stream does the job.
- A sandbox service SDK MAY use reflection internally. No reflection-free client exists for those services.

Scope: every package in this module. Enforcement: the `fast` rule of depguard in `.golangci.yml` rejects `encoding/json` v1, the reflection protobuf packages, the provider SDKs, and the slower alternatives to each pick. The pre-commit hook in `lefthook.yml` runs `just verify-hook`, which runs every check of `just verify` on the staged tree, before every commit. `TestDependencyTableMatchesGoMod` in `internal/pingate` fails when a direct requirement of `go.mod` or a tool has no row in `## Grounded pins`. It also fails when a module has two rows, when a row holds another version, or when a row names no required module. It fails when the `Go toolchain` row differs from the `go` directive or a second pins table exists. A step that moves a module into the direct block of `go.mod` adds its row in the same commit.

## Grounded pins

Grounded on 2026-11-11. Rows moved by the dependency upgrade of 2026-11-19 re-grounded on that date. Each pin equals the latest stable version on its release channel on its grounding date. The Go toolchain row names the newest stable release on `https://go.dev/dl/?mode=json`.

The release channel for Go modules is `https://proxy.golang.org/<module>/@latest`. The support window for Go is `https://endoflife.date/api/v1/products/go/`. Go 1.27 and Go 1.26 are supported. No end-of-life date is set.

Advisories come from the OSV batch query below, from OSV list pages `https://osv.dev/list?q=<module>&ecosystem=Go`, and from the GitHub security advisory pages of each project.

This section lists the modules that `go.mod` requires directly, and the four tools. Indirect modules follow `go mod tidy`, except the floors in `## Advisory floors`.

|Module|Pin|Released|Use|OSV batch|
|---|---|---|---|---|
|Go toolchain|go1.27.5|2026-12-08|Binaries, tests, and libraries MUST use the latest stable release. CI checks the module minimum against that release. Verified on 2026-12-14 against `https://go.dev/dl/?mode=json` and OSV for `stdlib` and `toolchain`.|none|
|charm.land/bubbletea/v2|v2.3.0|2026-12-09|TUI|none|
|charm.land/bubbles/v2|v2.2.2|2026-11-20|TUI spinner, key bindings and viewport|none|
|charm.land/glamour/v2|v2.1.0|2026-12-01|TUI markdown|none|
|charm.land/lipgloss/v2|v2.1.1|2026-11-15|TUI|none|
|codeberg.org/readeck/go-readability/v2|v2.1.3|2026-09-30|webfetch article extraction. MIT licence.|none|
|gioui.org|v0.10.3|2026-09-28|native desktop client window, input, layout, text shaping and rendering in `cmd/dalgona-gui` and `internal/dalgona/gui`, built only with the `gui` tag. Licence Unlicense OR MIT. Decision in `docs/dalgona/decisions/native-client.md`. Grounded on 2026-11-24 from `https://proxy.golang.org/gioui.org/@v/v0.10.3.info`, and the OSV query for this pin on that date returned no vulnerability.|none|
|github.com/alecthomas/chroma/v3|v3.1.1|2026-12-11|syntax highlighting of code blocks and diagram sources in `internal/dalgona/gui/document/code` and `internal/dalgona/gui/figure`. Licence MIT, per `COPYING` at v3.1.1. Grounded on 2026-12-14 from `https://proxy.golang.org/github.com/alecthomas/chroma/v3/@v/v3.1.1.info`.|none|
|github.com/charmbracelet/x/conpty|v0.2.0|2025-11-17|Windows pseudo-console for terminal sessions in `internal/dal/runner`. Licence MIT. Grounded on 2026-11-24 from `https://proxy.golang.org/github.com/charmbracelet/x/conpty/@v/v0.2.0.info`, and the OSV query for this pin on that date returned no vulnerability.|none|
|github.com/creack/pty|v1.1.24|2024-10-31|Unix pseudo-terminal for terminal sessions in `internal/dal/runner`. Licence MIT. Grounded on 2026-11-24 from `https://proxy.golang.org/github.com/creack/pty/@v/v1.1.24.info`, and the OSV query for this pin on that date returned no vulnerability.|none|
|github.com/go-text/typesetting|v0.3.5|2026-09-04|OpenType parsing and shaping for math and figure text in `internal/dalgona/gui/figure`. Licence Unlicense OR BSD-3-Clause. Grounded on 2026-11-24 from `https://proxy.golang.org/github.com/go-text/typesetting/@v/v0.3.5.info`, and the OSV query for this pin on that date returned no vulnerability.|none|
|github.com/yuin/goldmark|v1.8.7|2026-10-30|Terminal Markdown delimiter extensions for Glamour's ANSI renderer. Glamour already required this version.|not in batch|
|github.com/yuin/goldmark/v2|v2.1.17|2026-12-09|CommonMark parsing for transcript documents in `internal/dalgona/gui/document`. Licence MIT. Grounded on 2026-12-09 from `https://proxy.golang.org/github.com/yuin/goldmark/v2/@v/v2.1.17.info`, and the OSV query for this pin on that date returned no vulnerability.|none|
|golang.org/x/image|v0.49.0|2026-12-09|font, vector and image decoding in `internal/dalgona/gui`. Licence BSD-3-Clause. v0.26.0, the version first required, had open Go advisories.|none|
|github.com/godbus/dbus/v5|v5.2.4|2026-10-13|D-Bus client for the Linux AT-SPI2 accessibility bridge and the XDG FileChooser and Settings portals in `internal/dalgona/gui/platform`. Licence BSD-2-Clause, per `LICENSE` at v5.2.4. Grounded on 2026-11-24 from `https://proxy.golang.org/github.com/godbus/dbus/v5/@v/v5.2.4.info`, and the OSV query for this pin on that date returned no vulnerability.|none|
|github.com/JohannesKaufmann/html-to-markdown/v2|v2.5.2|2026-06-07|webfetch HTML to Markdown conversion. MIT licence.|none|
|github.com/aymanbagabas/go-udiff|v0.4.2|2026-11-15|unified line diffs in `internal/dal/textdiff`. Licence: BSD-3-Clause and MIT, per `LICENSE-BSD` and `LICENSE-MIT` at v0.4.2.|none|
|github.com/charmbracelet/x/ansi|v0.12.0|2026-11-26|TUI measure, text width, and truncation, the method of the Bubble Tea renderer. Escape-sequence parser of the owned VT processor in `internal/dalgona/vtstate`.|none|
|github.com/charmbracelet/colorprofile|v0.4.3|2026-03-09|TUI colour removal below TrueColor, and the `NO_COLOR` rule.|none|
|github.com/charmbracelet/x/term|v0.2.2|2025-10-31|terminal detection in TUI anchor output and in the interface entry point|none|
|charm.land/cvt|v1.0.0|2026-12-04|test-only terminal emulator for the print and TUI tests, Apache-2.0 licence.|none|
|github.com/odvcencio/gotreesitter|v0.59.0|2026-12-01|syntax package for the symbols, definition, syntax and rewrite modes, with 23 grammars. Licence MIT, per `LICENSE` at v0.59.0. Decision in `docs/dal/decisions/syntax-package.md`. Re-grounded on 2026-12-11 from `https://proxy.golang.org/github.com/odvcencio/gotreesitter/@latest` (`v0.59.0`, `2026-12-01T19:06:33Z`) and GitHub releases (`v1.0.0-rc.1` and `v1.0.0-rc.2` pre-releases dropped). OSV and GitHub security advisories at `v0.59.0` returned no vulnerability.|none|
|github.com/coder/websocket|v1.8.16|2026-12-04|websocket|none|
|github.com/cockroachdb/pebble/v2|v2.1.7|2026-11-17|journal mirror, pure Go|none|
|github.com/coreequip/mermaidascii|v0.3.1|2026-11-09|mermaid fences render as text art in the TUI, a Go port of the beautiful-mermaid ASCII renderer. MIT licence.|none|
|github.com/containerd/errdefs|v1.0.0|2024-10-08|Docker runner error types|none|
|github.com/landlock-lsm/go-landlock|v0.11.2|2026-11-10|Linux write confinement|none|
|github.com/moby/moby/api|v1.57.1|2026-12-09|Docker runner API types|none|
|github.com/moby/moby/client|v0.6.4|2026-12-10|Docker runner|none|
|github.com/modal-labs/modal-client/go|v0.12.0|2026-12-01|Modal runner|none|
|github.com/pelletier/go-toml/v2|v2.4.3|2026-07-05|config|none|
|github.com/sandbox0-ai/sdk-go|v0.10.6|2026-11-15|Sandbox0 runner|none|
|github.com/santhosh-tekuri/jsonschema/v6|v6.0.3|2026-06-28|protocol schema tests only|none|
|github.com/superfly/sprites-go|v0.3.3|2026-12-13|Sprites runner|none|
|go.starlark.net|v0.0.0-20261204002516-d911e04ae551|2026-12-04|scripts, dal eval|none|
|golang.org/x/net|v0.65.0|2026-12-09|HTML tokenizing in web fetch|none|
|golang.org/x/sync|v0.25.0|2026-10-15|errgroup and singleflight|none|
|golang.org/x/sys|v0.51.0|2026-12-02|OS calls|none|
|golang.org/x/text|v0.45.0|2026-12-09|Unicode normalization in advisor guard, and East Asian width data in the TUI test `internal/dal/tui/band_test.go`|none|
|google.golang.org/protobuf|v1.36.12|2026-08-10|encoding/protowire only|none|
|modernc.org/quickjs|v0.28.0|2026-12-06|js eval cells and desktop figure scripts in `internal/dalgona/gui/figure`, pure Go QuickJS|none|
|github.com/d2lang/d2|v0.11.0|2026-12-09|D2 diagram compilation, Dagre layout, Unicode ASCII art, and SVG rendering. Licence MPL-2.0. Grounded from `v0.11.0.info` (`2026-12-09T15:44:22Z`). Zero `dop251/goja` dependency. OSV clean via `govulncheck`.|none|
|github.com/zkrebbekx/go-mermaid|v0.1.6|2026-09-10|native pure-Go Mermaid SVG rendering in `internal/dal/diagram` (core SVG package only, never `/raster`). Licence MIT. Grounded on 2026-12-09 from `https://proxy.golang.org/github.com/zkrebbekx/go-mermaid/@v/v0.1.6.info`. Zero third-party core imports. OSV and GitHub advisories at v0.1.6 returned no vulnerability.|none|
|github.com/evilmartians/lefthook/v2|v2.3.2|2026-12-07|hook tool|none|
|github.com/golangci/golangci-lint/v2|v2.16.0|2026-12-09|lint tool|none|
|golang.org/x/vuln|v1.11.0|2026-12-10|govulncheck tool|none|
|github.com/tc-hib/go-winres|v0.3.3|2023-10-13|Windows icon resource tool for `cmd/dalgona-gui`, run by `go generate`. Licence 0BSD, per `LICENSE` at v0.3.3. Decision in `docs/dal/decisions/windows-icon.md`. Grounded on 2026-12-07 from `https://proxy.golang.org/github.com/tc-hib/go-winres/@latest`, and the OSV query for this pin and for its library `github.com/tc-hib/winres` v0.2.1 on that date returned no vulnerability.|none|
|github.com/google/codesearch|v1.2.0|2020-03-29|search index for the grep mode, see `search-index.md`. Licence BSD-3-Clause. No module requirements.|none|

The OSV column holds the result of `POST https://api.osv.dev/v1/querybatch` for each row's exact pin, run on 2026-11-15. One batch of 51 queries covered the toolchain, every row of this table except the go-readability and html-to-markdown rows, and every pin in `web/package.json`. A supplemental batch of 2 queries on the same day covered those two pins. The toolchain query used package `stdlib` with `ecosystem` `Go`. The response held 51 results, and none listed a vulnerability. `none` means that the result for the pin listed no vulnerability. A control query for `golang.org/x/text` v0.3.0 returned GO-2020-0015, so the query form finds a known advisory.

The dependency upgrade of 2026-11-19 moved ten Go pins and eight npm pins in `web/package.json` and `deploy/cloudflare/package.json`. A batch of 18 queries on 2026-11-19 covered those exact new pins, and none listed a vulnerability. On 2026-11-24 one batch of 44 queries covered every Go module row of this table, and a query for `stdlib` 1.27.4 covered the toolchain. None listed a vulnerability. In that run, `golang.org/x/image` v0.26.0 returned open Go advisories, so the row moved to v0.48.0.

On 2026-12-09 an OSV batch of 77 queries plus direct GitHub security advisory checks covered `stdlib` `1.27.5`, `github.com/d2lang/d2` `v0.10.1`, `github.com/zkrebbekx/go-mermaid` `v0.1.6`, and every indirect module they added or raised. Positive controls confirmed `stdlib` `1.27.0` and `golang.org/x/text` `v0.3.0`. No pinned direct module or reachable indirect module had an open advisory. `d2cli`-only `github.com/modelcontextprotocol/go-sdk` `v1.8.0` (`GHSA-gmc3-mcxv-gqgv`) is unreachable from dalgona library imports and pruned by `go mod tidy`.

On 2026-12-10 an OSV batch of 50 queries covered `stdlib` `1.27.5`, all 46 direct Go modules and tools in `go.mod` (including `charm.land/cvt` `v1.0.0`, `github.com/d2lang/d2` `v0.11.0`, `github.com/alecthomas/chroma/v3` `v3.1.0`, and `github.com/yuin/goldmark/v2` `v2.1.17`), and the `github.com/gorilla/websocket` advisory floor. Positive controls confirmed `stdlib` `1.27.0` and `golang.org/x/text` `v0.3.0`. All 48 target queries returned no open advisory.

On 2026-12-14, OSV returned no advisories for the 46 direct modules and tools, the Go 1.27.5 standard library, or the three indirect updates to `golang.org/x/mod`, `golang.org/x/tools`, and `golang.org/x/telemetry`. The `golang.org/x/text` `v0.3.0` control returned `GO-2020-0015`.

The Released column of each module row equals the `Time` field of `https://proxy.golang.org/<module>/@v/<version>.info`. Initial rows were read on 2026-11-15. Later batches read `.info` endpoints on 2026-11-19, 2026-11-24, 2026-12-09, and 2026-12-10. The toolchain row equals the go1.27.5 entry of `https://go.dev/doc/devel/release`, grounded on 2026-12-09.

## Advisory floors

`go.mod` raises these indirect modules above the highest version that any dependent requires. At that lower version, `just vuln` finds a reachable advisory. `go mod tidy` keeps each raised line. An upgrade MUST NOT lower a floor. Enforcement: `vuln` in `justfile` runs govulncheck in `just verify` and in CI, and it fails when a floor falls below its fix.

|Modules|Floor|Released|Advisory|Lower version from|Exit|
|---|---|---|---|---|---|
|github.com/gorilla/websocket|v1.5.4-0.20250319132907-e064f32e3674|2025-03-19|GO-2026-6278. v1.5.3 went back to a `math/rand` mask key. Commit d67f41855da4 on `main` restores `crypto/rand`, and no tagged release holds it. The `sandbox0` and `sprites` services in `internal/dalgona/sandboxsvc` reach it through their SDKs.|v1.5.3, from `github.com/superfly/sprites-go` v0.3.3 and gosec v2.30.0. `github.com/sandbox0-ai/sdk-go` v0.10.6 requires v1.5.1. Both SDK pins are their latest release.|Move to the first tag that holds the fix. Remove the row when every dependent requires a fixed version.|

The `go.opentelemetry.io/otel` floor (previously `v1.47.0` for `GO-2026-6974`) retired when `github.com/securego/gosec/v2` v2.30.0 under `golangci-lint` v2.16.0 required `otel` v1.47.0 (including `otel/metric` and `otel/trace`) and `otelhttp` v0.72.0 directly. The `gorilla/websocket` floor remains on the head of `main`, the latest commit on the only channel that holds the fix, because no tagged release exists after v1.5.3.

The Released column equals the `Time` field of `https://proxy.golang.org/<module>/@v/<version>.info` for the `gorilla/websocket` floor, read on 2026-11-24. An OSV query on 2026-11-24 for that floor returned no vulnerability, while a control query for `gorilla/websocket` v1.5.3 returned GO-2026-6278.

## Runtime endpoints

|Endpoint|Purpose|Cache|Fallback|Data sent|
|---|---|---|---|---|
|`registry.npmjs.org/@openai%2Fcodex/latest`|latest released Codex client version for the `client_version` query of the ChatGPT model list|`codex-client-version.json` in the cache directory, 4 hours|a valid cached version, else `Models` fails with `chatgpt: client version is unavailable: <cause>`|the client address only|

## Rejected alternatives

|Choice|Replacement|Reason|
|---|---|---|
|github.com/openai/openai-go/v3|`net/http` + `jsontext`|reflection codec|
|github.com/anthropics/anthropic-sdk-go/v2|`net/http` + `jsontext`|reflection codec|
|google.golang.org/genai|`net/http` + `jsontext`|reflection codec|
