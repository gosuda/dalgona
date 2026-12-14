# herdr reporting

## Invariant

`cmd/internal/herdr` MUST wrap both products' interactive backends through `app.TUIOptions` hooks. It MUST NOT import a dalgona battery.

## Scope

`cmd/dal` and `cmd/dalgona` report their own status and resume command. Only `dalgona` MAY open subagent panes. Headless runs MUST NOT report. See [herdr integration](../spec/herdr.md).

## Enforcement

In [.golangci.yml](../../../.golangci.yml), the `clients` depguard rule bars the reporter from importing core handlers. `product-boundary` bars `cmd/dal` from importing `internal/dalgona` directly. `go list -deps ./cmd/dal` MUST show no `internal/dalgona` package.

`TestDalReportsItsOwnIdentityAndResumeCommand` and `TestDalgonaReportsLocalRemoteChildAndReleaseArgv` check each product's reporting arguments.
