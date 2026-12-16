# Client state words

## Invariant

[DESIGN.md](../../../DESIGN.md) defines the state words. A client MUST distinguish a question from a request for approval. Missing information MUST NOT imply that a thread is ready or that an operation succeeded.

`internal/uilanguage` MUST contain only presentation facts. It MUST NOT import transport, policy, or rendering packages. Each client maps its own events to these facts. A word MUST NOT determine an action or permission.

## Scope

The state table supplies the browser labels in `web/src/lib/language.generated.ts`. The browser retains its event aliases, time formatting, and local names for plan steps and advisors. Changing a label does not change the wire protocol.

## Enforcement

Run `go generate ./internal/driftgate` after changing the table. `just driftgate` checks the generated file, state keys, ink roles, and state words against the design table. The browser tests exercise missing and unknown child status, both waiting reasons, and selection of a child thread.

## Rejected alternatives

- A hand-edited browser dictionary can drift from the state table.
- Treating an unknown child as idle claims the user can send it work without evidence.
