# Diagram package

## Invariant

`internal/dal/diagram` MUST own all terminal diagram rendering. It provides width-fitted native Go Unicode box art (`mermaidascii` and adaptive-scale `d2ascii`) and native Go SVG rendering (`go-mermaid` core package and `d2svg`) rasterized to PNG through `internal/dal/svgrender`. It also owns Kitty Unicode placeholder (`U=1`) and iTerm2 inline image framing, a bounded content-hash LRU cache, and a killable `--diagram-worker` subprocess.

Among module packages under `internal/`, `dal/`, and `llmstub`, `internal/dal/diagram` MUST import only `internal/dal/svgrender`. It MUST NOT import `github.com/zkrebbekx/go-mermaid/raster`, `modernc.org/quickjs`, or `gioui.org`. Every render MUST run inside a killable worker subprocess (except injected test doubles) so deadline expiry kills and reaps the child and frees its memory. Kitty image identifiers MUST stay at or above `10000`, disjoint from the TUI brand mark identifier (`2141`). Callers MUST emit `d=i` delete commands for uploaded diagram identifiers on exit.

## Scope

This decision applies to `internal/dal/diagram`, the `--diagram-worker` entry points in `cmd/dal` and `cmd/dalgona`, the depguard rules `diagram-boundary` and `tui-imports-only-rpc` in `.golangci.yml`, and the terminal diagram consumer in `internal/dal/tui`.

## Enforcement

`just lint` runs the `diagram-boundary` rule in `.golangci.yml`. That rule denies every import under `github.com/gosuda/dalgona/internal/`, `github.com/gosuda/dalgona/dal/`, and `github.com/gosuda/dalgona/llmstub$` except `internal/dal/svgrender$`, and denies `github.com/zkrebbekx/go-mermaid/raster` inside `internal/dal/diagram/**`. The `tui-imports-only-rpc` rule permits `github.com/gosuda/dalgona/internal/dal/diagram$`. `internal/dal/diagram` tests check width fitting (`<= maxCols`), subprocess kill and reap on deadline, Kitty `U=1` framing (`q=2`, ID `>= 10000`, atomic upload, `d=i` teardown), iTerm2 framing, `go-mermaid` and `d2svg` rasterization through `svgrender`, and content-hash LRU hits and evictions.

## Rejected alternatives

- In-process goroutine timeouts with a busy gate (`d2Gate`). It lost because Go cannot cancel a runaway layout, which leaks memory and goroutines until process exit. A killable worker subprocess reclaims resources at the deadline.
- Bundled JavaScript engines (`nomnomljs` or `modernc.org/quickjs`) in the TUI. They lost because native Go Mermaid and D2 renderers avoid JavaScript VM startup cost and bundled third-party JS assets.
- Importing `github.com/zkrebbekx/go-mermaid/raster`. It lost because it adds a second rasterizer stack instead of reusing `internal/dal/svgrender`.
