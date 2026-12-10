# SVG render package

## Invariant

`internal/dal/svgrender` MUST remain a pure-Go, headless leaf package. It MUST NOT import `gioui.org` or any module package under `github.com/gosuda/dalgona/internal/`, `github.com/gosuda/dalgona/dal/`, or `github.com/gosuda/dalgona/llmstub`. Callers decode bounded SVG documents into display lists and rasterize them to PNG or SVG without a window system, GPU context, or desktop GUI dependency.

## Scope

This decision applies to `internal/dal/svgrender`, its depguard rule `svgrender-leaf` in `.golangci.yml`, and its authorized consumers (`internal/dalgona/gui/figure`, `internal/dalgona/gui/figure/math`, and `internal/dal/diagram`).

The package owns the SVG XML/CSS parser, profile checks, path/stroke/gradient/clip/mask/filter flattening, display list validation, font-face text shaping and outline placement, and pure-Go banded PNG/SVG export. Desktop GUI canvas painting (`internal/dalgona/gui/figure/draw.go`), Gio widgets, and math formula typesetting stay under `internal/dalgona/gui/figure`.

## Enforcement

`just lint` runs the `svgrender-leaf` rule in `.golangci.yml`. That rule denies `github.com/gosuda/dalgona/internal/`, `github.com/gosuda/dalgona/dal/`, `github.com/gosuda/dalgona/llmstub`, and `gioui.org` inside `internal/dal/svgrender/**`. The `gui-imports` rule permits `github.com/gosuda/dalgona/internal/dal/svgrender$`. `go list -deps ./internal/dal/svgrender | grep -c gioui.org` MUST print `0`. `internal/dal/svgrender` tests exercise SVG decoding, masks, CSS weight matching, byte-bounded export, and PNG rasterization without GUI build tags.

## Rejected alternatives

- Duplicating SVG-to-PNG rasterization in the terminal diagram renderer. It lost because two SVG parsers and rasterizers diverge in security bounds and rendering output between TUI and desktop.
- Importing `internal/dalgona/gui/figure` from `internal/dal/`. It lost because shared `dal` core packages MUST NOT depend on `internal/dalgona` batteries or Gio.
