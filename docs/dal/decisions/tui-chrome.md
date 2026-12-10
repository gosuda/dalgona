# Terminal chrome

## Invariant

The terminal panels MUST use one rounded frame (`╭─ `, `│`, `╰─ `), one responsive width cap of 78 cells, one hint format, and one selection treatment. A faint horizontal hairline (`─`) separates the transcript from the dock when height allows and drops first on short viewports. A panel title uses sentence case and right-aligns a dim `i/n` position counter on the same row for scrollable panels. Each body row starts after the rail and a marker slot of 2 cells. The selected row puts `●` in that slot, so a label keeps its column. A list shows its details in one column. A hint row writes the key, then the action, and joins the hints with ` · `. It names keys as the Keys table of [tui.md](../spec/tui.md#keys-and-commands) does.

## Scope

The rules apply to the list, confirm, settings, login, help, and machine panels, the question card, the command and file palettes, and the review footer. The review footer also right-aligns `i/n` when space permits. All frame, rail, hairline, and counter rendering lives in `internal/dal/tui/panels.go`. The approval card keeps its two action rows, `[y] accept  [a] accept for session` and `[n] decline  [esc] cancel  [tab] steer`. During the 500 ms arming window it shows dim `[y] accept · arming…` with no fill before flipping to point-filled `[y] accept`. The welcome entry is one row, because the composer placeholder shows the key hint. [DESIGN.md](../../../DESIGN.md#terminal-panels) and [tui.md](../spec/tui.md#panels) hold the rules.

## Enforcement

`internal/dal/tui/chrome_test.go`, `internal/dal/tui/design_drift_test.go`, `internal/dal/tui/panel_narrow_test.go`, `internal/dal/tui/dock_test.go`, `internal/dal/tui/width_profile_test.go`, and `internal/dal/tui/approval_arm_steer_test.go` verify this contract. They check rounded rails, dynamic cell width under `RUNEWIDTH_EASTASIAN=1`, responsive `<= 78` width across wide (`120x36`), standard (`80x24`), and narrow (`60x24`) terminals, dock hairline placement and drop order, scroll counters, the 500 ms `arming…` cue, and code/diff/command contrast without background fills. `just test` runs the Go tests.

## Rejected alternatives

- Keep a rigid 56-cell panel cap. It lost because long model IDs, file paths, and sign-in URLs clipped needlessly on standard 80-column and wide terminals while responsive `<= 78` still shrinks cleanly to narrow viewports.
- Add a legacy square-rail configuration flag. It lost because one clean rounded rail (`╭─ `, `│`, `╰─ `) measured with the active width profile works across terminals without extra options.
- Hide the command palette when no command matches. It lost because the dock keeps its height while the user types, and `TestPopupSteady` pins that height.
- Wrap a hint row that does not fit the window. It lost because the wrap takes body rows that the confirm and login panels need in a small window.
- Name the retry countdown key `Esc stops`. It lost because the web client, the native client, and [providers.md](../spec/providers.md) share the text `esc stops`.
- Keep the turn id out of the turn lists. It lost because two turns with the same preview are otherwise the same row.
