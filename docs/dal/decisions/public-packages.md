# Public packages

## Invariant

A package MUST be public only when a named outside consumer must name its types. The consumer is dalbang (`gosuda.org/dalbang`). It must drive the provider adapters and name their request, message, and stream types. To run those adapters against the scripted server, its tests must name the `Script` and `Options` types of `llmstub`. dalbang imports none of these packages yet.

Public packages MUST live under `dal/` or `llmstub/` in this module. The repository MUST NOT add a nested `go.mod`. The public packages are `dal/model`, its adapters `dal/model/openai`, `dal/model/anthropic`, and `dal/model/chatcompat`, and the scripted server `llmstub` with its command. The provider siblings `antigravity`, `chatgpt`, `connectwire`, `copilot`, `cursor`, `devin`, `fallback`, `google`, and `zai` MUST stay under `internal/dal/model` and import `dal/model`.

A public package MUST keep every import boundary it had while internal. Public `dal/` MUST NOT import `internal/dalgona`. [llmstub test support](llmstub-test-support.md) keeps `llmstub` free of module imports. A move MUST rewrite every importer. The old path MUST NOT keep an alias or a forwarding package. A move MUST NOT add an exported symbol.

A public package MAY import an internal package of this module. `dal/model` imports `internal/dal/failure`. An outside module reads `ProviderPanic.Frames` but cannot name its element type `failure.Frame`.

A move changes the module-relative file of each moved frame, so it changes the failure fingerprints once. An issue filed before the move does not dedupe with the same failure after it.

## Scope

This decision covers `dal/model`, `dal/model/openai`, `dal/model/anthropic`, `dal/model/chatcompat`, `llmstub`, their importers, the depguard rules in `.golangci.yml` that name them, and `moduleDirs` in `internal/dal/failure/failure.go`. [Two products](two-products.md) keeps the product boundary. [Failures](../spec/failures.md) defines the fingerprint.

## Enforcement

The `core` rule matches `**/dal/model/**`, which covers the public packages and the internal siblings. The `product-boundary` rule matches `**/dal/model/**` and rejects `internal/dalgona`. The `clients` rule rejects `github.com/gosuda/dalgona/dal/` beside the internal core packages. Each rule that rejects `github.com/gosuda/dalgona/internal/` also rejects `github.com/gosuda/dalgona/dal/` and `github.com/gosuda/dalgona/llmstub$`, so a leaf or wire package cannot reach the moved packages. `just lint` runs these rules.

`moduleDirs` lists `dal/` and `llmstub/`, so a relative frame file under them stays module-relative. An absolute frame file is module-relative only under the module root of the build, so a `dal` or `llmstub` folder outside the checkout maps to `[external]/`. `TestModuleFilesKeepRelativePath` in `internal/dal/failure` walks every module file and fails when a file under `dal/` or `llmstub/` maps to `std/` or `[external]/`. `TestOutsideFilesMapToExternalBase` fails when an outside file with a `dal`, `llmstub`, `cmd`, or `assets` folder keeps its folders. `go list -deps ./cmd/dal` MUST show no `internal/dalgona` package.

## Rejected alternatives

- A nested module for the public packages. It lost because it splits one version and one gate across two modules.
- Forwarding packages at the old internal paths. It lost because each forwarder is a second name for one type that every caller must keep in step.
- Moving `internal/dal/failure` and `internal/dal/secrets` with the model. It lost because the public packages compile against them as internal imports, and a package is public only when the consumer must name its types.