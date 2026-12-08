# SVG render package

## Invariant

`internal/dal/svgrender` MUST remain a pure-Go, headless leaf package. It MUST NOT import any other `github.com/gosuda/dalgona/internal/` package and MUST NOT import `gioui.org`. Callers decode bounded SVG documents into display lists and rasterize them to PNG or SVG without any window system, GPU context, or desktop GUI dependency.

## Scope

This decision applies to `internal/dal/svgrender`, its depguard rule `svgrender-leaf` in `.golangci.yml`, and its authorized consumers (`internal/dalgona/gui/figure`, `internal/dalgona/gui/figure/math`, and `internal/dal/diagram`).

The package owns the SVG XML/CSS parser, profile checks, path/stroke/gradient/clip/mask/filter flattening, display list validation, font-face text shaping and outline placement, and pure-Go banded PNG/SVG export. Desktop GUI canvas painting (`internal/dalgona/gui/figure/draw.go`), Gio widgets, and math formula typesetting stay under `internal/dalgona/gui/figure`.

## Enforcement

`just lint` runs the `svgrender-leaf` rule in `.golangci.yml`, denying both `github.com/gosuda/dalgona/internal/` and `gioui.org` inside `internal/dal/svgrender/**`, and permits `github.com/gosuda/dalgona/internal/dal/svgrender$` in `gui-imports`. `go list -deps ./internal/dal/svgrender | grep -c gioui.org` MUST print `0`. `internal/dal/svgrender` tests exercise SVG decoding, masks, CSS weight matching, byte-bounded export, and PNG rasterization without GUI build tags.

## Rejected alternatives

- **Duplicating SVG-to-PNG rasterization in the terminal diagram renderer:** rejected because maintaining two SVG parsers and rasterizers creates divergent security bounds and rendering behavior between TUI and desktop.
- **Importing `internal/dalgona/gui/figure` from `internal/dal/`:** rejected because shared `dal` core packages must never depend on `internal/dalgona` batteries or Gio.
