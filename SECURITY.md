# Security policy

## Reporting a vulnerability

Report suspected security vulnerabilities through [GitHub Private Vulnerability Reporting](https://github.com/gosuda/dalgona/security/advisories/new). Do not open a public issue or pull request for an undisclosed vulnerability.

Include the following details so maintainers can reproduce and verify the issue:

- Product and build (`dal --version`, `dalgona --version`, or commit hash)
- Operating system, architecture, and deployment mode (local terminal, daemon, web UI, desktop app, remote runner, or Cloudflare relay)
- Minimal reproduction steps or proof of concept
- Affected boundary and expected impact

## Supported versions

`dal` and `dalgona` do not yet publish tagged release lines. Security fixes land on the `main` branch (`go install github.com/gosuda/dalgona/cmd/dal@latest` and `cmd/dalgona@latest`, or pinned `@<commit-hash>`).

## Security boundaries

In-scope security surfaces:

- Secret masking bypasses that leak credentials or matched secrets into model input, journals, RPC logs, or diagnostic bundles ([secrets.md](docs/dal/spec/secrets.md))
- Credential or token leakage in auth storage or OAuth flows
- Exec-server workspace path-containment escapes or unauthorized file metadata access ([exec-server.md](docs/dal/spec/exec-server.md))
- Approval-gate bypasses where a static refusal reaches execution or an advisor note approves an action ([approvals.md](docs/dal/spec/approvals.md))
- Remote daemon, bridge, or web UI authentication and authorization bypasses ([web.md](docs/dalgona/spec/web.md))

Out of scope by design:

- Treating the local harness sandbox as a hostile-code security boundary. As specified in [sandbox.md](docs/dal/spec/sandbox.md) and [REVIEW.md](REVIEW.md), the local harness sandbox only limits accidental writes outside declared roots. Use a container, microVM, or remote runner box when you need outer isolation.
