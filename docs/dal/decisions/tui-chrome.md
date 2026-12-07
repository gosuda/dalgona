# Terminal chrome

## Invariant

The terminal panels MUST use one frame, one hint format, and one selection treatment. A panel title uses sentence case. Each body row starts after the rail and a marker slot of 2 cells. The selected row puts `●` in that slot, so a label keeps its column. A list shows its details in one column. A hint row writes the key, then the action, and joins the hints with ` · `. It names keys as the Keys table of [tui.md](../spec/tui.md#keys-and-commands) does.

## Scope

The rules apply to the list, confirm, settings, login, help, and machine panels, the question card, the command and file palettes, and the review footer. The approval card keeps its two action rows, `[y] accept  [a] accept for session` and `[n] decline  [esc] cancel and interrupt`, because `[y] accept` carries the point. The welcome entry is one row, because the composer placeholder shows the key hint. [DESIGN.md](../../../DESIGN.md#terminal-panels) and [tui.md](../spec/tui.md#panels) hold the rules.

## Enforcement

`internal/dal/tui/chrome_test.go` checks the label column of the question card, the detail column of lists and login providers, the hint names, the help wrap, the empty palette row, the panel titles, and the welcome row. `just test` runs the Go tests.

## Rejected alternatives

- Hide the command palette when no command matches. It lost because the dock keeps its height while the user types, and `TestPopupSteady` pins that height.
- Wrap a hint row that does not fit the window. It lost because the wrap takes body rows that the confirm and login panels need in a small window.
- Name the retry countdown key `Esc stops`. It lost because the web client, the native client, and [providers.md](../spec/providers.md) share the text `esc stops`.
- Keep the turn id out of the turn lists. It lost because two turns with the same preview are otherwise the same row.
