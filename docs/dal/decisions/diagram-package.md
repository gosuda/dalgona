# Diagram package

## Invariant

`internal/dal/diagram` MUST own all terminal diagram rendering: width-fitted native Go Unicode box art (`mermaidascii` and adaptive-scale `d2ascii`), native Go SVG generation (`go-mermaid` core package and `d2svg`) rasterized to PNG through `internal/dal/svgrender`, Kitty Unicode placeholder (`U=1`) and iTerm2 inline image framing, a bounded content-hash LRU cache, and a killable `--diagram-worker` subprocess.

Among the packages of this module, under `internal/`, `dal/`, and `llmstub`, `internal/dal/diagram` MUST import only `internal/dal/svgrender`. It MUST NEVER import `github.com/zkrebbekx/go-mermaid/raster`, `modernc.org/quickjs`, or `gioui.org`. Every render MUST execute inside a killable worker subprocess (except injected test doubles) so deadline expiration kills and reaps the child process and releases its memory. Kitty image identifiers MUST stay at or above `10000`, disjoint from the TUI brand mark identifier (`2141`), and callers MUST emit `d=i` deletion commands for uploaded diagram identifiers on exit.

## Scope

This decision applies to `internal/dal/diagram`, the `--diagram-worker` entry points in `cmd/dal` and `cmd/dalgona`, the depguard rules `diagram-boundary` and `tui-imports-only-rpc` in `.golangci.yml`, and the terminal diagram consumer in `internal/dal/tui`.

## Enforcement

`just lint` runs the `diagram-boundary` rule in `.golangci.yml`, denying every import under `github.com/gosuda/dalgona/internal/`, `github.com/gosuda/dalgona/dal/`, and `github.com/gosuda/dalgona/llmstub$` except `internal/dal/svgrender$` and denying `github.com/zkrebbekx/go-mermaid/raster` inside `internal/dal/diagram/**`, while `tui-imports-only-rpc` permits `github.com/gosuda/dalgona/internal/dal/diagram$`. `internal/dal/diagram` tests verify width fitting (`<= maxCols`), subprocess kill and reap on deadline, Kitty `U=1` framing (`q=2`, ID `>= 10000`, atomic upload, `d=i` teardown), iTerm2 framing, `go-mermaid` and `d2svg` rasterization via `svgrender`, and content-hash LRU hits and evictions.

## Rejected alternatives

- **In-process goroutine timeouts with a busy gate (`d2Gate`):** rejected because a runaway layout cannot be cancelled in Go and leaks memory and goroutines until process exit; a killable worker subprocess reclaims resources deterministically at the deadline.
- **Bundled JavaScript engines (`nomnomljs` / `modernc.org/quickjs`) in the TUI:** rejected because native Go Mermaid and D2 renderers remove JavaScript VM startup overhead, eliminate bundled third-party JS assets from the TUI, and keep rendering fast and bounded.
- **Importing `github.com/zkrebbekx/go-mermaid/raster`:** rejected because it pulls an extra rasterizer stack instead of reusing the module's bounded pure-Go `internal/dal/svgrender`.
