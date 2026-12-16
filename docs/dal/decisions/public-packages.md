# Public packages

## Invariant

A package MUST be public only when a named outside consumer needs its exported types. The named consumer is dalbang (`gosuda.org/dalbang`). It drives the provider adapters and references their request, message, and stream types. Its tests reference the `Script` and `Options` types of `llmstub` to run those adapters against the scripted server. dalbang does not import these packages yet.

Public packages MUST live under `llm/` or `llmstub/` in this module. The repository MUST NOT add a nested `go.mod`. The public packages are `llm` (Go package `model`), its adapters `llm/openai`, `llm/anthropic`, and `llm/chatcompat`, and the scripted server `llmstub` with its command. The provider siblings `antigravity`, `chatgpt`, `connectwire`, `copilot`, `cursor`, `devin`, `fallback`, `google`, and `zai` MUST stay under `internal/dal/model` and import `llm`.

A public package MUST keep every import boundary it held while internal. Public `llm/` MUST NOT import `internal/dalgona`. [llmstub test support](llmstub-test-support.md) keeps `llmstub` free of module imports. A move MUST rewrite every importer. The old path MUST NOT keep an alias or a forwarding package. A move MUST NOT add an exported symbol.

A public package MAY import an internal package of this module. `llm` imports `internal/dal/failure`. An outside module reads `ProviderPanic.Frames` without naming its element type `failure.Frame`.

A move changes the module-relative path of each moved frame, so failure fingerprints change once. Issues filed before the move do not deduplicate with the same failure after the move.

## Scope

This decision covers `llm`, `llm/openai`, `llm/anthropic`, `llm/chatcompat`, `llmstub`, their importers, the depguard rules in `.golangci.yml` that name them, and `moduleDirs` in `internal/dal/failure/failure.go`. [Two products](two-products.md) enforces the product boundary. [Failures](../spec/failures.md) defines the fingerprint.

## Enforcement

The `core` rule matches `**/llm/**` and `**/internal/dal/model/**`, covering the public packages and their internal siblings. The `product-boundary` rule matches `**/llm/**` and rejects `internal/dalgona`. The `clients` and `lifecycle-client` rules reject `llm`, its adapters, and `internal/dal/model`. Each rule that rejects `github.com/gosuda/dalgona/internal/` also rejects `github.com/gosuda/dalgona/llm` and `github.com/gosuda/dalgona/llmstub$`, so no leaf or wire package can import the public packages. `just lint` enforces these rules.

`moduleDirs` lists `llm/` and `llmstub/`, keeping relative frame files under them module-relative. An absolute frame file stays module-relative only under the build root, so an `llm` or `llmstub` directory outside the checkout maps to `[external]/`. `TestModuleFilesKeepRelativePath` in `internal/dal/failure` walks every module file and fails if a file under `llm/` or `llmstub/` maps to `std/` or `[external]/`. `TestOutsideFilesMapToExternalBase` fails if an outside file with an `llm`, `llmstub`, `cmd`, or `assets` directory keeps those directories. `go list -deps ./cmd/dal` MUST list zero `internal/dalgona` packages.

## Rejected alternatives

- A nested module for the public packages: splits one version and one verification gate across two modules.
- Forwarding packages at the old internal paths: adds a second name for one type that every caller must keep aligned.
- Moving `internal/dal/failure` and `internal/dal/secrets` with the model: public packages compile against them as internal imports, and a package becomes public only when an outside consumer needs its types.
