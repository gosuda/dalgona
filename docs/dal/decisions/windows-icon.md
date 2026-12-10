# Windows icon

## Invariant

`dalgona-gui.exe` MUST carry the dalgona mark as its icon resource. The icon MUST come from `assets/brand/dalgona.svg` and `assets/brand/dalgona-small.svg`, and the SVG decoder and rasterizer in `internal/dalgona/gui/figure` MUST render it. The resource tool MUST be `github.com/tc-hib/go-winres`, pinned as a `tool` in `go.mod`. A build MUST NOT need ImageMagick or another image tool outside the module.

## Scope

`internal/dalgona/gui/cmd/winicon` renders the mark at 16, 20, 24, 32, 40, 48, 64, and 256 pixels and writes one ICO file of PNG images. A side below 24 pixels uses `dalgona-small.svg`, as [DESIGN.md](../../../DESIGN.md#product-marks) requires. Two `go:generate` lines in `cmd/dalgona-gui/main.go` write `dalgona.ico`, then `rsrc_windows_amd64.syso` and `rsrc_windows_arm64.syso` with `go tool go-winres simply --manifest none`. The Go linker links each `.syso` file only into its Windows target. The resource holds no manifest and no version block, because Gio sets the DPI awareness of its thread at run time.

The generated files are build outputs, like `internal/dalgona/webui/dist`. `.gitignore` lists them, and Git does not track them. `deploy/desktop/package-windows.ps1` and `just desktop-build` on Windows run `go generate -tags gui ./cmd/dalgona-gui` before they build. The output is the same for the same mark and the same pins.

## Enforcement

`internal/dalgona/gui/cmd/winicon/main_test.go` decodes the ICO directory and each PNG image. It checks each side, plane and bit counts, a clear corner, and the opaque `#DA702C` face at 256 pixels. It also checks the small mark below 24 pixels and refusal of any side outside 1 to 256. `deploy/desktop/package-windows.ps1` extracts the resources of the built `dalgona-gui.exe` with `go tool go-winres extract`. It fails when the executable has no icon. `TestDependencyTableMatchesGoMod` in `internal/pingate` fails when the tool has no row in [dependencies.md](dependencies.md). `just test` runs the Go tests.

## Rejected alternatives

- ImageMagick on the build runner. It lost because `go.mod` cannot pin a runner image tool, so two runners can make two icons.
- `github.com/akavel/rsrc`. It lost because its last release, v0.10.2, is from 2021-03-12, and go-winres v0.3.3 is from 2023-10-13.
- A new rasterizer module. It lost because `internal/dalgona/gui/figure` already decodes and rasterizes the mark.
- A checked-in `.ico` and `.syso`. It lost because the repository checks in no generated build output, and a checked-in copy can drift from the SVG mark.
