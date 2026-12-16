# Agent instructions for [dal and dalgona](README.md)

## Core philosophy

- Pick one answer per decision and add no option to avoid the choice. [Steve Jobs]
- Name the user task before adding a feature, command, or layer. [Steve Jobs]
- Never remove a control, label, state, check, or error path the user needs and call it minimal. [Steve Jobs]
- Make a feature work from start to finish with its defaults before adding the next one. [Steve Jobs]

## Design

- Each visible element serves the user task. [Dieter Rams]
- Leave space empty and never hide what the user needs to act. [Kenya Hara]
- Follow [DESIGN.md](DESIGN.md) for interface changes. Keep finished terminal rows immutable and keep the bottom dock height fixed. [Dieter Rams, Kenya Hara]
- Pair every visual state mark with status words, and show no raw token counts in top headers.
- Use no exclamation marks or moon puns in errors or status text. Place at most one moon visual mark on a surface.

## Contracts

- Always use the latest stable Go release for binaries, tests, and libraries. Before Go work, compare [Go releases](https://go.dev/dl/?mode=json), `go version`, and the `go` directive in [go.mod](go.mod). If they differ, update the toolchain, module minimum, and [dependency record](docs/dal/decisions/dependencies.md) together. Do not use a separate `toolchain` directive or a preview release.
- Run `just verify` from [justfile](justfile) before every commit.
- `just verify` runs headless checks only. When you change `cmd/dalgona-gui` or `internal/dalgona/gui`, also run `just desktop-check` (or `just desktop-check-static` without a display server, setting `PKG_CONFIG=/usr/bin/pkg-config` on Linux if `pkg-config` is shadowed). `cmd/dal` and `cmd/dalgona` MUST NOT import `gioui.org`.
- Keep the package boundaries in [.golangci.yml](.golangci.yml): `internal/dal`, `llm`, and `cmd/dal` MUST NOT import `internal/dalgona`. Add a decision in the [decision index](docs/README.md#decisions) in the same commit for any new cross-boundary import.
- Never delete a file in `docs/dal/decisions` or `docs/dalgona/decisions`. Mark a replaced decision in place with `Superseded by [<title>](<file>.md) on <YYYY-MM-DD>.` and move its index entry to the bottom with `(superseded)`.
- Update [dependencies.md](docs/dal/decisions/dependencies.md) in the same commit whenever [go.mod](go.mod) changes (`internal/pingate`). Use `encoding/json/jsontext` for wire, journal, and hot-path JSON, `encoding/json/v2` only for cold config data, `protowire` for Protobuf, and HTTP or streaming codecs instead of provider SDKs.
- Write no prose comments in `.go`, `.ts`, `.js`, `.mjs`, `.cjs`, `.jsx`, `.tsx`, `.svelte`, or `.py` files, and no non-Go directive comments (`@ts-expect-error`, `biome-ignore`, `svelte-ignore`, `noqa`) (`internal/commentgate`). Keep only Go `//go:build`, `//go:embed`, `//go:generate`, `//nolint:<linters> // <reason>`, one contiguous cgo preamble (`// #cgo`, `// #include`) directly above `import "C"`, and license-required legal notices registered in `internal/commentgate/commentgate_test.go`.
- Migrate all callers in the same change when replacing code. Leave no compatibility shims, unused exports, commented-out code, or `TODO`, `FIXME`, `XXX`, or `HACK` markers.
- Update the matching topic in the [specification index](docs/README.md#specifications) in the same commit as any behavior change. In `docs/dal/spec` and `docs/dalgona/spec`, keep prose sentences at most 25 words and numbered steps at most 20 words, with no semicolons outside code, no em-dashes, and no lowercase `should` (`just spec-style`, requires `uv` and Python 3.15).
- Use relative Markdown links with valid `#heading` fragments (`just docs-links`). In user-facing text and new specifications, write `thread` (not `session`), `thread grant` (not `session grant`), `thinking` in UI vs `reasoning` on wire and config, and `interrupt` for stopping a turn (`cancel` is approval-only).
- Keep the journal append-only under [journal.md](docs/dal/spec/journal.md) and classify pending calls on restart under [recovery.md](docs/dal/spec/recovery.md). Keep damaged threads read-only and never rerun an unknown command outcome as unexecuted.
- Mask raw secrets and `AGENTS.md` or `CLAUDE.md` snapshots before blob or journal storage under [secrets.md](docs/dal/spec/secrets.md). Never describe the local harness sandbox as a hostile-code security boundary under [sandbox.md](docs/dal/spec/sandbox.md).
- Follow [the shared contract](docs/dal/spec/hashline/hashline-common-v1.md), [Light](docs/dal/spec/hashline/hashline-light-v1.md), [Enhanced](docs/dal/spec/hashline/hashline-enhanced-v1.md), and [conformance](docs/dal/spec/hashline/hashline-conformance-v1.md) for any Hashline profile change (`just hashline-model`).
- Prove each new test with an uncommitted mutation probe: inject the defect, watch the test fail, then restore the code. Never use source-text assertions or saved-output pins as behavioral proof (`internal/commentgate` and `internal/pingate` detect drift only). Use [CONTRIBUTE.md](CONTRIBUTE.md) for live-debug harnesses (`just live-up-dal`, `just live-up-dalgona`) and [REVIEW.md](REVIEW.md) for defect reports.
- Keep one concern per commit for [go.mod](go.mod), use the global git identity only, and add no agent trailers. Write plans, documentation, commit messages, and code changes in English. A task never authorizes `git push`, publication, deployment, credential transfer, or cloud resource deletion without separate approval.
