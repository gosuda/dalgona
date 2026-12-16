# Client state words

## Invariant

[DESIGN.md](../../../DESIGN.md) defines the state words. A client MUST distinguish a question from a request for approval. Missing information MUST NOT imply that a thread is ready or that an operation succeeded.

`internal/uilanguage` MUST contain only presentation facts. Its production files MUST NOT import other packages.
The terminal and desktop clients MAY import this exact package. The exception does not include subpackages.
Each client maps events to display states. A display word MUST NOT determine an action or permission.

## Scope

The Go clients use state IDs and waiting reasons directly. The browser labels still come from `web/src/lib/language.generated.ts`, supplied by the state table. The browser retains its event aliases, time formatting, and local names for plan steps and advisors. Changing a label does not change the wire protocol.

## Enforcement

Run `go generate ./internal/driftgate` after changing the table. `just driftgate` checks the generated file, state keys, ink roles, and state words against the design table. The browser tests exercise missing and unknown child status, both waiting reasons, and selection of a child thread. The import rules in [.golangci.yml](../../../.golangci.yml) keep the dictionary independent and prohibit direct provider imports from both Go clients.

## Rejected alternatives

- A hand-edited browser dictionary can drift from the state table.
- Treating an unknown child as idle claims the user can send it work without evidence.
