# TUI

The TUI is a protocol client. It MUST import only `internal/dal/rpc`, `internal/dal/textinput`, and `internal/dal/diagram` from this module, as [the input text decision](../decisions/text-input.md) and [the diagram package decision](../decisions/diagram-package.md) record.

Text input MUST follow [input-text.md](input-text.md).
That contract defines required changes, including text preservation, grapheme editing, limits, and the distinction between input and display.
The TUI applies field policy, grapheme boundaries, the answer quota, and eligibility checks through `internal/dal/textinput`.
These requirements do not assert that the existing TUI already conforms.

## Entry point

`Run(ctx, open, opts)` calls `open` with the handlers for phase changes, notifications, and server requests. `open` returns the set of machines. `Run` dials no connection. The TUI connects the initial machine when the program starts. For `dal`, `Local(dial)` gives a set that holds one machine, `local`. To connect that machine, the set calls `dial` and gives the result to `rpc.Dial(ctx, conn, handler)`. `rpc.Dial` takes a context as its first argument. Cancelling it ends the handler and request contexts that the client derives from it. `Local` dials with `rpc.WithOrderedRequests`, so the RPC client delivers notifications and server requests in arrival order. The TUI gives a server request to the program and then calls `rpc.Delivered`. Only then does the RPC client dispatch the next message. The dispatch queue holds 256 messages. When the queue is full, the client stops reading, and the server merges the deltas that wait for that client. Each message goes to the Bubble Tea program as one message, and the program takes one message at a time. When the server closes the connection, the client MUST deliver each message that it read before the TUI shows the loss. The program MUST draw at most 60 frames each second, however fast messages arrive.

`Options` fields:

- `OnStatus func(Status)`: called after each state change and each applied notification. `Status` holds `Endpoint`, `Remote`, `State`, `Seq`, and `ThreadID`. `Endpoint` is the identifier of the machine. `Remote` is the name of a remote machine, and it is empty for a local machine. `Seq` is the highest `seq` seen in `thread/status/changed` for the current thread. That `seq` is the journal sequence of the event that changed the status. `Seq` resets to 0 when the TUI's thread changes, because each thread has its own journal.
- `OnChildSpawned func(childID, cwd string)`: called once for each `dalgona/thread/childSpawned {threadId, childId, cwd}` whose `threadId` is the TUI's thread.
- `Input` and `Output` are terminal streams. Empty fields use the process terminal.
- `ThreadID`: when set, startup calls `thread/resume` with turns included. When empty, startup calls `thread/start`.
- `Latest`: when set, startup calls `thread/list` with limit 1 and resumes that thread. With no earlier thread, the TUI MUST show `No earlier thread on this machine; use /new to start one` and MUST start no thread.
- `InitialMachine`: the identifier of the machine that the TUI selects when it starts. When empty, the TUI selects the first machine of the set. `ThreadID`, `Latest`, `Model`, `Approval`, and `Sandbox` apply only to this machine.
- `Model`, `Approval`, `Sandbox`: option values for `thread/start`, `turn/start`, and the status band. An empty model omits `model` from `thread/start`, and the band then shows the model that the server reports. A model chosen with `/model` is sent as `model` on the next `turn/start`, and it applies to that turn and later turns of the thread. Without `--approval`, the TUI MUST omit `approvalPolicy` from `thread/start`, so the configured approval applies. Before a thread opens, the band MUST show the explicit approval mode or the configured mode when no override exists. The status band MUST show the approval that the server reports for the thread. The sandbox default is `workspace-write`. `/sandbox [mode]` changes the active thread via `turn/start` `sandboxPolicy` without changing `settings.toml`. Approval `yolo` MUST show effective sandbox `off` without replacing the requested mode. `Shift+Tab` MUST preserve the requested sandbox, including explicit `off`. When a resumed thread reports effective `off`, `turn/start` MUST omit `sandboxPolicy` to inherit the active path's choice. After the first accepted `ask` or `auto` turn, the TUI MUST refresh that inherited status with `thread/read`. `thread/start` maps approval `yolo` to `never`, `ask` to `untrusted`, and `auto` to `on-request`. It maps sandbox `off` to `danger-full-access`, `read-only` to `read-only`, and `workspace-write` to `workspace-write`.
- `Cwd`: the client working directory. Every `thread/start` on a local machine MUST send it as `cwd`.
- `ExplicitCwd`: set when the user gave `-C`. A `thread/start` on a remote machine MUST send `Cwd` only when `ExplicitCwd` is set on the initial machine.
- `Width`, `Height`: the terminal size when the output is not a terminal. Both MUST be positive to apply.

The `dal` and `dalgona` commands MUST NOT start the interface when stdout is not a terminal. They MUST print `<product>: the interactive interface needs a terminal on stdout; use -p <prompt> for one turn` as one line on stderr, and MUST exit with status 1. The refusal MUST write nothing to stdout. The check MUST run before the commands call `open`. The commands MUST NOT dial a connection before the refusal. They MUST NOT send a request before the refusal. A dial error or a `-c` error MUST NOT replace the refusal.

Startup runs these requests in order: `initialize` with client name `dalgona`, the `initialized` notification, `dalgona/settings/read`, `dalgona/keywords/list` (once per connection), `model/list`, then the thread open call. When `icons` is `auto` under kitty, the client also sends the terminal query named in Icons. `Run` returns nil when the user quits or `ctx` ends. On return, `Run` MUST close the set of machines, and the set closes each RPC connection.

When startup `initialize` succeeds, the client MUST immediately print one welcome row showing the product, version and working directory. The row MUST include the model only if a concrete model is already known. It MUST NOT substitute a role name such as `default`. Connecting another machine MUST NOT print another welcome row. On startup failure, the client MUST report the error. The welcome row does not repeat the key hint, because the composer placeholder shows it. A home directory MUST show as `~`. The welcome row MUST use only bold and dim text. When `initialize` fails, the client MUST print the welcome entry as one row with the error. Quit MUST print one exit row. The exit row MUST name the thread and the `--resume` command, or say that no thread was started. The client MUST print the exit row before it returns `tea.Quit`, unless the window height is 0. While the client leaves, the view MUST be one blank row.
The welcome row MUST fit the terminal width minus one cell. A shortened directory MUST start with `...` and retain its trailing components. The client MUST omit separators for absent fields.

The welcome surface MAY show one [trademark logo](#trademark-logo). Image detection MUST read only the terminal environment. `TMUX`, `STY`, an empty `TERM` or `TERM=dumb` disables graphics. A `TERM` naming kitty or ghostty, `KITTY_WINDOW_ID` or `WEZTERM_PANE` selects kitty graphics. Otherwise `TERM_PROGRAM=iTerm.app` or `ITERM_SESSION_ID` selects iTerm2 inline images. Other environments MUST show only the text mark.

## Screen

The TUI MUST run inline, except for the review. The review is the only view that MUST use the alternate screen. A completed item MUST print once to scrollback with `tea.Println`. Completed assistant text MUST render as Markdown through Glamour.

Before invoking Glamour, the terminal MUST limit combined quote and list nesting to 32 levels per line. Each marker MUST count once, plus one level per two preceding indentation spaces. Each tab MUST count as four spaces. The terminal MUST show over-limit blank-line-delimited blocks as sanitized literal text and render neighboring blocks normally.

Streamed text MUST print each final block once, and the live row MUST show one tail row. The live tail MUST keep the newest 64 KiB of stream text, cut on a UTF-8 boundary. It MUST show the last line of that tail. An incomplete trailing terminal control sequence MUST stay in at most 4 KiB of pending state until its terminator, and MUST NOT reach visible text. Text after the terminator MUST show.

A block MUST stay mutable until sealed. A seal fixes its source and its place in print order.
The client MUST NOT dispatch a diagram before its closing fence.
A pending diagram MUST hold later rows without printing a placeholder.
On failure the client MUST print the source in the same position.
A resize MUST fit unprinted rows to the new width without rewriting scrollback.

When the clients adopt a tagged Marksani release, the live tail MUST follow these rules.
Closing a line MAY retract tentative text, but MUST preserve the reading anchor and sealed rows.
Mark only `Medium` and `Unsure` previews as uncertain. Remove this mark at seal.
A pending status MUST describe unfinished work separately from uncertainty.

| Pending construct | Mutable tail |
|---|---|
| Link or image | Show the inert label or alternative text. Only a validated, authored destination MAY activate. |
| Formula | Show source with pending status. Typesetting MUST wait for real closure. |
| Open fence | Show live code. Restore a tentative closer as text if later bytes disprove it. |
| Diagram | Show code without starting a renderer. Graphical clients MUST reserve the figure space through success or fallback. |
| Partial underline | Keep the preceding paragraph provisional and the marker visible until the line closes. |
| Missing table separator | Show a tentative table only with structural evidence. Withdraw it when a later line disproves it. |
| Unsure | Show escaped source. Never infer an action. |

The dock holds, from the top, an optional faint hairline, the composer, an open panel, the live row, and the status band. The live row MUST be one row. From the left, fixed fields show the state tag, optional diagnostic, elapsed time, running calls, plan progress, and queued count. One space MUST separate each field after the elapsed time from the field before it. Free text MUST fit the cells left after the fixed fields, without cutting those fields. Its free text shows the hint, else the settings error. Otherwise it shows the rate-limit countdown while a retry wait runs, else the notice, else the activity.

While a key hint shows, it MUST cover the calls, plan and queued cells, and the counts MUST return when the hint ends.

A key hint, a settings error, a rate-limit countdown, a notice, and a wait for an approval or an answer are messages.
While the fields exceed the window width, the queued, plan and calls fields MUST drop, in that order.
When the free text would have fewer than 22 cells, every blank field after the last field with text MUST give it its cells.
A blank tag and a blank elapsed time MUST give their cells too.
A field with text that fits MUST keep its cells and its place under any free text that is not a message.
A message MUST cover the queued, plan and calls fields, in that order, until the free text has 22 cells.
A key hint MUST also cover the tag and the elapsed time when they leave it fewer than 22 cells.
One space MUST separate the free text from the last field, unless that field ends in a blank cell.
The space MUST go when 3 cells of the text would not fit after it.
For a key hint, the space MUST go when the whole hint would not fit after it.
A cut free text of fewer than 3 cells MUST show one `.` for each cell.

The activity MUST come from queued asks, an open decision, or a waiting thread status first.
Otherwise it MUST show the retry countdown, then a running tool call.
When the live row shows a decision before expiry, only the state tag MUST say `Waiting`.
With or without a local card, the activity for an unanswered request MUST read `needs approval` or `needs an answer`, as applicable.
A waiting thread status alone MUST NOT open a card.
With no running tool call, the activity MUST be the first plan step that is in progress, else the first pending plan step.
The plan step text MUST be the first line of the step after the sanitizer runs.
The client MUST NOT remove leading numbering from the step text.
With no step to show, the activity MUST be the tail of the streaming item, else `Thinking` or `Writing`.

The composer shows `› ` in the thread hue, then the typed text. The terminal cursor marks the insertion point. When the composer is empty, the placeholder `Send a prompt · / commands · ? keys` follows the prompt in dim text. The placeholder never shows a keyword mark.

States are `idle`, `running`, `awaiting approval`, `awaiting input`, `interrupted`, `failed`, `unknown`, and `disconnected`. Each state MUST appear as text. Color MUST NOT be the only signal. Live text MUST be cut to one row, and a cut text MUST end with `...`, except where fewer than 3 cells remain. At 40 columns no line may exceed 39 cells.

The state words are `Working`, `Waiting`, `Stopped`, `Failed`, `Offline`, `Ready`, `Unknown`, and `Done`. `running` shows `Working`, `awaiting approval` and `awaiting input` show `Waiting`, and `interrupted` shows `Stopped`. `disconnected` shows `Offline`. `idle` shows `Ready`, or `Done` after a completed turn. An idle live row MUST show its state in `dim` unless a diagnostic replaces it.
A confirmed completion MUST show `Done` in the live row and window title even when the duration is zero or absent. The state tag starts at cell zero and its word starts at cell two.
The client MUST show one diagnostic when applicable, in priority order: `High context · 85%+`, `Stuck · <n> fails`, then `Verified`.
A diagnostic replaces the idle word or follows the ten-cell activity tag and one space in a twenty-cell field.
When both cannot fit, the diagnostic MUST take the tag position.
Hints MUST NOT cover a diagnostic.

A notice or a settings error cut in the live row MUST also print once as a row with its full text. That row MUST be bold in the failed-text role for an error notice and a settings error. A notice that a hint, a settings error or a retry wait covers MUST print only once it shows and is cut.

A thread status object maps to a state. `active` with the flag `waitingOnApproval` gives `awaiting approval`. `active` with the flag `waitingOnUserInput` gives `awaiting input`. Any other `active` gives `running`. `systemError` gives `failed`. `idle` and `notLoaded` give `idle`. A turn status maps as follows: `inProgress` gives `running`, `interrupted` gives `interrupted`, `failed` gives `failed`, and `completed` gives `idle`. The `/resume` list panel shows each thread's mapped state. A missing or unrecognized thread or turn status MUST map to `unknown` and show `Unknown`, never `Ready` or `Done`.

An active turn in a resume snapshot takes precedence over an idle or missing thread status.
Another turn's recorded completion MUST NOT hide the active turn.
An unrecognized thread update MUST NOT end a turn that the client still tracks.
An idle update for a tracked turn without an outcome MUST stop its timers and hold the queue without reporting success.
An earlier idle update MUST NOT interrupt a pending send or discard a deferred interrupt before the turn ID arrives.
An unconfirmed prompt delivery MUST keep the queue held across these updates.
A start or completion notification without a turn ID MUST report a protocol error and leave the queue intact.
A start reply without a turn ID MUST report an unknown delivery outcome and direct the user to inspect the thread.
If an unconfirmed send had a deferred interrupt, report that the interrupt was not sent.
The client MUST NOT redirect that interrupt to a later turn.
Only a confirmed completed turn with a passing verification command can show `Verified`.

The title of a `/resume` list row MUST be the thread name. For a thread with no name, the title MUST be the thread preview. For a thread with no name and no preview, the title MUST be the thread id. The row MUST show the title after the sanitizer runs, with each run of whitespace collapsed to one space. Each `/resume` list row shows a date between the title and the state. The date field is 7 cells wide and right aligned in dim text. A timestamp in the current year shows `MM-DD`. A timestamp in any other year shows `YYYY-MM`. The client captures the clock once for the whole list and converts each timestamp to that clock's location. The row reads `updatedAt` first, then `createdAt`. A missing or invalid timestamp leaves the field blank, and the state keeps its column.

An idle status that follows an interrupted or failed turn MUST keep that state until the next turn starts.

The TUI follows one thread. The first thread it sees, from a response or a notification, becomes the TUI's thread. `/new`, `/resume`, and `/fork` replace it. Notifications whose `threadId` names another thread, such as a spawned child, MUST NOT change the title, state, live items, or thread. When a `/new`, `/resume`, or `/fork` load applies, the TUI MUST keep the follow-up queue. It MUST show `<n> follow-ups moved to <title>; press Enter on an empty prompt to send the next` when that load applies and the queue holds at least one follow-up.

A `/resume` or `/fork` load of another thread MUST print a separator row, `── <title> ──`, under the key `thread:<threadId>:<n>`. A `/new` load MUST print the row `started <title>` under the same key form. Earlier items of a long thread MUST print their cut note under the key `earlier:<threadId>:<n>`. A resumed thread MUST replay at most its newest 200 items. Its cut note MUST read `<N> earlier items not shown; the replay keeps the newest 200`.

When the connection of `dal` ends, the TUI MUST enter `disconnected` and name the cause and the product to restart.
When a read from the connection failed, `<cause>` MUST be that read error.
In Dalgona, a machine that goes offline MUST enter `disconnected`, name the machine and cause, and offer `/machines` to reconnect.
A later notification MUST NOT leave `disconnected`.
A disconnected client MAY show a local thread confirmation but MUST NOT execute its action.
Before resending, the client MUST direct the user to inspect the thread with `/resume`.

## Status band

The status band is one row of fixed fields at the bottom of the dock.

The band MUST show these items in order: `machine`, `model`, `effort`, `approval`, `sandbox`, `folder`, `queue`, `agents`, `cost`, `context`, and `mark`. The left group holds `machine` through `agents` when present. Only worker counts MAY use state words in the band. The right group holds `cost`, `context`, and `mark`.

- `machine` shows the selected Dalgona machine as `<label> [<phase>]`. Dal omits this item.
- `model` shows the model name as text. The client MUST NOT hide it.
- `effort` shows one glyph for the effort rank. It is hidden when the model has fewer than two effort levels.
- `approval` shows one glyph for `ask`, `auto`, or `yolo`.
- `sandbox` shows one glyph for `read-only`, `workspace-write`, or `off`. When the harness sandbox is unavailable or in fallback, the client MUST show the `off` glyph and MUST NOT paint a confined glyph.
- `folder` shows the folder name, cut to 16 cells with `...`.
- `queue` shows `+` and the count of queued follow-ups. It is shown only when a follow-up is queued.
- The compact `agents` summary shows waiting and working counts, plus failures when nonzero. Hide it when all counts are zero.
  At 80 columns or more, show Working, Waiting and Failed in order if all three fit.
  Use three cells per count, including zero. Show `99+` for larger counts.
- `cost` shows the thread cost in US dollars, with no glyph. It is shown only when `tokenUsage.costUsdMicros` is present.
- `context` shows the percent of the context window in use. In `nerd` mode, a moon gauge comes before the percent.
- `mark` shows the product name.

When space permits, label approval, sandbox, queue and context values.
Use `ask`, `auto` or `yolo` for approval and `read-only`, `workspace` or `off` for the actual sandbox.
Keep the `outer` indicator. Use `+2 queued` and `Context 14%` as spacing examples.
Drop optional labels before dropping fields.
Reserve the widest eligible effort slot while the current turn awaits its effort.
A model without effort levels MUST NOT reserve a slot.

During an active turn, the effort glyph MUST use `dalgona/turn/effort` for that thread and turn. The client MUST ignore a different thread or turn id. Before resolution, the client MUST hide the glyph. A resolved empty effort MUST hide the glyph, not use the thread default. Active resume MUST restore the optional `turnEffort`, including an empty string. Completion, interruption, failure, and thread switch MUST clear this value. When idle, the band MUST use the unchanged thread default. A model without declared effort levels MUST keep the effort item hidden.

When the effort in effect is `auto`, the `effort` item MUST show the word `auto` as text.
After a `dalgona/turn/effort` notification with `auto` true for the shown thread and turn, it MUST show `auto · ` and the glyph of the picked level.
Before a pick, and when idle, it MUST show `auto` alone.
A notification with `auto` false or missing MUST show the plain glyph.
Active resume MUST restore `turnEffortAuto` together with `turnEffort`.
The client MUST NOT store the picked level as the thread effort.
The `auto` entry MUST NOT count as a rank in the glyph index.

Resume MUST take the active turn id and `turnEffort` from the same `thread/resume` response. It MUST NOT read a second snapshot to obtain the turns. A resume result MUST NOT replace newer turn or effort notifications that the client has already applied. A `turn/start` result that changes the tracked turn and a `turn/completed` for any turn of the thread are newer turn information. Each turn that the snapshot does not show in progress MUST count as ended. When the snapshot has no turn in progress, the client MUST clear the plan field, the rate-limit wait, the retry notice, and the interrupt notice.

A resume that finds a turn in progress can miss the start of an answer in that turn. When a delta comes for an answer that the client does not hold, the client MUST NOT print blocks from the deltas of that answer. It MUST print the answer from the text of its `item/completed`, and it MUST print each block once.

During a resume request for another thread, the client MUST buffer that thread's notifications.
After it applies the snapshot, the client MUST replay those notifications in receive order.
A superseded resume response or error MUST NOT change the client.
A `thread/start` request MUST supersede an earlier `thread/resume` request.
A `thread/resume` request MUST supersede an earlier `thread/start` request.
A `thread/fork` request MUST supersede an earlier `thread/resume` request.
A `thread/resume` request MUST supersede an earlier `thread/fork` request.
A superseded `thread/start` or `thread/fork` result or error MUST NOT change the client.
The client MUST discard a queued startup open if a newer thread start, resume, or fork has begun on that machine.
If the buffer exceeds its limit, the resume MUST fail and keep the current thread.

The setting `status_hide` lists items to hide. Its default is empty. The setting MUST NOT hide `machine`, `model`, `agents`, or live diagnostics.
An attempt to hide the model MUST show `The model segment cannot be hidden.`

The percent of `context` MUST keep four cells, and the count of `queue` MUST keep three cells. The text of `cost` MUST keep seven cells, aligned to the right. A changed value MUST NOT move any other item.

If `tokenUsage.estimatedContextTokens` is present, the percent MUST use that journal estimate, including zero.
Otherwise, the percent MUST use the sum of input, cached input, cache-write, and output tokens in `tokenUsage.last`.
The next provider usage report MUST replace the estimate.

The client MUST round the cost to whole cents, half up, before it picks the form of the text. Below 100 dollars, the text MUST read `$<d>.<cc>`. From 100 dollars to below 10000 dollars, it MUST read `$<whole>`. From 10000 dollars, it MUST read `$9999+`. A partial cost MUST add `+` to the first two forms.

When the row is too narrow, the client MUST drop whole items in this order: `folder`, `queue`, `agents`, `cost`, `effort`, and `mark`. It MUST NOT drop `model`, `context`, `approval`, or `sandbox`, except as the `machine` rule below states. When those still do not fit, it MUST cut the `model` text with `...`. The `machine` item of [Machines](#machines) outranks every other item. When the row still does not fit after that cut, the client MUST show the `machine` item alone, cut to the row.

## Machines

One TUI event loop MUST own the terminal.
The Dalgona TUI MUST use the shared endpoint lifecycle owner for simultaneous machines.
Dal MUST retain its local-only client without importing Dalgona packages.
The local-only client MUST NOT offer remote onboarding controls.
The `/machines` panel MUST list configured machines and their connection states.
It MUST offer add, connect, select, disconnect, and status actions.
The `/machines` command MUST accept the display label of a machine as its name.
Machine selection MUST NOT reconnect or disconnect another machine.
An explicit remote flag MUST select the initial machine, not limit the catalog to that machine.
The Dalgona status band MUST show the local display label or `@<name>` and the connection phase, even when a thread cannot start.
An internal endpoint identifier or local home path MUST NOT replace the display label.
Local restore commands MUST use `dalgona --local --resume <id>` so a configured remote cannot redirect them.

Threads, drafts, queues, approvals, workspace paths, and terminal actions MUST retain their originating endpoint.
Every deferred operation and result MUST retain its connection generation.
Identical thread or request identifiers on different machines MUST remain distinct.
A result from another machine MUST NOT replace the visible machine's state.
Switching machines MUST preserve each machine's draft.
Disconnect MUST preserve drafts and invalidate approvals from the lost generation.
Reconnect MUST restore subscriptions without replaying a mutation whose outcome is unknown.

Machine onboarding MUST offer SSH and device pairing through the shared client owner.
SSH setup MUST show host trust, artifact, and compatibility failures without accepting host keys for the user.
Pairing MUST collect the trusted origin, machine identity, public-key pin, and separate one-use code.
Code entry MUST NOT enter slash-command history, logs, process arguments, or restored state.
The pairing consent MUST state that the device receives full access to the daemon account.
The interface MUST NOT claim that revocation reverses prior actions or removes access created through other means.
Cancel MUST close the setup attempt without closing another machine or stopping a shared daemon.
Escape MUST cancel the setup context and show `Canceling setup…` until the attempt returns.
A late successful save MUST refresh the catalog without selecting the saved machine or starting another connection.
The result MUST report remote effects whose outcome is unknown.

## Icons

The setting `icons` accepts `auto`, `unicode`, `nerd` and `ascii`. Its default is `auto`.
Use ASCII for `ascii`, `TERM=linux`, `TERM=dumb` or a non-UTF-8 locale before any font probe.
Read the first nonempty value of `LC_ALL`, `LC_CTYPE` and `LANG`, in that order.
In ASCII, use `1 2 3 4` for effort, `? A !` for approval and `R W X` for sandbox.
Use `/` for the folder and `+` for the queue. Keep authored text intact.

Otherwise `auto` MUST start as `unicode`.
With `KITTY_WINDOW_ID` set, request `kitty-query-font_family` once when loading an eligible `auto` setting.
Only a matching reply to that request MAY switch an eligible client to `nerd`.
A Nerd Font name matches `(?i)nerd ?font` or `NF[MP]?(-|$)`.

| Item | Glyphs |
|---|---|
| effort | `⣀`, `⣤`, `⣶`, `⣿` by rank, at index `round(rank × 3 / (levels − 1))` |
| approval | `?` for `ask`, `✓` for `auto`, `!` for `yolo` |
| sandbox | `⊠` for `read-only`, `⊡` for `workspace-write`, `⊘` for `off` |
| folder | `▸` |
| queue | `+`, then the count |
| context | the percent alone. In `nerd` mode, a moon gauge at index `round(fraction × 14)` from `U+E38D` to `U+E39B`, then the percent |

Each Unicode glyph MUST have East Asian Width `N`, `Na`, or `H`. A Nerd Font glyph counts one cell, and one space follows it.

## Layout

The dock MUST be the last rows of the screen. From the top, it holds a faint hairline (`─`), the composer, an open panel, the live row, and the status band.
The terminal client MUST route default logger diagnostics to `<home>/<product>.log` while it owns the screen.
If a log write fails, the client MUST report the error after the terminal returns and exit unsuccessfully.

The dock MUST keep its height. Only a key press, a paste, the opening or closing of a panel, or a window resize MAY change it. A failed send or steer that puts its text back in the composer MAY also change it.

The dock MUST have at most the window height minus one rows. The client MUST show no dock row in a window of fewer than two rows.

The composer MUST show at most six rows, or one row while a modal panel is open. While a `/` or `@` popup is open, the composer MUST preserve multiline rows up to the dock height budget minus the popup rows. With no panel open, the composer MUST also show at most the window height minus three rows, and at least one row. Thus the live row and the status band keep their rows from window height 4. A panel MUST have a fixed height for its kind, capped at the window height minus four rows. That cap MUST NOT leave the approval panel or the question card fewer than three rows from window height 5. At window height 4, each MUST have two rows.

When the dock is too tall, the client MUST drop the hairline first, then the status band, then the live row. The input line MUST NOT drop. When the live row drops, the composer MUST prefix the input with the diagnostic. It MUST shorten the diagnostic to preserve the prompt and editable space.

Every dock row MUST be at most the window width minus one cell. In a window of one column, a dock row MAY hold one cell.

After a geometry change settles, the client MUST request the terminal cursor position.
A valid reply MUST place the dock at the physical bottom with relative cursor moves and line erases.
That placement MUST erase each dock row before it repaints that row.
Dock relocation MUST wrap output in DEC synchronized updates (`?2026`) and disable autowrap (`?7l`) until restoration (`?7h`).
When `TMUX` is set, terminal writes MUST chunk segments at 16 KiB.
The client MUST NOT print blank history rows to place the dock.
The client MUST use the space above the dock for new transcript rows before scrolling earlier rows into history.
If a resize makes that space uncertain, the client MUST preserve printed rows even if it leaves space unused.
A stale reply or a changed frame MUST NOT move the dock.
While a turn is live, a dock that shrinks MUST stay where it stands.
This rule is the one exception to the rule that the dock is the last rows of the screen.
A turn is live in `running`, `awaiting approval`, and `awaiting input`, and during a rate-limit wait.
For the stay, an `interrupted` or `failed` turn is live until its `turn/completed` arrives, because rows of that turn can arrive after the state changes.
The client MUST NOT request the cursor position for that change.
Committed rows then fill the rows that the dock freed, so no blank row separates them from the earlier rows.
A later growth or shrink of the dock in that turn MUST NOT move it.
When the turn ends, the client MUST place the dock at the physical bottom.
A change of the window size MUST end the stay at once.
The client MUST request plain cursor-position reports (`ESC[6n`).
For each request, the client MUST save the cursor, move it to column 17, send the request, and restore the cursor.
A valid reply MUST name column 17, or the last column of a narrower window.
Thus a reply at row one does not read as a modified F3 key.
The dock can then return to the bottom after the window had one row.
After a committed print, the client MUST reject row-one reports before column 17 and request the position again.
After the client rejects a reply that is not a row-one report, it MUST wait one second before it requests the position again.
A geometry change or a committed print MUST end that wait.
After a committed print, the client MUST hide the terminal cursor while landing and return it to the caret within 100 ms.
A cursor query or dock move in flight MAY delay that return until it ends.
Modified F3 key events MUST remain available to the composer.
A relocation MUST finish its output write before the client prints another committed row.
A relocation MUST end one second after it starts when its output write has not finished.
The client MUST request the cursor position again after such an end.
Private output markers MUST NOT reach the terminal.
An unanswered query MUST NOT block input or committed output.
A query MUST expire after one second without a reply.
With a window height above 0, quit and suspend MUST NOT return while a query or a dock move is in flight.
A geometry change during a pending query MUST remain eligible for placement after that query expires.
If geometry stayed unchanged until expiry, the client MUST wait for a geometry change before another query.
Physical-bottom placement requires a terminal that answers cursor-position queries.
On a terminal that does not answer, input and output remain available, but physical-bottom acceptance is not proven.

## Panels

A list panel MUST show its title first and its hint last, except for the short selection layout below.
At window heights 5 and 6, an ordinary panel with a selected item MUST show that item instead of the header at every width.
The item MUST retain its click target. At height 6, the second row MUST show the current Esc action and any model save failure.
This exception excludes confirmations, decisions and panels without a selection.
A panel frame MUST use rounded faint rails (`╭─ `, `│`, and `╰─ `).
A panel width MUST cap at 78 cells and shrink to the window width minus one cell on narrower windows. Header, body, and footer rows MUST obey that cap.
A scrollable panel MUST right-align a dim `i/n` position counter on the header row when room permits, adding no row.
A panel title MUST use sentence case.
Every panel body row MUST start after the rail and a two-cell marker slot.
A selected row MUST put `● ` in that slot, so its label keeps its column.
At 61 columns or more, a list MUST show details in one column, two cells after the widest label.
A label column that is cut for room MUST keep at least half the body width.
A model row MUST NOT repeat a display name that is equal to the model id.
A hint row MUST write each hint as the key and then the action, and MUST join the hints with ` · `.
It MUST name each key as the Keys table does, such as `Enter`, `Esc`, `Ctrl+O`, and `↑/↓`.
The panel MUST wrap hints at ` · ` until all fit or another line would displace the last item or another hint row. A hint wider than the physical row MUST wrap at word boundaries when space permits. Only a word wider than the row MAY split at cell boundaries.
Below 61 columns, an ordinary panel MUST use one footer with the actual `Esc` action first.
At any width, this rule applies when two panel rows fit or a list has three panel rows.
A wider panel without a selection MUST keep its status or error above the hint when three rows fit.
Below 61 columns, the panel MUST show only the focused description, separate from the list.
Outside the short selection layout, a list panel MUST show at most its panel height minus two item rows.
Page movement MUST count only visible item rows, excluding the preview and hints.
The list MUST filter its items by the text of the input line.
The list MUST rank items with the shared completion ranker.
The ranker MUST order matches as exact, prefix, substring, subsequence, then trigram overlap of at least half the query trigrams.
The ranker MUST compare NFC text and retry misses with decomposed text. Highlights MUST cover complete graphemes in the original field.
Command, model, file and symbol completions MUST mark matched spans in the winning field with the keyword mark style.
Model completions MUST rank sanitized labels and display names and mark only matching characters in the displayed text.
From window height 5, the completion popup MUST keep the selected result visible.
Ties MUST keep list order.
A model row MUST match its id and its display name.
A `/resume` row MUST match its title, preview, and id.
A `/login` row MUST match its id, display name, and aliases.
A `/login` row MUST stay in its group.
Printable keys MUST add to the filter while a list panel is open.
Up and Down MUST move the cursor. PgUp and PgDn MUST move it by a page.
Enter MUST choose the highlighted item. Enter MUST do nothing when no item matches.
Esc MUST clear a non-empty filter. Esc MUST close the panel when the filter is empty.

The `/resume` filter matches the titles, previews, and ids of the 50 most recent threads at once.
After 300 ms without an edit, the picker queues `dalgona/thread/search` only when the filter contains at least one Unicode-whitespace-separated term.
Every term MUST contain at least three Unicode scalars. Padding and separators MUST NOT satisfy that minimum.
The client MUST send the unchanged filter and request 50 hits per page.
`ab ` and `abc de` MUST remain local filters. ` abc ` MUST search with its spaces preserved.
Whitespace-only eligibility checks and derived local search keys MUST NOT change the filter or a result's original title, path, or identifier.
The picker sends one search call at a time. While a call is in flight, only the latest eligible query waits.
Recent title matches stay first. Other hits follow in server order. Each thread appears once.
Search hits keep the date and state from the recent list when available. Other hits show their update date.
The panel shows the highlighted hit's masked excerpt below the list when a row fits. Enter opens that thread.
Tab loads the next page when more matches exist. A failed page keeps the selection and offers Tab to retry.
An empty result shows `No thread mentions this text.`
Changing the search or leaving the panel MUST cancel a queued search and discard stale replies.
A call already sent to the daemon may finish after the panel closes.
A paste over 1 MiB MUST leave the filter and its results intact and show the paste limit notice.

A list panel MUST lose its filter when another panel opens above it.
A reply that opens a list panel MUST be dropped when another panel or the review is open. It MUST be dropped when a newer list request was sent.
The input line MUST show the filter while a list panel is open.
The input line MUST show the first line of the draft while another panel is open, with the caret at its end.
A confirm panel MUST show its title, its body, and its action row. The action row is a hint row, such as `Enter compact · Esc keep`. It MUST NOT send a request before Enter.
The revert and rewind confirm panels MUST wrap their notice at the panel body width. Up and Down MUST scroll a confirm body that does not fit by one row.
A panel body that does not fit MUST end with the row `↓ <n> more lines · Ctrl+O full view · ↑/↓ scroll`, where `<n>` counts the body rows below the window. A panel with one body row MUST show that row and no such row.
If the full cue cannot fit beside one item, the panel MUST keep the count alone when two body rows fit.
The review target input MUST show `branch:`, `commit:`, or `instructions:` as its label, and MUST hide the filter while it waits for text.

The input line MUST show the mode of the top panel, as the table below gives.

| Mode | Label | Typed text | Enter | Esc |
|---|---|---|---|---|
| inputPrompt | `› ` | The prompt draft | Sends the prompt | Follows the Keys table |
| inputShell | `! ` or `!!` | A shell command (`!!` excludes output from model context) | Runs the command | Leaves shell mode |
| inputFilter | `filter: ` | The list filter | Chooses the highlighted item | Clears the filter, then closes the list panel |
| inputTarget | `branch: `, `commit: `, or `instructions: ` | A branch, a commit, or custom instructions | Sends the review | Clears the text and the pending target. The list stays open |
| inputAnswer | `answer: ` | The Other text or a free-text answer | Keeps the text and moves on | Returns to the option rows, or dismisses a free-text question |
| inputAPIKey | `API key: ` (or `Code or URL: ` for manual-code login) | The key or pasted code/redirect, shown as one `*` for each rune | Sends `dalgona/auth/start` + `dalgona/auth/submit` (or `dalgona/auth/submit` for manual code) | Clears the field, cancels any open transaction, and returns to the method rows |
| inputInfo | `btw: ` or `goal: ` | Side question or handoff goal | Submits the modal request | Closes the modal panel |

| Kind | Rows |
|---|---|
| popup | 8 |
| list | 12 |
| confirm | 6 |
| approval | 9 |
| ask | 13 |
| settings | 17 |
| login | 12 |
| help | 14 |

The model picker MUST list every visible model.
Up and Down MUST choose a model. With at least two fixed levels, Left and Right MUST step through them without wrapping. Otherwise, Left and Right MUST move the filter caret.
Tab and Shift+Tab MUST leave the effort unchanged.
The highlighted row MUST show the effort word and one stop per fixed level in provider order, marking the selected stop.
With fewer than two fixed levels, the row MUST omit the bar. Narrow rows MAY replace it with angle brackets around the word.
Ctrl+T MUST toggle between auto and the last fixed effort only when both exist. Only then MUST the hint name Ctrl+T.
Without a previous fixed choice, use the fixed default or the first fixed level.
Auto MUST dim the bar and show a separate mark beside the word auto. With at least two fixed levels, Left or Right from auto MUST restore the fixed choice.
The bar MUST use narrow glyphs and fall back to ASCII outside the Nerd icon set.
The model picker MUST cut the model label and details before cutting the selected effort.
The model panel MUST offer `auto` exactly as `model/list` supplies it and MUST NOT add it.
Enter MUST write `model` with `config/value/write`, and MUST write `model_reasoning_effort` after it when the effort changed.
A failed write MUST keep the model picker open and show `Could not save` whenever a hint row fits.

The dalgona settings panel MUST list 18 settings in the order of [the interactive settings](config.md). Reduce motion MUST follow Notifications.
The dal settings panel MUST omit Edit review, Memory, and LSP from display, navigation, and saves. It MUST keep the remaining 15 settings in order.
The `sandbox.on_unavailable` row MUST read `Sandbox unavailable` followed by the action.
While the Edit review row has focus, the detail area MUST show `Sends each edit's masked diff to the decider model.`.
The Icons detail area MUST name Unicode, Nerd and ASCII and show each set's glyphs. On ASCII-only terminals, show only ASCII examples. Include Effort, Approval, Sandbox, Folder, Queue and Context. Show Context at 25 percent.
The detail area MUST show no text on the Approval, Verbosity, Theme, and Notifications rows.
Both products MUST keep the settings panel at 17 rows.
Settings MUST reserve rows only for visible details.
Settings values MUST start two cells after the widest label.
A changed setting MUST show `*` immediately after its label without moving the value.
Each settings row MUST show its label in the first column and its value after it. The focused row MUST show its label and its value in bold. A value that differs from the saved value MUST use the accent colour. The Status row MUST show `all shown` or `<n> hidden` for its value. Detail lines MUST use dim text.
Up and Down MUST move between rows. Left and Right MUST change the value of a row. On Status, they MUST move between the status items.
The detail area of Status MUST list the status items in columns of seven rows. A new column MUST start when a column holds seven items.
Space MUST toggle a status item on Status, and MUST change the value of any other row.
Theme, verbosity, icons and Reduce motion MUST take effect at once while the panel is open.
Enter MUST save changed rows in one `config/batchWrite` request using the wire names from `dalgona/settings/read`. The writable roots editor MUST accept Tab between paths and multiline paste. Spaces and commas within paths MUST remain intact.
Opening the settings panel MUST request `dalgona/settings/read`.
Reconnecting with the panel open MUST request a fresh panel snapshot and preserve unsaved edits.
The client MUST apply startup preferences even when the settings panel is open or closes before its read returns.
A startup read MUST NOT replace an open panel's saved values or version.
A startup reply MUST NOT replace preferences committed by a newer successful settings read or write.
Dismissing the panel MUST restore the latest committed preferences and discard unsaved previews.
The client MUST wait for a successful read before saving.
If the read fails, Enter MUST retry the read without saving.
When the read returns a version, the client MUST send it as `expectedVersion` in `config/batchWrite`.
When the read returns no version, the client MUST omit `expectedVersion`.
After a versioned save, the next save in that panel MUST use the version from the write result.
A `-32600` response MUST reload settings and keep unsaved edits over the refreshed values.
The live row MUST then show `Settings changed elsewhere. Review your edits and save again.`
The client MUST wait for another Enter before saving again.
A successful save MUST preserve edits made while the request was in flight.
If unsaved edits remain, the panel MUST stay open.
A failed save MUST keep the settings panel open.
Except for a version conflict, the live row MUST show `Could not save settings`.
A key press MUST NOT clear that text. It MUST stay until the panel closes or a save succeeds.
While a save is in flight, Enter MUST send no request.
A successful save MUST show `settings saved`. If the reply names a file, the notice MUST append ` to <file>`. Changes to approval or sandbox settings MUST append `; open threads keep their approval and sandbox`.
Esc MUST restore the saved values and MUST close the settings panel.
The login panel MUST list the provider targets from `dalgona/auth/providers`. `/login <provider>` MUST open it at that provider's methods.
A provider MUST offer the methods advertised in its descriptor's `flows` (`API key`, `Browser`, `Manual code`, `Device code`, `Cursor app`).
A provider with no advertised flow MUST show its `unavailableReason` (or the shell command to run) and MUST offer no sign-in method.
The provider rows MUST show the provider, the sign-in state, and the advertised flows in three columns.
A signed-in provider with no advertised flow MUST show its guidance in the panel body under `Sign out`, not in the hint row.
A provider that is signed in MUST offer a `Sign out` method after its sign-in methods. Enter on `Sign out` MUST send `dalgona/auth/logout` with the provider target and a UUIDv7 `operationId`. On success, the notice MUST read `Signed out of <provider>. Run /login to sign in again`, and the panel MUST return to the provider list with that provider as `Not signed in`. A failed sign-out MUST keep the methods open with `Sign out failed: <cause>` in the panel. After the panel closed, it MUST show `Sign out failed: <cause>. Run /login to retry.`.
The API key field MUST show one `*` for each rune. The key MUST NOT appear in a row, notice, history, or review.
The API key panel MUST show the provider display name on its own row before wrapped instructions. It MUST use the provider id when the display name or key hint is absent.
When a provider descriptor carries a non-empty `keyHint`, the API key panel MUST show it as one dim line under the key instructions.
The hint MUST NOT change the dock height, and an empty `keyHint` MUST leave the panel unchanged.
Enter on the API key field MUST start an `apiKey` transaction via `dalgona/auth/start` and submit the key via `dalgona/auth/submit` with UUIDv7 `operationId` values. The panel MUST close when the provider accepts the key.
A refused key MUST keep the field open with the error in the panel. Esc on the field MUST clear it, cancel any open transaction via `dalgona/auth/cancel`, and return to the methods.
An approval request MUST NOT clear the API key field. A question with option rows MUST NOT clear it. A free-text question MUST take the input line from the API key field. Closing that question MUST leave the field empty.
A browser, manual-code, device, or Cursor sign-in MUST show the whole link in the panel body, wrapped at the row width. Up and Down MUST scroll the body by one row while the link does not fit. A window with no body row MUST show the link in the review that `ctrl+o` opens. A device sign-in MUST show the user code in the first body row. The panel MUST NOT cut the user code. When `Enter code <code> at` does not fit the row width, the body MUST start with the code alone, wrapped at the row width. While a browser, device, or Cursor sign-in waits, the hint row MUST read `Esc stop sign-in · waiting for the provider`. Sign-in hint continuations MUST NOT displace the user code or link. A manual-code sign-in MUST accept a pasted redirect URL or authorization code and submit it with `dalgona/auth/submit`.
The client MUST print one history row `Sign-in URL: <url>` for each sign-in. The review entry of a device sign-in MUST add the row `User code: <code>` under that row, and the printed row MUST NOT hold the code. The notice line MUST NOT repeat the link while the panel is open. A sign-in MUST wait for `dalgona/auth/completed`.
Esc during a sign-in MUST send `dalgona/auth/cancel` with its `transactionId`, and MUST close the panel. Esc before the start call answers MUST keep the panel open with `Stopping sign-in…`. When the answer arrives, the client MUST send `dalgona/auth/cancel` with its `transactionId`, MUST show no sign-in link, and MUST close the panel.
A multiline paste into the API key field MUST fail atomically with a visible error and MUST NOT make a chip.
The field MUST preserve the key's exact accepted text, including leading and trailing whitespace. Provider validation MUST report invalid keys without rewriting them.

## Print

The client MUST call `tea.Println` only from `drain`, and MUST have at most one print in flight.

The client MUST start a print only after the dock height, the window size, and the alternate screen state have not changed for three frames. A change of text inside the dock MUST NOT reset that wait.

The client MUST keep the view frozen while a print is in flight. A window resize MUST rebuild the frozen frame at the new size.
Inline frame output MUST strip screen-clear, cursor-home, and alternate-screen control sequences while preserving SGR formatting and terminal marks.
Committed transcript rows MUST remain immutable after they enter scrollback.
When the window narrows between prints, the client MUST refit a pending collapsed tool summary to one line.
Other unprinted text MUST wrap at the new width and keep its original link targets within the byte limit.
Printed transcript rows MUST enclose each complete http or https URL in an OSC 8 hyperlink.
A collapsed tool summary MUST keep each complete link target when it first prints or fits a narrower window.
A clipped URL or path MUST stay plain, even when the visible prefix names another valid target.
A printed path MUST link only to a regular file inside the workspace of the thread that produced the row.
A printed path MAY use forward or back slashes and a drive letter, and UNC or network paths MUST stay plain.
Paths MUST stay plain on a remote machine and when `SSH_CONNECTION` or `SSH_TTY` is set.
Each wrapped row MUST open and close its own link, and link bytes MUST NOT change row text or width.
A target over 1024 bytes MUST stay plain, and link bytes per logical line MUST NOT exceed 4096.
Events for an ended or inactive turn MUST NOT append transcript rows or alter committed output.

A print MUST hold at most the window rows minus the dock rows.

In a window of fewer than two rows, the client MUST NOT start a print. The rows wait until the window grows, or until quit or suspend starts.

The client MUST show an empty view until the first row prints. After the welcome row prints, the client MUST show the dock and status band subject to Layout.

A failed `initialize` MUST print one row that starts with `Could not start:`.
On first start without a configured model, the client MUST open the provider list once and preserve the draft.
Closing the list MUST leave `/login` available.
After login, the client MUST offer `/model` or `/preset` and start the first thread only after configuration succeeds.
A successful first login from Decider MUST show Setup and direct the user back to Decider in `/preset`.
Login alone MUST NOT select a decider or send the draft.
If an explicit new thread has no model, the client MUST offer `/model` and `/preset`.
Authentication errors MUST direct the user to `/login` and exhausted quota to `/model`.
For an unknown outcome, the client MUST offer `/resume` to inspect the thread before sending again.
An invalid flag MUST produce one diagnostic naming the product's help command.

The client MUST print one thread row for every thread load, also when the same thread loads again. A reload MUST NOT print an item row again.

With a window height of 0, quit and suspend MUST return at once and MAY drop the rows that wait.

A tool call nested in an eval call MUST print as its own row before the row of the eval call.

The client cannot see a failed write to the terminal. A write that fails is therefore not reported.

## Review

`ctrl+o` MUST open the review on the newest entry. The review MUST show the full text of an entry, not its cut form. When a confirm panel is open and no decision card waits, `ctrl+o` MUST show the full confirm body in the review instead of the transcript.
In Settings, when no decision card waits, `ctrl+o` MUST show the focused label and full unsaved value instead of the transcript.
The review MUST close only on `esc`, `q`, `ctrl+o`, a quit key, or a suspend key. The first Ctrl+C MUST close the review and then act as Ctrl+C at the prompt. Ctrl+Z MUST close the review before it suspends.
Rows that finish while the review is open MUST wait, and they MUST print after the review closes.
In a window of three rows or more, the review header MUST show the count of waiting rows. In a window of four rows or more, the footer MUST name the scroll keys and the entry keys. When room permits, the review footer MUST right-align a dim `i/n` line counter without cutting `Esc close`. On a diagram entry, the footer MUST also name `m` for mode cycling.
Pressing `m` on a diagram entry MUST cycle instantly through available modes in order: box art, inline image when supported, and raw source. Mode cycling MUST NOT change the review header height, body height, or footer height.
Kitty review diagram uploads MUST emit once per `(kittyID, gen)` through out-of-band `tea.Raw` instead of `View.Content`. Review state and bounded FIFO wrap caches MUST key by stable entry identifier.
The review MUST have at most the larger of one row and the window height minus one rows. The review MUST keep one body row.
A window of fewer than four rows MUST drop the review footer. A window of fewer than three rows MUST drop the review header.
The review MUST keep the newest 1000 entries and MUST drop the oldest first.
When it drops entries, its first entry MUST be the line `<N> older items dropped from the review; it keeps the newest 999`.
A resize MUST keep the source line at the top of the review.
While a Markdown block renders outside the update loop, the review MUST show the source of the block.
The review of a live answer of more than 2 KiB MUST show the source text of the answer.
While tool calls run, `ctrl+o` MUST append one live review entry per running tool call under its scoped item key.
Command output deltas, file patch updates, and spawned child IDs MUST refresh open live tool entries in place.
When a running command exceeds the 64 KiB live tail or has a catch-up gap, its live review entry MUST note `Earlier output unavailable`.
When the selected live tool call completes, the review MUST stay on that call's stable key and show its authoritative settled entry.
While a structured Ask card is open, `ctrl+o` MUST show only `Ask · <n> question(s) · Waiting` without disclosing private question data.

## Mouse

Mouse capture starts off in both terminal clients. F6 toggles cell-motion reporting for the whole terminal, including review and panels.

Reporting can replace native selection, link clicks and wheel scrollback even outside the dock. Use Shift while dragging where supported, or press F6 to restore native input. The client never opens terminal links.

Only unmodified left clicks on visible targets act. Clicking the composer MUST place the caret at an editable cluster boundary on the clicked row.
The client MUST measure the clicked cell from the start of the text, after the diagnostic and prompt on that row.
Click a completion to select it and click it again to complete as Tab does.

The wheel scrolls review or the panel under the pointer. A picker moves its window three rows and keeps its cursor on the nearest visible item. Other panels use their navigation keys.

Clicking a picker row selects it and invokes Enter. Settings rows take focus without saving. Basic question options use Enter for single selection and Space for multiple selection.
Structured Ask options use Space and MUST ignore clicks while editing, steering, viewing a sub-panel, or waiting at `0:00`.

Approval decisions and confirmation actions require two clicks on the same armed action within two seconds. The first click cannot grant permission. Keyboard guards also apply to clicks. Signing out and removing a provider slot also require two clicks.

At the prompt, model and effort open /model, approval opens /settings, and sandbox invokes /sandbox. Capture stops on suspend and exit and resumes with the client.

## Editor

The shared input contract applies to the composer, shell line, filters, review targets, question answers, credentials, and editable names or paths.
Caret movement, selection, Backspace, Delete, and word deletion MUST end at extended grapheme boundaries under [input-text.md](input-text.md).
Each committed edit MUST repair its boundaries after combining marks, joiners, modifiers, or regional indicators change adjacent clusters.
UTF-8 byte positions, rune indices, grapheme boundaries, and terminal cells MUST remain distinct in the editor.

The terminal owns IME preedit. The TUI MUST accept committed text as a text transaction while a field owns input.
It MUST NOT replay that transaction as individual shortcut keys or infer composition state from printable key names.
Application key events MAY invoke the shortcuts below when the terminal has delivered them outside composition.
Supported terminal and IME pairs MUST pass the composition gates in [input-text.md](input-text.md).
A terminal without composition metadata cannot expose preedit ownership to the TUI.

The composer MUST wrap text to the window width minus three cells.
When a diagnostic prefixes the composer, its width and separating space MUST also reduce the wrap width of every row.
With no panel open, each row of the wrapped text MUST take one composer row.
With no panel open, the composer MUST show the caret row. When the caret row is past the last row that fits, the composer MUST show the rows that end with it.
Enter MUST send the prompt, except after a backslash and while the command palette lists a command.
Enter after a backslash MUST replace the backslash with a newline.
Shift+Enter and Ctrl+J MUST insert a newline.
Alt+Enter MUST queue the draft as a follow-up unless a slash command takes priority. While no turn runs, a draft the slash rule reads MUST run as Enter runs it. Typed `/exit` and `/clear` MUST run as commands even during a turn. A follow-up MUST NOT hold an image chip. Alt+Enter on a draft that holds an image chip MUST keep the draft and MUST show `a follow-up cannot hold an image; press Enter to send the draft or remove the image`.
Up MUST move the caret between wrapped rows. On the first row, Up MUST recall the previous history entry.
Down MUST move the caret between wrapped rows. On the last row, Down MUST recall the next entry, and past the newest entry it MUST restore the draft with its chips.
Home and End MUST move the caret to the start or end of its line.
Alt+Left and Alt+Right MUST move the caret by word.
Ctrl+W MUST delete the word before the caret.
Ctrl+U MUST delete from the start of the line to the caret.
Ctrl+K MUST delete from the caret to the end of the line.
Ctrl+- and Ctrl+_ MUST undo the last edit of the draft. Ctrl+^ and Ctrl+Shift+6 MUST redo the edit that the last undo took back.
Each paste, each completion, each deletion, and each committed text of more than one grapheme cluster MUST be one undo step.
The replacement of a backslash with a newline by Enter MUST also be one undo step.
Typed clusters that follow each other with no caret move between them MUST be one undo step.
Undo and redo MUST restore the exact text, chips, and caret of that step. They MUST NOT normalize the text.
A new edit MUST discard the redo steps.
The draft MUST keep its 100 newest undo steps.
A send, a history recall, the return of the draft past the newest entry, and a cleared draft replace the whole draft. Each replacement of the whole draft MUST discard the undo steps.
The history MUST hold the 200 newest prompts. It MUST skip a prompt equal to the one before it, and it MUST NOT hold a `/login` line.
Ctrl+R MUST open a list panel titled `History` that lists the sent prompts, newest first.
Ctrl+R MUST open no panel in shell mode.
Each row MUST show its prompt on one line, with each run of whitespace collapsed to one space.
A history row MUST use a prefix of at most 1024 UTF-8 bytes, cut only at an extended grapheme boundary.
The full history entry MUST remain unchanged. A display transformation MUST NOT replace its stored text.
Enter MUST replace the draft with the full text of the highlighted prompt.
Enter MUST close the panel.
Delete MUST remove the highlighted prompt from the history, with or without a filter.
Backspace MUST remove the highlighted prompt when the filter is empty.
Each entry of the history MUST carry a number that no later entry reuses.
Enter and Delete MUST act on the entry whose number the highlighted row holds.
When that entry is gone, Enter and Delete MUST do nothing.
The panel MUST then rebuild its rows from the history.
A new prompt, a removal, or the 200 prompt cap MUST refresh an open history panel.
The refresh MUST keep the highlight on the same entry while that entry exists.
A removal MUST reset Up and Down recall to the newest end of the history.
A send and a draft that Ctrl+C saves MUST reset Up and Down recall to the newest end of the history.
A removal MUST NOT change the draft in the editor.
Removing the prompt that waits for its turn MUST NOT move that turn to another entry.
Closing the panel with Esc MUST leave the draft unchanged.
With no history, the panel MUST show `No prompt history yet.` and no selectable row.
With no history, Enter, Delete, and Backspace MUST do nothing.
A draft that holds only whitespace MUST count as empty, for Esc and for Ctrl+C.
That eligibility check MUST NOT trim a nonblank draft before sending, queuing, steering, saving, or recalling it.
Ctrl+C with a draft that holds text MUST move the draft into history. It MUST show `Draft saved to history · Ctrl+C again to exit` in the live row.
An image chip MUST NOT enter the history. When the draft holds an image, the live row MUST read `Draft saved to history, images dropped · Ctrl+C again to exit`.
Ctrl+C with a draft that holds no text MUST keep the draft. It MUST show `Ctrl+C again to exit` in the live row.
The client MUST set the terminal cursor at the caret and MUST NOT draw a cursor glyph.
The caret MUST stay within the window width minus one cell, also after a chip that its row cuts. The caret column MUST be less than the window width, also when the label of the input line does not fit.
A multiline text adapter MUST fold CRLF and lone CR to LF once, as [input-text.md](input-text.md) requires.
A paste containing a line break into a one-line field MUST fail atomically with a visible error.
The field MUST retain its previous text and selection. The rejected candidate MUST remain recoverable without inserting a prefix.
The notice MUST read `<field> takes one line; nothing was inserted`, where `<field>` is `Filter`, `Review target`, `Answer`, or `API key`.
Text with NUL MUST fail the same way with `<field> cannot hold NUL; nothing was inserted`.
Malformed UTF-8 MUST fail with `<field> needs valid UTF-8; nothing was inserted`.
A paste or committed text in the prompt names the field `Prompt`. A paste or committed text in the shell line names the field `Shell command`.
An answer edit past the 2000-scalar limit MUST fail with `Answer holds at most 2000 characters; nothing was inserted`.
The one-line fields are the list filter, the review target, the answer line, and the API key field.
A paste of fewer than 10 lines MUST be inserted as text.
A paste of 10 or more lines MUST become one chip labelled `[Paste #n +L lines]`, where L counts its lines.
A chip MUST take one composer row, whatever the length of its paste.
Paste and image chips MUST have tagged identities outside the text's Unicode scalar space.
No private-use scalar, noncharacter, or other valid scalar MAY act as a chip sentinel or disappear to avoid a sentinel collision.
Backspace MUST remove the whole chip before the caret. Delete MUST remove the whole chip after the caret.
Left and Right MUST move the caret across one chip at a time.
Sending MUST replace each chip with its full pasted text, in order.
The history MUST store each prompt, and each draft that Ctrl+C saves, with each chip that holds text replaced by its full text.
A prompt recalled from the history MUST be plain text. It MUST NOT become a chip.
A recalled prompt whose draft began with a chip MUST be sent unchanged until the user edits its text.
A queued follow-up whose draft began with a chip MUST be sent unchanged after Alt+Up and a failed start, until the user edits its text.
A typed follow-up MUST return after Alt+Up and a failed start as typed text, which the slash rule reads.
A draft that Ctrl+C saves MUST decide whether the history sends the entry it repeats unchanged, unless that entry is a sent message.
A user message that starts with `/` MUST be sent unchanged from the history until the user edits its text, live or resumed.
An image chip that enters a draft sent unchanged MUST count as an edit of its text.
The slash rule MUST read only the typed text. A pasted line that starts with `/` or `//` MUST be sent unchanged.
A paste of fewer than 10 lines that starts the draft with `/` MUST be sent unchanged until the user edits the draft.
A paste over 1 MiB of UTF-8 MUST fail atomically with a notice that names the limit.
This limit counts the incoming paste. Send limits MUST count the complete serialized candidate, including expanded text chips.
Rejection MUST preserve the draft, selection, chips, and recoverable pasted text.
Ctrl+V MUST paste an image from the clipboard through `wl-paste`, `xclip`, `pngpaste`, or PowerShell.
On WSL without `wl-paste` or `xclip`, Ctrl+V MUST fall back to `powershell.exe` base64 PNG reads.
A pasted path to a PNG, JPEG, GIF, or WebP file MUST become an image chip labelled `[Image #n WxH]`.
A path followed by one line break MUST also become an image chip, and the chip MUST replace that line break.
A chip that replaces a pasted path MUST replace the text of that paste and no other text.
When the draft no longer holds the pasted text where it was pasted, the chip MUST go in at the caret and remove no text.
A paste with a line break before its last character MUST stay text, even when its lines joined name an image file.
A pasted file with an unsupported image type MUST be refused with `unsupported image type <mime>; send PNG, JPEG, GIF or WebP`.
An image chip MUST take one composer row.
A prompt MUST hold at most 10 images and at most 10485760 bytes of image data.
An image over 5242880 bytes MUST be refused with a notice that names the file and its size.
A model without image input MUST refuse an image paste with the notice `this model does not accept images`.
Sending MUST send each image chip as an image input item after the text.

The composer MUST show a command palette when the caret is in a first token that starts with `/`, with no panel or review open.
Command triggers MUST use literal ASCII `/`, `!`, and `@` under the shared input grammar.
Unicode lookalikes MUST remain text. Parsing MUST NOT normalize the draft or trim argument payloads.
The palette MUST list at most 8 matching commands and MUST NOT open for `//`.
With no matching command, the palette MUST keep its rows and MUST show `No matching command: try /help.` in its first row.
At 61 columns or more, the palette MUST show command descriptions in one column. Below 61 columns it MUST show only the focused description when space permits.
Up and Down MUST move the highlight. With no matching command, Up and Down MUST act on the composer. Tab MUST complete the highlighted command to `/name `, and it MUST keep the text after the token. It MUST keep each chip of the draft. The palette MUST end the first token at a chip.
Enter on a draft whose first token touches a chip MUST read the token as the command and the chip as its argument.
Enter MUST run the highlighted command when the draft contains only its first token and the command requires no argument.
Otherwise, Enter MUST complete the command and keep the rest of the draft.
For `/exit` and `/clear`, Enter on a partial match MUST complete the command without running it.
An argument or attachment MUST keep the draft and show `usage: /exit` or `usage: /clear`.
Esc MUST close the palette and keep the draft. Typing a character MUST reopen it.

The composer MUST show a file palette when the caret is in a token that starts with `@`, with no panel or review open.
The file palette MUST search for the text after `@` 120 ms after the last keystroke, and it MUST list at most 8 matches.
The file palette MUST keep the server order of file and symbol hits.
`@folder/` entries MUST match their name by prefix or better and MUST rank before the cap of 8.
A bare `@` MUST list files only.
`@m:` MUST list active preset roles and visible `model/list` models without searching files.
An empty `@m:` MUST show roles with their target models first, then models in catalog order.
When no models or roles are available, the palette MUST suggest `/login` or `/preset`. An unmatched model query with available choices MUST suggest another model name.
Accepting a role MUST insert `@<role>` followed by a space.
Any other `@` query MUST list at most 4 visible models with an exact, prefix, or substring match.
These model rows MUST always show.
File rows MUST keep their order and fill the rest of the 8 rows.
Symbols MUST take what is left.
The rows MUST show files, then models, then symbols.
Tab and Enter on a model row MUST replace the token with `@<provider>/<model> `.
The `m:` prefix MUST NOT remain.
After a visible model ID and a colon, the palette MUST offer only matching literal IDs and supported task efforts.
A literal model ID MUST take precedence over an identical effort suggestion.
Accepting an effort MUST preserve its suffix for the delegated task.
A token after `@` that names no workspace file MAY be a model ID `<provider>/<model>` with an optional `:<effort>` suffix.
That token MUST be a model mention when the provider has a usable credential and its loaded catalog lists the model and effort.
`auto` MUST be a valid effort.
A workspace file or folder with that exact relative path MUST win over a model ID.
A model mention MUST NOT change the thread model and MUST NOT start work.
The prompt sent to the model MUST name each tagged model once in one line.
That line MUST read `<model-mention ids="<id> <id>" use="task tool model argument, only when the user asks for delegation"/>`.
When the provider catalog is not loaded, the server MUST NOT fetch it for the prompt.
In that case the token MUST stay text.
`@smol`, `@slow`, `@default` and `@advisor` MUST resolve through the thread preset unless a workspace entry wins.
The server MUST check the resolved model against the same loaded catalog as a direct model ID.
Unresolved model mentions MUST remain plain text and produce one notice naming each distinct mention and its reason.
The file palette MUST support `@folder/` directory entries, `@path:L1-L2` line-range suffixes, and `@Symbol` matches via `dalgona/symbol/search`.
A bare `@` with no matches MUST prompt for a file or symbol name. An empty search result MUST suggest another file or symbol name.
Completing a directory entry ending in `/` MUST keep the caret after `/` without adding a trailing space.
Completing a file hit with a `:L1-L2` suffix MUST preserve the line-range suffix in the inserted token.
The file palette MUST NOT list a path that is not valid UTF-8 or that holds NUL. A row MUST show the path after the sanitizer runs.
The file palette MUST end its token at a chip. Tab and Enter MUST replace the token with `@<path> ` and keep each chip of the draft. Esc MUST close the file palette and keep the draft.
A change of the file query MUST clear the rows of the previous query. The palette MUST NOT insert a path from an older query.
Completion MUST match the draft revision, field, caret range, and original query before replacing text.
Its replacement range MUST use extended grapheme boundaries and MUST preserve the selected path's original scalar sequence.
Completion MUST NOT modify text while its terminal IME owns composition.
A file palette with no rows MUST consume Enter and MUST NOT send the draft.
Without server file search, the first palette MUST show `File search is unavailable on this server. Type the path instead.`.
The file search MUST use the open thread's directory as its only root.
Before a thread opens, the file search MUST use the launch directory.
Enter in shell mode MUST run the line with `command/exec`, MUST add its output to the prompt as a chip, and MUST keep shell mode.
The command MUST be the typed text and MUST NOT include the text of a shell chip. Enter MUST keep the shell chips of earlier commands in the prompt. Enter on a shell line with no typed text MUST NOT run a command.
The client MUST allow a shell command its 120 second timeout before it reports a failure.
The chip MUST quote the output in a fence longer than any run of backticks in the output.
Esc on a shell line with no typed text MUST leave shell mode.
A shell line with only chips has no typed text. Esc on it MUST keep the chips in the prompt.
A shell result MUST add its chip only while the draft holds no text other than shell chips. Its row MUST print in every case.
A shell command MUST run in the open thread's directory. Before a thread opens, it MUST run in the launch directory.
Typing a second `!` on an empty shell line MUST enter context-excluded shell mode (`!!`).
Enter in `!!` mode MUST run `command/exec` and print a `!!` row, and MUST NOT attach a shell chip to the composer.
Both `!` and `!!` shell drafts MUST stay fenced out of magic keyword highlights and keyword chips.
Ctrl+G at the local prompt MUST open the draft in `$VISUAL` or `$EDITOR` via a private temporary file.
Non-empty prompt drafts in an existing workspace MUST persist atomically per workspace and restore on the next startup.
Submitting or clearing a draft MUST remove its saved workspace draft file.
A draft save or removal failure MUST show a recovery notice even when the external editor returns unchanged text.
Repeated draft save failures MUST preserve other notices until the error changes or a save or removal succeeds.
Shift+Tab at the prompt MUST cycle the active model's thinking effort levels, or cycle the approval mode when fewer than two effort levels exist.
The folder item, its help legend and the welcome details MUST show the open thread's directory.
Before a thread opens, they MUST show the launch directory.

## Trademark logo

The client MUST reserve blank rows below the welcome text, aligned with its left edge, for one transparent product mark.
The mark MUST preserve its aspect ratio and fit its cell box without covering the dock or any printed row.
The client MUST round 40 pixels up to whole rows and derive columns from the reported cell dimensions.
Without reported dimensions, the client MUST assume 10 by 20 pixels per cell.
If the box cannot fit or the product is unknown, the client MUST omit the image.
The client MUST remove the placement on resize and before printing the first transcript row. It MUST NOT repaint the mark over later output.
The `dal` mark MUST use the accent colour. The `dalgona` mark MUST use the candy artwork.
The candy state MUST switch to `hairline-crack` at 85 percent context or three consecutive failing verification turns. Compaction, `/new`, or a passing verification command MUST heal `hairline-crack`. A verified passing turn MUST show `stamped-clean` until the next turn starts.
Kitty and iTerm2 MUST receive PNG images with alpha. Kitty MUST delete the image by ID. iTerm2 MUST clear the reserved cells.

## Keys and commands

| Input | Effect |
|---|---|
| Enter, idle | `turn/start` with the composer text, unless the command palette lists a command. The palette then runs or completes that command |
| Enter, running or awaiting approval | `turn/steer` with the composer text |
| Enter, empty composer | Starts the oldest held follow-up when no turn runs |
| Alt+Enter | Queues a follow-up, at most 32. Typed `/exit` and `/clear` always take priority. Other slash commands run only when no turn runs. A draft that holds an image chip stays in the composer |
| Alt+Q | Opens the queue panel, which lists each queued follow-up as `<i>. <first line>` |
| Alt+Up, empty composer | Moves the newest queued follow-up back into the composer |
| `?`, empty composer | Opens the help panel. It lists each key with its action, then one status line for each shown status item. Each action wraps at the body width. Keys wider than the key column take their own row. `?` or Esc closes it. Up and Down scroll one line, and PgUp and PgDn scroll a page |
| `/help` | Opens the help panel. Help MUST describe `/clear`, `/exit`, their queue priority, model mentions, `/preset` Decider, full output and diffs, and `DAL_NO_MOTION=1`. |
| `/exit` | Quits the TUI even while offline, during a turn, or before a thread opens. It flushes pending rows and prints the usual exit row. It sends no prompt, interrupt, or server shutdown request |
| `/` in a panel | A plain panel or picker with no active filter MUST close and start a composer command. Starting a panel command MUST preserve the draft, chips, caret and undo history. Esc or completion of a non-consuming command MUST restore the draft. Settings MUST discard edits as Esc does. In a text field or active filter, Enter on exactly `/exit` MUST quit as in the composer. During approvals, questions, confirmations and review, typing `/exit` then Enter MUST quit without answering or confirming. |
| Esc | Closes an open command palette first and keeps the draft. Otherwise clears a non-empty list filter first. With an empty filter, closes the list panel. While a turn runs or waits, the first Esc shows `Esc again to interrupt` in the live row. A second Esc within 2000 ms sends `turn/interrupt` on the active turn. That Esc MUST show `interrupt requested; wait for turn completion before sending` before the reply arrives. One Esc interrupts during a rate-limit wait. Alt+Esc, which a terminal sends for two Esc bytes that arrive together, MUST act as two Esc presses. Any other key clears the pending hint |
| Esc on an empty prompt, while idle | The first Esc shows `Esc again to rewind` in the live row. A second Esc within 2000 ms opens the rewind list of active turns, newest first. |
| Esc, with no turn to interrupt | After a stopped turn the notice reads `stopped; nothing to interrupt`. After a failed turn it reads `failed; nothing to interrupt`. After a lost connection Esc shows the `connection lost` notice again. In an idle prompt with a draft it reads `idle, draft kept; nothing to interrupt`, the draft stays, and no rewind hint shows. In these states Esc sends no `turn/interrupt`, also during a rate-limit wait |
| Ctrl+C twice | Quits. With a draft that holds no text, the first press keeps the draft and shows `Ctrl+C again to exit` in the live row. With a draft that holds text, the first press moves the draft into history and shows `Draft saved to history · Ctrl+C again to exit`. When that draft holds an image, the live row shows `Draft saved to history, images dropped · Ctrl+C again to exit`. A second press within 2000 ms quits |
| Ctrl+R | Opens the history panel of sent prompts. Enter loads the highlighted prompt into the editor. Delete removes it. Shell mode ignores Ctrl+R |
| `/machines [action]` | Opens the [Machines](#machines) panel in Dalgona, even offline. Actions are `status`, `add`, `connect`, `disconnect`, and `select`. Dal runs locally without machine management. |
| `/settings` | Opens the settings panel for the connected machine |
| `/sandbox [mode]` | Shows sandbox status or sets the requested mode for this thread to `read-only`, `workspace-write`, or `off`. An unknown mode MUST show an error that names the three modes. |
| `/run <target> [prompt]` | Calls `dalgona/recipe/run` on an idle, open thread. The target is `boost`, `teamwork`, `swarm`, or a workspace `.star` file. |
| `/model [id]` | `model/list` list panel, or `config/value/write` key `model` |
| Left, Right in the model picker | Step through two or more fixed levels, otherwise move the filter caret |
| Ctrl+T in the model picker | Toggle auto and the last fixed effort when available |
| `/resume [id]` | `thread/list` list panel, or `thread/resume` with turns included |
| `/rename <title>` | `thread/name/set` with the title as `name`. The notice reads `thread renamed to <title>`. Without a title, the TUI MUST send nothing and MUST show `usage: /rename <title>` |
| `/new` | Opens a confirm panel titled `Start a new thread?`. Its body reads `The new thread receives 1 follow-up.` or `The new thread receives <n> follow-ups.` for a nonempty queue. Enter calls `thread/start`. Esc keeps the current thread unchanged |
| `/clear` | Opens `Clear the model context?` for the current thread. Enter calls `thread/clear` with its `threadId`. Esc keeps the current thread unchanged. Success shows `context cleared; thread history kept` |
| `/compact` | Opens a confirm panel titled `Compact the context?`. Its body reads `ctx <pct>% of <window> tokens` when the window is known. Enter calls `thread/compact/start`. Esc keeps the current thread unchanged |
| `/login [provider]` | Login panel. `dalgona/auth/providers` loads the providers. Its methods call `dalgona/auth/start`, `dalgona/auth/submit`, `dalgona/auth/cancel`, and `dalgona/auth/logout` |
| `/tree` | `dalgona/thread/tree` list panel that shows the branch structure. Enter calls `dalgona/thread/leaf/set` |
| `/revert` | Active-path turns from `dalgona/thread/tree`. Enter opens a confirm panel, and its Enter calls `thread/revert`. Esc keeps the turn |
| `/fork` | `dalgona/thread/tree` lists the active-path turns, newest first. Enter calls `thread/fork` with the highlighted turn as `lastTurnId`, then resumes the new thread |
| `/advisor` | `dalgona/advisor/status` opens an advisor list. Enter calls `dalgona/advisor/set` for the whole thread. It turns every advisor on when the highlighted advisor is disabled, and off otherwise. The notice says `advisor on` or `advisor off`. The list closes after a toggle |
| `/advisor status` | `dalgona/advisor/status`. It writes one notice line per advisor with its name, status, model, notes, and token usage |
| `/advisor reset` | `dalgona/advisor/reset`. This command is the only way to reset the advisor. Ctrl+R does not reset it |
| `/mail` | `dalgona/mail/status`. The notice reads `<n> mail pending · <k> automatic mail turns · run-on-mail on`, then ` · <held reason>` when a hold applies. With run-on-mail off, the last part reads `run-on-mail off; run /mail on to answer mail without a prompt` |
| `/mail on`, `/mail off` | `dalgona/mail/set` with `runOnMail`. The notice shows the returned status as `/mail` does. Any other argument MUST send nothing and MUST show `usage: /mail, /mail on, or /mail off` |
| `/review` | `review/start`. The list `Review changes` offers `Uncommitted changes`, which starts at once. `Base branch`, `Commit`, and `Custom` take the text of the input line before Enter sends it. The review runs as a turn on the thread |
| `/copy [code\|cmd]` | `thread/read` with turns included. `/copy` opens the list `Copy to the clipboard`. Enter sends the highlighted text to the clipboard. `/copy code` sends the newest code block and `/copy cmd` sends the newest command, with no list |
| `/preset [name]` | `dalgona/preset/list` picker for 3-role presets, or `dalgona/preset/set` when a name is given |
| `/usage [refresh]` | `dalgona/usage/read` panel showing thread and total USD spend plus provider quota bars |
| `/flow [symbol\|path]` | `dalgona/flow/query` panel listing 1-hop `Untouched` and `Updated` callers |
| `/agents` | `dalgona/topology/read` panel showing workers and opening the topology review via `o` or `Ctrl+O` |
| `/btw [question]` | Zero-journal `dalgona/btw/ask` modal that does not alter transcript rows, scrollback, or prompt history |
| `/undo-files` | `dalgona/thread/undoFiles` dry-run preview followed by an armed confirmation before restoring files |
| `/bug [note]` | Two-tier `dalgona/bug/bundle` flow showing the redacted local bundle first and requiring armed Enter to submit a GitHub issue |
| `/handoff [goal]` | `dalgona/thread/handoff` goal prompt that switches to the returned linked thread |
| `/mcp` | `dalgona/mcp/health`, `dalgona/mcp/toggle`, and `dalgona/mcp/reconnect` panel to inspect, toggle, or reconnect MCP servers |
| `/keywords` | Inspector showing loaded magic keywords and active matches in the current draft |
| Ctrl+G | Opens the prompt draft in `$VISUAL` or `$EDITOR` on local sessions without machine management |
| Shift+Tab | Cycles thinking effort at the prompt, or cycles approval mode when fewer than two effort levels exist |
| `//text` | Sends `/text` as a prompt. A first token that holds a second `/`, such as a path, sends the whole text as a prompt |

Each item of the `/tree`, `/revert`, `/fork`, and rewind lists MUST take one row. It MUST show the turn preview after the sanitizer runs, with each run of whitespace collapsed to one space.

The `/tree` list MUST show each turn one time and MUST build its order from `parentTurnId`. A turn with one child MUST have that child on the next row with the same indent. A turn with two or more children is a branch point. The children of a branch point MUST show the child on the active path first, then the other children in the order of the response. Each child of a branch point MUST start with `├─ `, and the last child MUST start with `└─ `. The rows below a child, to its next branch point, MUST start with `│  ` under `├─ ` and with three spaces under `└─ `. When the thread has two or more first turns, the list MUST show them as the children of a branch point. A turn whose parent is not in the response, or whose parents make a loop, MUST show as a first turn. While the filter holds text, the rows MUST NOT show these prefixes.

The `/copy` list MUST hold one row for each agent message and one row for each fenced code block of an agent message. It MUST also hold one row for the command of each command item. The newest row MUST be first. A row MUST read `Answer · <line>`, `Code <language> · <line>`, or `Command · <line>`, then the count of lines. `<line>` is the first line that is not blank, after the sanitizer runs. A fenced code block starts at a line of three or more backticks or tildes, indented at most three spaces. It ends at a line that holds only the same character, at least as many times, or at the end of the message. An empty code block MUST NOT make a row. The text that the TUI sends MUST be the text of the item as `thread/read` returns it. The sanitizer MUST NOT change it. The TUI MUST send the text with OSC 52 and MUST show `sent <kind> to the terminal clipboard · <n> lines`, where `<kind>` is `answer`, `code block`, or `command`. A text of more than 1 MiB MUST NOT go to the terminal. The TUI MUST then show `<kind> is <size>; clipboard limit: 1 MiB; ask the agent to write it to a file`. The size MUST use MiB with at most three significant digits. A size above the limit that rounds to 1 MiB MUST read `just over 1 MiB`. With no row, `/copy` MUST show `nothing to copy yet; send a prompt first`. `/copy code` with no code block MUST show `no code block to copy yet`, and `/copy cmd` with no command MUST show `no command to copy yet`. Any other argument MUST send nothing and MUST show `usage: /copy, /copy code, or /copy cmd`. A reply for a thread that the TUI no longer follows MUST change nothing.

`/clear` MUST keep the thread ID, settings, visible transcript, prompt history, and queued follow-ups.
On success, the context gauge MUST reset to zero without resetting the thread cost.
The next turn MUST start without earlier conversation or a summary, even after resume.
Clearing MUST NOT call the model. A thread change MUST invalidate an open clear confirmation or pending reply.

While a turn is working or waiting, `/new`, `/clear`, `/resume`, `/fork`, `/compact`, `/tree`, `/revert`, `/review`, `/undo-files`, and `/handoff` MUST NOT send a request. The TUI MUST show `/<name> is unavailable while a turn is <word>; wait for it to finish or interrupt it first`, where `<word>` is `working`, `waiting for approval`, or `waiting for an answer`.

All shared slash panels MUST obey the 78-cell panel width cap and fixed panel row budget.
`/usage` MUST degrade `unavailable`, `error`, or missing provider quotas cleanly as dim `unavailable` text without broken bars.
`/btw` MUST NOT commit transcript rows, append prompt history, or change scrollback state.
`/btw` MUST let the user copy the answer with `c` or insert a quote into the composer with `i`.
`/undo-files` MUST run `dryRun: true` first and MUST NOT restore files until the user confirms an armed panel.
`/bug` MUST create the redacted local bundle with `submit: false` first and MUST require an armed Enter before calling `submit: true`.

A panel that sends one of these requests MUST refuse it in the same way when a turn starts after the panel opened. The rewind list and its confirm MUST NOT send a request while a turn is working or waiting. They MUST show `rewind is unavailable while a turn is <word>; wait for it to finish or interrupt it first`.

`turn/steer` sends `expectedTurnId` set to the active turn.

When the queue holds 32 follow-ups, Alt+Enter MUST show `follow-up queue is full (32); wait for the active turn or press Esc`. After a follow-up is queued, the notice MUST show `queued follow-up <n> of 32`. An unknown slash command MUST stay in the editor and MUST show `unknown command /<name>; start with // to send it as a prompt`. After `/advisor reset`, the notice MUST show `advisor reset; it reviews the current branch at the next turn`.

After `turn/completed`, the client MUST start a queued follow-up automatically only if the turn status is `completed`. After an interrupted or failed turn, the queue MUST stay held and the notice MUST say how to release it. If the turn ends with a missing or unrecognized status, the client MUST hold the queue and show `Unknown`. A later idle notification MUST NOT clear that outcome or release the queue. Only a confirmed completion or an explicit user action such as pressing Enter on an empty prompt MAY release the queue. After a revert, a leaf change, or `thread/reverted`, the TUI MUST show `files changed by later turns are not reverted`.

The interrupt notice MUST end when the turn ends, also when the turn completes or fails before the interrupt takes effect.

A confirmed rewind MUST call `thread/read` with `includeTurns` before it calls `thread/revert`. The turn's prompt is the full text of the first user message of that turn. The sanitizer MUST NOT change it. When the read fails or does not hold the turn, the TUI MUST NOT call `thread/revert` and MUST show `Rewind failed: <cause>` with a recovery action. A confirmed rewind MUST return the turn's prompt to the composer only while the composer is empty. A returned prompt that starts with `/` is sent unchanged until the user edits it. A draft that is not empty MUST stay as it is. The notice MUST then read `Rewound; the editor holds a draft, so the prompt was not restored`.

## Approvals

`item/commandExecution/requestApproval` and `item/fileChange/requestApproval` open the approval card. Requests queue in arrival order, and the card shows the oldest one. A request that joins a non-empty queue MUST NOT change the text on the input line. The title MUST read `Approval · Run command` or `Approval · Apply file changes`. The foreground title MUST show `+N` for the queued requests. When space permits, append the earliest queued question's remaining `m:ss`. An approval MUST NOT acquire a deadline from a queued question. Preserve the count before the queued clock.

The body holds at most six rows and scrolls with `up` and `down`. `up` and `down` MUST move the body by one row and stop when its first or last row shows. The body shows:

- `From thread <id>` when the request comes from another thread.
- `$ <command>` when the request has a command, and `cwd <cwd>` when it names a working directory. A clipped working directory MUST retain its tail and show `...` at the start of the path.
- `reason: <reason>` when supplied, or `Reason not supplied` otherwise.
- The target, thread, sandbox or escalation, and the scope and duration of a thread grant.
- `Timeout never grants approval.` Show the timeout consequence of a queued question separately.
- For a file change, one line `<label> <path> +<added> −<deleted>` for each file, then its diff from the first hunk on. Its diff lines use the columns of Transcript rows. The diff comes from `item/fileChange/patchUpdated` for the same item. A change with `diffOmitted` shows `diff omitted, larger than 1 MiB` instead of its diff.

The card MUST wrap commands across available body rows with a two-cell continuation indent.
When rows overflow, show the exact number of hidden wrapped lines. Show Ctrl+O for full view when space permits.

Approval action rows MUST follow the same wrapping rule as other hints.
During the 500 ms guard the card MUST show `Please wait`, with navigation only, no decision keys and no fill.
When armed, the first row MUST read `y accept · a accept for thread` if both actions fit.
The second row MUST read `n decline · Esc cancel · Tab steer · Ctrl+O full view` when steering is available.
Steering MUST show `Enter steer · Tab card` and `Esc back to card · Ctrl+O full view`.
An available `y accept` MUST carry the only point fill, in the thread hue.
With colour off or insufficient contrast, use bold reverse video instead.

A card with too few rows MUST drop body rows first, then the `y accept` row. The `n decline` row MUST be the last action row to drop. A window of four rows shows the title and the `n decline` row. A window of five or more rows MUST show both action rows.
When no evidence fits, the card MUST withhold acceptance until the user reaches the end of full Review for this request.
Show `Review to end` in place of the unavailable action when that row fits.
A hidden action MUST NOT accept a request, even after Review.
Changes to evidence MUST invalidate completed Review and any pending pointer confirmation.
Refusal MUST remain available without Review when its action fits.
Mouse decisions MUST require two matching clicks within the confirmation window.

When approval hints overflow, the card MUST drop Tab steer before Esc cancel, then shorten Ctrl+O full view to Ctrl+O. If decline and review cannot fit together, the card MUST keep Ctrl+O. Decision keys MUST NOT answer when the card or Ctrl+O cannot fit.

Ctrl+O opens the full review of the card, with the same lines and the full diff. Full review MUST preserve the complete working directory and reason.

When another window settles a request, the TUI MUST remove the card. It MUST show `Approval answered in another window` for `answered`, `Approval dismissed in another window` for `cancelled`, and `Approval closed: the turn was interrupted` for `interrupted`. Any other resolution MUST show `Approval closed: the agent continues without an answer`.

The keys answer `accept`, `acceptForSession`, and `decline`. `n` declines at once, and the response carries no reason. Esc answers `cancel` and MUST send `turn/interrupt` for the thread and the turn of the request. An open list under the card MUST stay open. Each request MUST block until a key answers it, the TUI exits, the connection is lost, or the RPC context ends. A new request MUST NOT replace one that waits. A replay of an open request MUST keep its card and MUST send the next answer to the replayed request. A request that arrives after its `serverRequest/resolved` MUST receive an error answer and MUST NOT open a card. An approval or question request for an ended turn MUST NOT change the state. The result of the `turn/interrupt` that Esc sends MUST change the state only while the TUI tracks the turn of the request. Other server requests MUST fail with an error.

An open approval card, confirmation panel, or newly promoted queued request MUST stay disarmed for 500 ms before decision keys act. Navigation keys, scrolling, free-text question typing, and composer steering MUST work at once with zero keyboard animations or timers. Pressing tab on an approval card toggles keyboard focus between approval actions and composer steering. Sending a steer or pasting into the composer MUST keep the approval open and re-arm its decision guard for 500 ms. Pressing esc while steering MUST return focus to the approval card and re-arm its decision guard without interrupting the turn. A failed steer while an approval waits MUST restore the draft in steer focus. A paste over 1 MiB or arriving behind a modal overlay MUST stay isolated from the composer and re-arm open decision guards. Ending a bracketed paste MUST clear pending paste state and re-arm any open approval, confirmation, or choice card.

A server request whose parameters do not decode MUST receive an error answer. The TUI MUST show `Approval request failed: <cause>. Reconnect and retry the turn.` for approvals and use `Question request` for questions.

## Notifications

The TUI applies these notifications: `thread/started`, `thread/status/changed`, `thread/tokenUsage/updated`, `thread/name/updated` (`threadName`), `thread/reverted`, `turn/started`, `turn/completed`, `turn/plan/updated`, and `dalgona/retry/wait`. It also applies `item/started`, `item/completed`, the three delta notifications, `item/fileChange/patchUpdated`, `serverRequest/resolved`, `error`, `dalgona/thread/childSpawned`, and `dalgona/advisor/note`. The TUI also applies `dalgona/tool/judged`, `dalgona/turn/judged`, and `dalgona/auth/completed`. `dalgona/auth/completed` shows `Signed in to <provider>. Run /model to choose a model` on success, and `Login failed: <error>. Run /login again.` on failure. It ignores unknown methods. The TUI MUST ignore a `thread/status/changed` whose `seq` is lower than the last seen `seq`. `turn/started` clears the notice line. A retry notice MUST end when its `turn/completed` arrives.

While the TUI tracks a turn, it MUST ignore a `turn/completed` or a `dalgona/retry/wait` that names a different turn.
It MUST also ignore an `item/started`, an `item/completed`, or an item delta that names a different turn.
A `turn/completed` that names a different turn MUST NOT change the state, but that turn MUST count as ended.
A turn that ended stays ended for the thread.
The TUI MUST ignore a `turn/started`, a `turn/completed`, a `turn/plan/updated`, a `dalgona/retry/wait`, or an `error` that names an ended turn.
It MUST also ignore an `item/started`, an `item/completed`, or an item delta that names an ended turn.
When a `turn/started` or a `turn/start` result names another turn, the TUI MUST end the tracked turn first.
Ending that turn MUST end its live items, its plan field, and its rate-limit wait.
An `item/started` or an item delta for an item that completed MUST NOT open that item again.

A `/login` response without a URL or a code MUST NOT change the notice line. Its outcome arrives in `dalgona/auth/completed`.
A failed login without error text MUST show `Login failed: unknown error. Run /login again.`.

`turn/plan/updated` MUST print one plan row for each change. The row key MUST be `plan:<turnId>:<n>`, where `n` counts the plan rows of the turn from zero.
A repeated `turn/started` for the tracked turn MUST NOT reset this count.
The row MUST start with `Plan`, then one line for each step.
Each step line MUST show `Done`, `Working`, or `Pending` in the state-word field of [Transcript rows](#transcript-rows), then the step text.
The row MUST show at most five steps, followed by `+N more` under the step text when more steps exist.
The row MUST end with one blank line.
The live row MUST show the plan progress as a field, and `turn/completed` MUST clear that field. `turn/completed` MUST also end each item of the turn that did not complete, except an advisor item. The live row MUST NOT show the activity, text, or running calls of an ended item.
An ended agent message MUST print the text that it streamed as transcript rows.

Deltas append to the live item with the same id.
`item/started` and `item/completed` MUST keep streamed text, and MUST keep streamed output when `item/completed` omits output.
Non-empty output in `item/completed` MUST replace a bounded live command tail.
For non-`ask` dynamic and MCP tool calls with the same tool name, `item/completed` MUST keep started `arguments` when completion omits them.

## Subagents

A running `task` call MUST show `Subagent` as its activity, and the calls field MUST count it.
The `dalgona/thread/childSpawned` notification carries no call id, so the client MUST attach the child ID to the newest running `task` call. A finished `task` call MUST NOT receive a child ID.
At every verbosity, a finished `task` call MUST print one collapsed `Subagent` row without expanding `data` or child links inline.
When a `task` call fails or returns `error`, the collapsed row MUST keep its first visible `error: <text>` or diagnostic line.
Its `Ctrl+O` review entry MUST include full arguments, each live child as `child <id> · /resume <id>`, and the unanchored result text.
Rows loaded from thread history MUST NOT list child IDs, because the thread read carries none.

While subagents are active, the status band MUST show a subagent summary when space permits.
That summary MUST batch rapid worker updates on a 150 ms timer and MUST schedule zero timers when no subagent is active.
A worker entering `Waiting` attention MUST flush immediately ahead of the 150 ms batch timer.
Subagent dock updates MUST NOT rewrite committed transcript rows or vary dock height across ticks.
In the `/agents` panel, pressing `o` or `Ctrl+O` MUST open the full-screen topology viewer in review.
On local Kitty or iTerm2 terminals at least 80 columns wide, the topology viewer MUST render D2 via `internal/dal/diagram`.
SSH, `tmux`, `screen`, narrow windows under 80 columns, and terminals without image graphics MUST use the Unicode lane-tree fallback.

Decoding works as follows:

- The three delta notifications are the hot path. They are read with `encoding/json/jsontext` tokens and unquoted into one reused buffer. The text is then appended to per-item byte buffers.
- Other notifications and responses decode through the `internal/dal/rpc` types with `encoding/json/v2`.
- Unknown fields MUST be ignored.

Settled item status labels MUST use the state words in this table. Any other status MUST show whole, as sent.

| Status | State word |
|---|---|
| `completed` | `Done` |
| `failed`, `systemError` | `Failed` |
| `declined` | `Declined` |
| `inProgress`, `active` | `Working` |
| `awaitingApproval`, `waitingOnRequest` | `Waiting` |
| `interrupted` | `Stopped` |
| `timedOut` | `Timed out` |
| `idle`, `notLoaded` | `Ready` |
| `disconnected` | `Offline` |

The TUI also applies `dalgona/tool/judged` and `dalgona/turn/judged`. A judged notification MUST print at most one row. Its key MUST be `review:<threadId>:<turnId>:<itemId>` for a tool verdict, and `review:<threadId>:<turnId>` for a turn verdict. The row MUST read `review`, two spaces, the summary, two spaces, and the paths joined with `, `. The row MUST show at most three paths. More paths MUST end the row with `+<n> more`. A `flagged` row MUST use the warning text role. An `error` row MUST use bold failed text. An `uncertain` row MUST use dim text, and it MUST print only at verbosity `high`. A `clean` verdict MUST print no row. These notifications are live only, so `thread/read` history MUST NOT show a review row.

A judged row MUST add attribution lines when the notification names an answering model. The lines MUST start under the summary and MUST wrap within the window. The text MUST read `judged by <model>`. A notification with `fallback` MUST add `(fallback from <fallback>)` after the model. The `fallback` text names the primary model and its failure. A notification with `judges` MUST list each distinct answering model in part order, separated by `, `. The row MUST NOT show `mixed` as a model. An `error` row MUST read `judge failed: <model>` in place of `judged by <model>`. A `by` of `judge` names no model. The row MUST then add no attribution lines. The TUI MUST sanitize the attribution text and MUST replace each line break in it with a space.

## Title and notifications

The window title MUST read `<product> · <title> · <state word>`. When the client shows a machine label, the window title MUST read `<product> · <machine> · <title> · <state word>`. The TUI MUST request focus reports.

A desktop notification MUST be sent only while the window is blurred and the `notifications` setting is true. The TUI MUST send a bell when `TMUX` is set. Otherwise it MUST send OSC 99 when `TERM` is `xterm-kitty`, OSC 9 when `TERM_PROGRAM` is `iTerm.app`, `WezTerm`, or `ghostty`, and a bell.

A turn end MUST notify with `<product>: <word> · <title>`, where the word is `Done`, `Failed`, `Stopped`, or `Unknown`.

When the client shows a machine label, each desktop notification MUST start with `<machine>:` in place of `<product>:`.

An approval request for the followed thread MUST notify with `<product>: Waiting for approval · <title>`.

## Advisor notes

`dalgona/advisor/note` prints one faint card to scrollback: `advisor · <severity>: <note>`. When the advisor's name is not `advisor`, the card starts `advisor <name> · <severity>: <note>`. The severity is always text.

Each note also arrives as a `dynamicToolCall` item with tool `advisor`. That item MUST NOT appear among the live items. On completion it MUST NOT print, so each note prints once. In history from `thread/read`, the item prints as the same card. Its severity and advisor name come from `arguments`, and the note comes from the output. An item with unreadable arguments prints as a plain tool item.

## Failures

Every error notice MUST name a recovery action.

- A malformed notification shows `protocol error in <method>: <cause>; reconnect with /resume <thread> or use /new`.
- A held notification that does not decode when the resume replays it shows the same notice.
- An `error` notification with `willRetry: false` sets `failed` and shows `error: <message>; retry the turn, /resume <thread>, or /new`. With `willRetry: true`, the state is unchanged and the notice is `error: <message>; retrying the turn, no action needed`. That notice MUST end when the turn completes, and a failure notice of the same turn MUST stay. Before the failure notice prints, the client MUST print the streamed text of each open answer.
- With no thread yet, `/resume <thread>` in these notices reads `/resume`.
- An advisor command that fails with `-32001` shows `advisor unavailable: <message>; set [advisor] enabled = true in config.toml, then restart dalgona`. Any other advisor failure shows `Advisor request failed: <cause>. Retry the /advisor command.`.
- A mail command that fails with `-32601` shows `mail unavailable: this server has no postbox; open the thread in dalgona`. Any other mail failure shows `Mail request failed: <cause>. Retry the /mail command.`.
- A settings save rejected with `-32602` shows `Could not save settings: <cause>; check your edits before saving again` in the open panel.
- Any other failed settings save, except a version conflict, shows `Could not save settings: <cause>; press Enter to try again` in the open panel.
- After the panel closed, a failed settings save shows `Could not save settings: <cause>; run /settings and save again`.
- A failed `dalgona/auth/cancel` shows `Could not stop sign-in: <cause>. Run /login again.`. A start call that fails after Esc shows `Login failed: <cause>. Run /login again.`.
- A failed `turn/start` or `turn/steer` returns its text to the composer ahead of any newer draft. A returned text that starts with `/` is sent unchanged until the user edits it. A failed follow-up returns to the head of the queue. A failed `turn/start` sets `failed`. A failed steer keeps the turn state. The next item gives the one exception.
- On a remote machine, a `turn/start`, `turn/steer` or follow-up call that fails with no JSON-RPC error reply has an unknown outcome. The TUI MUST NOT return its text to the composer or to the queue, because the server can have applied it. The TUI MUST set `failed` for all three. The notice MUST read `<op> outcome unknown; inspect the thread before sending again. The text is in history.`, where `<op>` is `send`, `steer` or `followup`.
- A tool declined because of a new instruction MUST report `Declined: replaced by your new instruction`.
- A prompt sent before a thread exists stays in the composer with `thread is not ready; wait for startup or use /new to retry`.
- A failed keyword list MUST NOT block prompting.
- An interrupt result for an earlier turn MUST NOT change the current state, and it MUST show no notice.
- A failed `turn/interrupt` shows `Interrupt failed: <cause>. If the turn is still running, press Esc twice.`. The state stays as it was.
- Unless another message is specified, operation errors MUST name the action, cause and recovery without an RPC code or internal operation identifier. A failed resume MUST show `Resume failed: <cause>. Run /resume to pick a thread, or /new.`
- When a global preset fails for missing credentials, show only the provider’s sign-in command as recovery: `/login <provider>`.
- An unknown preset MUST show `Preset failed: unknown preset <name>. Run /preset to list presets.`
- If the turn ID is unknown, the TUI MUST defer the interrupt until `turn/start` returns the ID, then send it once. If the start fails, the TUI MUST discard the deferred interrupt.
- A lost connection MUST end a rate-limit wait and MUST clear a pending key hint. It MUST keep the follow-up queue and the composer draft.
- A lost connection MUST close every open approval and question card. It MUST answer each open request with an error.
- Esc in `disconnected` MUST show the `connection lost` notice again. It MUST NOT send `turn/interrupt`.

## Untrusted text

Every terminal rendering path MUST use the same safe presentation layer.
Its display copy MUST NOT replace canonical input, stored drafts, request arguments, selected option labels, paths, or decoded protocol text.
Accepted terminal controls and directional controls MUST use visible escapes under [input-text.md](input-text.md). They MUST NOT execute terminal actions.
U+2028 and U+2029 MUST also use visible escapes, because the TUI starts a new row only at LF.
Private-use scalars, noncharacters, combining marks, variation selectors, joiners, and emoji sequences MUST remain in canonical text.
Missing glyphs MUST use the shared display fallback without deleting or replacing the source scalars.
The presentation layer MUST suppress terminal escape sequences in streamed command and model output.
It MUST remove only the escape sequence, and the text after the sequence MUST show.
A terminal control string MUST end at BEL, ESC followed by backslash, or UTF-8 U+009C, even across deltas.
A carriage return directly before a line feed MUST show as that one line break.
This MUST also apply when the two characters arrive in different deltas.
It MUST NOT normalize rendered text after the editor has measured source positions.

Input decoding MUST retain incomplete UTF-8 sequences across read chunks. A malformed committed input MUST fail before it changes the draft.
On Windows, Ultraviolet `conInputReader` bypasses raw paste validation for console input.
For raw output streams, the display MAY replace each invalid UTF-8 byte with U+FFFD. That display replacement MUST NOT enter canonical input.
A raw byte from 0x80 to 0x9F MUST NOT pass as a C1 control.

The presentation layer covers:

- Each delta of reasoning and command output text, as it is appended.
- The agent message text, sanitized after each delta from all deltas received so far.
- The text, command, working directory, tool, server, status, file change path, and diff of an item, when it starts or completes.
- The thread name, title, and id.
- Each plan step.
- Each error message.
- Each advisor note, with its advisor name and severity.
- The display name of a model, the title of a thread, and the preview of a turn, in a picker.
- The thread id, command, and reason of an approval request.
- Display copies of pasted and typed text in every field.
- The URL and code of a login.

## Width

The client MUST measure text with the width method of its renderer.
Wrapping, clipping, selection, caret placement, and hit testing MUST share one terminal width profile and one source-to-display position map.
Rune counts, UTF-8 lengths, and grapheme counts MUST NOT substitute for terminal cell widths.
The profile MUST cover ambiguous width, joined emoji, combining sequences, tabs, and visible control escapes.
The profile has two width methods, the scalar method and the cluster method.
The scalar method MUST add the `wcwidth` cells of each Unicode scalar. In this method, a joined emoji takes the cells of all its parts.
Both methods MUST count a conjoining Hangul syllable as two cells, including decomposed syllables.
The cluster method MUST divide text into extended grapheme clusters under Unicode Standard Annex 29 and MUST give each cluster one width. In this method, a joined emoji takes two cells.
The client MUST start with the scalar method and MUST query terminal mode 2027.
When the terminal reports mode 2027 as set, reset, or permanently set, the client MUST change to the cluster method.
Any other report MUST keep the scalar method.
In the two methods, an East Asian Ambiguous character MUST take one cell by default.
A tab MUST count as the cells to the next 8-cell stop, counted from the first cell of the text that holds it.
A newline MUST restart the count of stops.
A row that the client prints or draws MUST hold spaces in place of each tab.
A wrapped row MUST NOT exceed the wrap width in cells of that method.
A cluster wider than the wrap width MUST take a row of its own, and only that row MAY exceed the wrap width.
A wrap break MUST NOT fall inside a grapheme cluster.
A wrap MUST NOT drop a cluster other than the spaces at a break.
A row cut to fewer than 3 cells MUST keep whole clusters and MUST NOT show an ellipsis.
The composer MUST count its stops from its first text cell after the prompt.
A wrapped row MUST continue the count of stops from the row before it.
The cursor MUST sit after the spaces of a tab that precedes the caret.
A user whose terminal draws East Asian Ambiguous characters two cells wide MUST set `RUNEWIDTH_EASTASIAN=1`.
The client MUST read `RUNEWIDTH_EASTASIAN` one time, when it starts. With a true value, an East Asian Ambiguous character MUST take two cells in the two methods.
Changing that profile MUST rebuild layout without changing canonical input.
Supported terminal profiles MUST pass the shared cell-geometry checks. A missing glyph or width mismatch MUST NOT corrupt the input buffer.

## Theme

The `theme` setting MUST be `auto`, `auto-soft`, `day`, `soft-day`, `night`, or `soft-night`.
`auto` MUST show `night` on a dark terminal and `day` on a light one.
`auto-soft` MUST show `soft-night` on a dark terminal and `soft-day` on a light one.
The client MUST learn the background from the terminal's reply to a background colour request.
Until that reply arrives, `auto` and `auto-soft` MUST use default ink.
The client MUST use default ink for unreadable pairs and apply new colours only to the dock and future rows.
`NO_COLOR` with any non-empty value MUST turn colour off.
The terminal MUST use explicit ANSI256 indices and restrict ANSI16 colour to redundant marks and signs.
The ASCII profile MUST suppress colour.
Without colour, the terminal MUST keep bold and reverse video and reserve the faint attribute for decoration.
Without colour, Markdown MUST use the no-TTY style.
Without colour, emphasis and strong text MUST use bold without visible markers.
Asterisks MUST allow punctuation inside emphasis beside Chinese, Japanese, or Korean characters.
Only runs of exactly two tildes MAY mark strikethrough.
Inline code MUST use no marker.
The client MUST paint text in the text, dim, accent-text, and failed-text roles.
An error notice MUST be bold in the failed-text role.
The client MUST paint the `Offline` state word in the warning-text role.
The client MUST paint the `Failed` state word in the live tag in bold failed-text, with no fill.
The client MUST paint added diff lines in the added-text role, and removed diff lines in the failed-text role.
A row written before the theme is known MUST NOT use a colour.
Before the theme is known, accent-text and failed-text MUST be bold.
A theme change MUST NOT rewrite a written row.

## Transcript rows

A finished item MUST print once as a row.
The client MUST identify an item by its thread, turn, and item ID, encoding separators so scoped IDs do not collide.
The turn of a streamed item MUST come from the notifications of that item, not from the tracked turn.
The same item ID in a later turn MUST print as a new row.
A replay of a printed turn and item MUST NOT print again.
An agent message MUST print as Markdown, with no row.
Each rendered Markdown block MUST start every row after a gutter of two cells, its first row included.
When the text of an answer starts to stream, the client MUST first print each reasoning row of its turn that is still open.
The rendered text of a Markdown block MUST NOT begin or end with a blank row.
A rendered Markdown row MUST NOT end with a space.
One blank row MUST follow the rendered text of each Markdown block.
With colour on, Markdown MUST use only the text, dim, faint, and accent-text roles. It MUST NOT paint a background.
An open fenced code block MUST stay in one mutable streaming block until its closing fence or answer end. Finished code blocks MUST remain immutable and print each row after the gutter as typed. Each code row MUST wrap inside the rest of the row. Opening and closing fence delimiters and info languages MUST be dim.
One blank row MUST follow the closing fence row.
Every other transcript row MUST also start after the gutter of two cells.
This applies to item rows, plan rows, advisor cards, review rows, question entries, notice rows, and diagram cards.
Only a row mark, such as `$` before a command, MAY use the gutter.
Once the theme is known, a command mark MUST be bold, a failed non-zero exit MUST be bold failed-text, and command output MUST be dim.
File change counts MUST paint additions in bold added-text and deletions in normal-weight failed-text when they fit the meta field.
The prompt row starts with the prompt mark instead.
The state column MUST start with a mark or two blank cells.
The state-word field MUST be 9 cells wide and end with a space.
The label MUST print in full up to 20 cells, and one space MUST follow it.
A command item MUST use the `$` mark and the label `Shell`.
A file change that lists no file MUST use the label `Change`.
A nonempty meta field MUST occupy 9 cells, and a nonempty duration MUST occupy 8 cells, right aligned.
An empty meta or duration field MUST take no cells at any window width.
The subject MUST follow the label and its space, or the state column when no label shows.
Body lines MUST start under the label and wrap inside the rest of the row.
In a row with no label, body lines MUST start under the subject.
Every row body MUST therefore start 11 cells from the left edge.
A state word wider than 8 cells MUST widen its field for that row.
The client MUST NOT cut a state word, and body lines MUST still start at cell 11.
A number that does not fit the meta field MUST print in whole thousands with `k`, as in `12k lines` or `+12k −3k`.
The client MUST NOT cut a digit.
On narrow rows, the client MUST drop the duration and non-error meta before cutting the subject.
A failed non-zero `exit <n>` meta MUST stay visible on narrow rows.
If a pending collapsed tool row exceeds a narrowed window before printing, the client MUST re-render it as one closed line.
The client MUST count output lines after it removes anchor lines.
Output with no visible character MUST print no body.
A tool output line shaped `[<path>#<tag>]` or `[<path>@<ref>]`, where `<tag>` is a hashline tag and `<ref>` is a snapshot reference, MUST NOT print.
A row MUST end with one blank line.
The state word MUST be `Done` for `completed`, `Failed` for `failed`, `Declined` for `declined`, and `Working` for `inProgress`.
A failed row MUST show `Failed` in bold failed-text, with no background.
Every settled tool item (`commandExecution`, `fileChange`, `mcpToolCall`, and non-advisor `dynamicToolCall`) MUST print one collapsed row at every verbosity.
The collapsed row MUST hide output, diff, and argument bodies on both successful and failed calls.
For `Failed` or `Declined`, the collapsed row MUST append the first non-blank visible diagnostic to the subject.
The separator MUST be ` · ` or ` : ` in ASCII mode.
When a server omits tool arguments with `Arguments unavailable`, the collapsed row MUST show `Arguments unavailable` without inventing arguments.
A successful `todo` call MUST NOT print a tool row.
At every verbosity, a nested tool call MUST print its own collapsed row under its `<run>/<n>` item ID.
An `eval` item MUST print one collapsed row with its state word and code line count when arguments decode.
In `Ctrl+O` review, an `eval` entry MUST show its first code line as subject, full code in detail, and full output.
A failed `eval` review body MUST show printed lines followed by the error message without the JSON envelope.
The message MUST preserve line breaks and include the stage unless it is `run` or absent.
An `ask` tool item MUST show `Ask` as its live activity and print one collapsed `Ask` row at every verbosity.
Its `Ask` row and `Ctrl+O` review entry MUST show only its state word plus any matching same-turn offer count and resolution.
Once printed, an `Ask` row MUST stay immutable and MUST NOT infer an outcome or reuse offer facts across turns.
An `Ask` row and its review entry MUST NEVER disclose arguments, questions, options, drafts, answers, outputs, spills, or attachments.
A `fileChange` item MUST print one collapsed row with its change label, path, and counts, or `Changed` and `<n> files · <path>` for multiple files.
A declined `fileChange` without changes MUST show its first proposed path (or `<n> files · <path>`) and decision reason on one collapsed row.
Diff hunks and `AST ·` headers MUST NOT expand in the collapsed transcript row at any verbosity.
In `Ctrl+O` review, a `fileChange` MUST show one row per file with counts, or one `Declined` row per proposed path with reason.
When an AST diff summary is available, `Ctrl+O` review MUST render the `AST · <summary>` header above the verbatim unified diff.
A file change whose diff the server omitted MUST show `diff omitted` without counts in its collapsed row, and `diff omitted, larger than 1 MiB` in `Ctrl+O` review.
A diff line in a hunk MUST show the old line number, the new line number, and the sign, then its text.
The client MUST count these numbers from the `@@ -a,b +c,d @@` header of the hunk. A count that the header does not show is 1.
A hunk ends when its lines use the counts of its header.
An added line MUST show no old number, and a removed line MUST show no new number.
A `\ No newline at end of file` line MUST show no numbers.
Each number column MUST be as wide as the largest line number of the file, and one space MUST follow it.
Once the theme is known, hunk headers MUST be bold dim. Line-number gutters, no-newline notes, and context lines MUST be dim.
Lines before the first hunk and after the end of a hunk MUST show dim, with no number columns.
A hunk header that the client cannot read MUST NOT stop the diff. The lines of that hunk MUST show their signs and no numbers.
A diff with no readable hunk header MUST show no number columns.

## Diagrams

A fenced code block with info `mermaid`, `d2`, or `svg` MUST print as a diagram card, not as code lines.
The fence MUST buffer until its closing marker before it prints.
A `mermaid` or `d2` card MUST default to width-fitted Unicode box art under a `diagram <kind> · <n> rows` header.
Box art lines MUST NOT exceed the available body width.
Mermaid box art MUST narrow with `mermaidascii` max width, and D2 box art MUST adapt its ASCII scale to fit.
An `svg` fence, an over-wide drawing, or a failed render MUST print `diagram <kind>: render failed · source shown` followed by the source.
Every render MUST run inside a killable `--diagram-worker` subprocess with a 2 second limit.
When the limit expires, the client MUST kill and reap the worker subprocess so its resources are freed.
A renderer that panics MUST count as a failed render.
The client MUST run at most two diagram workers at a time, of every kind together.
A render that waits for a worker slot MUST count the wait in its 2 second limit.
The client MUST cache rendered diagrams by content hash in a bounded LRU cache so repeated renders and review mode switches are instant.
When the terminal supports Kitty graphics or iTerm2 inline images, the worker MUST rasterize PNGs at `20x40` HiDPI cell geometry through `internal/dal/svgrender`. Mermaid and D2 renders MUST map strictly to the four active design palettes (`night`, `soft-night`, `day`, `soft-day`) with no purple or mauve fallback.
Kitty diagram images MUST use Unicode placeholders (`U=1`) with quiet mode (`q=2`) and atomic upload. Their image IDs MUST be `10000` or greater.
On exit, the client MUST emit Kitty `d=i` deletion commands for every uploaded diagram image ID.
A source of more than 16384 bytes MUST NOT reach a worker. It MUST print `diagram <kind>: too large to draw · source shown` followed by the source.
The client MUST run each render outside the update loop. A key, a tick, or any other message MUST NOT wait for a render.
A row committed while a diagram renders MUST wait for the diagram card. Waiting rows MUST print once, in the order of their commit.
A diagram card MUST print once, also when the followed thread changes before the render ends.
The review header MUST count the rows that wait behind a diagram as waiting rows.
While a diagram renders, the review MUST show its entry as `diagram <kind> · drawing` followed by the source. The review MUST show the card when the render ends.
With a window height above 0, quit and suspend MUST wait for a diagram that renders and for the rows that wait behind it. A diagram MUST NOT hold them for longer than the 2 second render limit.
A fenced block still open when the answer finishes MUST print its buffered lines as code.
A diagram worker MUST NOT write its logs to the terminal.

## Verbosity

The `verbosity` setting MUST be `low`, `medium`, or `high`, and its default MUST be `medium`.
At every verbosity, each settled tool item MUST print one collapsed row in arrival order with hidden bodies on successful and failed calls.
There MUST be no low-verbosity tool group line.
Failed tool calls MUST preserve their status, non-zero exit code, and first visible diagnostic line on that collapsed row.
A completed unspilled `read` call MUST show `N lines` in meta, with `0 lines` for empty or blank output.
Other completed unspilled generic dynamic tool calls with visible output MUST show `N lines` in meta, using singular `1 line`.
For unknown item types, previews MUST keep the first three lines at low and medium verbosity and all lines at high verbosity.
A failed unknown item MUST instead keep the last ten lines at every verbosity.
A preview MUST omit lines only when it can replace at least two lines with their count and a Ctrl+O hint.
At `low` and `medium`, the client MUST write reasoning as one line, `Thinking · N lines · ctrl+o`.
At `high`, the client MUST write reasoning as a `Thinking` row with its full dim body, and MUST print `uncertain` review verdicts.
Plan rows MUST show up to five single-line steps plus `+N more` in scrollback at every verbosity, and every step in full in review.
Local `!` and `!!` shell results MUST print one collapsed row at every verbosity and store the full command and output in review.
A local shell call that fails with an RPC error MUST print `Failed` with its error body inline and its full command in review.
`ctrl+o` MUST open the full text of an item at every level, except private `ask` items.
For every non-`ask` item, the review entry MUST hold its full render at every level.
The full render MUST include every output line, even on failures, the full diff with any AST header, and every plan step in full.
When the subject was cut, the full render MUST include the whole command, directory, path, eval code, task prompt, child links, or tool arguments.
Anchor lines MUST NOT appear in the review entry.
When a non-`ask` item names a spilled output, its review entry MUST end with `Full output unavailable in this review` and `full output spilled to <path> · <n> bytes · sha256 <hash>`.
Each image attachment on a non-`ask` item MUST add the line `image <name> · <mime> · <n> bytes · <path>`.
A `data:` URL MUST NOT print.

## Motion

The client MUST run one tick chain for motion.
The chain MUST run only for a live turn, an active retry wait, or a question with time left.
An expired question MUST stay open without scheduling more ticks of its own.
Stale spinner ticks MUST NOT advance animation or alter active tick tracking. Environment motion updates MUST reset active tick tracking.
Ending a turn, failing without retry, returning to idle, switching threads, losing a connection, or exiting MUST clear turn, retry, and spinner timers.
Only the Working mark MUST alternate every 500 milliseconds, between U+25AA and U+25AB or ASCII `*` and `o`.
Keep the mark solid when `reduce_motion` is true or either `DAL_NO_MOTION` or `NO_MOTION` is nonempty.
Elapsed time, retries and question countdowns MUST continue to update once per second under reduced motion.
Environment overrides MUST NOT change the saved preference.
The elapsed time of a turn MUST start at zero when the client sends the turn. A turn the client did not send MUST start at zero when its `turn/started` arrives. The client MUST NOT take the start from the whole-second `startedAt` of `turn/started`. The elapsed time MUST NOT show the age of an earlier turn.
A rate-limit wait MUST show `rate limited · retrying in <m>m <ss>s · esc stops`, updated each second.
The countdown MUST round the remaining time up to the whole second, so it reads `0m 00s` only once the wait has passed.
The countdown MUST clamp at `0m 00s`. Only the matching zero report, the end of the turn, or a lost connection MUST close the wait.
While leaving the interface or outside an active turn, the retry countdown MUST stop.
Elapsed text MUST keep its cells, so a change of value moves no other field.

The elapsed time MUST show `<n> ms` under one second, `<s>s` under one minute, `<m>m <ss>s` under one hour, and `<h>h <mm>m` from one hour. Above 99 hours and 59 minutes it MUST show `99h 59m`.

## Frame budget

A frame is one update and the view after it.
At 100 columns and 36 rows, on a thread of 1000 turns, a frame MUST take 16.7 ms or less.
The work of a frame MUST NOT grow with the length of the thread or with the length of a review entry.
The review MUST wrap only the source lines of the rows that it shows.
A Markdown block of more than 2 KiB MUST render outside the update loop.
Rows committed after that block MUST wait for it, and they MUST print once, in the order of their commit.
With a window height above 0, quit and suspend MUST wait for that render and for the rows behind it.
The task that reads notifications from the connection MUST decode and sanitize each `item/completed` notification before the update loop gets it.
The update loop MUST get notifications and server requests in the order that the connection read them.
While an inline print or frame settle wait stays stalled beyond 1 s, a generation-scoped watchdog MUST clear the stuck flag and resume draining. Recovering a stalled print or settle wait MUST also unblock pending quit or suspend transitions. Stale watchdog checks MUST change nothing, and an idle loop MUST schedule zero watchdog timers. An update cycle taking 2 s or longer MUST record a UI loop stall count without clobbering user notices.

Status: `BenchmarkFrame` benchmarks in `internal/dal/tui/frame_budget_test.go` measure frames at 100 columns and 36 rows.
The measurement used an Intel Xeon Gold 6138 at 2.0 GHz under shared load.
A key on a thread of 1000 turns took about 0.1 ms.
A delta of a 4 MiB answer took about 0.2 ms, for Markdown blocks and for one long line of wide characters.
A delta that closes a 64 KiB table took about 0.7 ms.
With the render in the update loop, it took about 430 ms.
On a review entry of 50000 lines, a scroll took about 1.9 ms and a resize about 3.5 ms.
A change to that entry took about 2.4 ms.
When the review wrapped the full entry, a resize took about 530 ms.
The completion of a 4 MiB answer of wide characters took about 5 ms after its last block closed.
With the decode and the sanitize in the update loop, it took about 165 ms.
The task that reads notifications does that work, and the notifications after the completion wait for it.
`TestNotificationBurstKeepsWireOrder` sends small notifications, 1 MiB completions, and server requests together, and the update loop gets them in the order of the connection.
The close of a block that is one line of 4 MiB still occurs in the update loop and takes about 90 ms.

## Keyword mark

The server finds keywords. The TUI MUST NOT match keywords itself. The rules are in [keywords.md](keywords.md).

Each change to a non-empty draft MUST start one 120 ms timer. The timer MUST NOT join the motion tick chain. A timer that fires after a newer change MUST send nothing. A timer that fires for the newest change MUST send `dalgona/keywords/match` once with the draft. A change that empties the draft MUST send nothing. Shell input mode MUST skip keyword matching and highlights. The TUI MUST NOT send a draft over 64 KiB, which the server refuses under [protocol.md](protocol.md). The request kind MUST be `steer` while a turn runs or awaits approval, and `prompt` otherwise.

The composer MUST show marks only for the draft that the newest accepted `dalgona/keywords/match` reply matched. A reply MUST be dropped when it is not the newest request or its text differs from the draft.

A keyword mark is bold. It is also underlined once the theme is known. It MUST take the accent color only when color is on. The mark MUST NOT change the visible text, and it MUST NOT depend on color alone.

A completed user message MUST show the marks listed in its `keywords` member. A cursor inside a marked word MUST split the mark around the cursor. The mark has no animation and schedules no tick.
Keyword byte spans MUST pass the offset checks in [input-text.md](input-text.md) before conversion to rune or cell positions.
An invalid or stale mark MUST leave the original text visible without marks. It MUST NOT introduce replacement characters or split an editable cluster.

## Questions

The TUI MUST advertise `initialize.capabilities.structuredAsk: true` under [Ask tool](ask.md#offer-and-reply).
An `item/tool/requestUserInput` request joins the decision queue behind earlier approvals and questions, and the card shows the oldest open decision.
An empty question request MUST return `{"answers":{}}` without opening a card.
A request with host clock fields and per-question `default` objects MUST open the structured Ask card.
An untimed legacy or host prompt without those fields MUST open the basic prompt card.
Before expiry, an unsent question card MUST use `needs an answer` as its live activity.
After submission and before expiry, the activity MUST read `for the server` until confirmation.
At expiry, the live row MUST show `Waiting for the host` with one `Waiting` word.
A question request that the TUI accepts MUST send `<product>: Waiting for your answer · <title>` when notifications are on and the window is blurred.

### Structured Ask

Structured model offers MUST follow [Ask tool](ask.md) and [Protocol](protocol.md#server-requests).
The client MUST capture monotonic receipt time when the wire request arrives and compute the deadline from `max(0, expiresAt - serverTime)`.
A queued or replayed structured offer MUST keep its original monotonic deadline.
While earlier decisions stand in front of queued structured offers, the live row MUST show `<n> queued · <clocks>`.
The card header MUST show the current page title and a `M:SS` countdown rounded up to whole seconds and clamped at `0:00`.
At width 25 or wider, the header MUST show `<i/n> · <clock> left` on question pages and `<clock> left` on other pages.
Unsent cards of four or more rows and sent cards MUST show `Recommendations apply at timeout` in the footer before `0:00`.
On shorter unsent cards without a notice or hint, the live row MUST show `Recommendations apply at timeout`.

Only explicit offered `default.picks` and nonempty `default.text` MAY preselect answers or show a bold accent `Recommended` badge.
Focus (`●`) and option order MUST NOT imply a recommendation.
Each question page MUST show one question, its optional context, and either choices or a typed editor.
Typed editors MUST label `Text`, `Multiline text`, `Number`, `Range`, `Date (YYYY-MM-DD)`, `Email`, or `URL`, plus offered `min`, `max`, and placeholder.
Choices MUST use `( )`/`(x)` for single or boolean questions and `[ ]`/`[x]` for multi-select, plus `Other` when `isOther` is true.
The focused option MUST show its description, any option note when picked, and its preview, or `No preview` when another option has a preview.
Boolean questions MUST accept `y` and `n` to choose and advance, forbid `Other` and multi-select, and require a verdict or Skip when unmarked.

On a question page, `↑`/`Shift+Tab` and `↓`/`Tab` MUST cycle focus, and digits `1-N` or `Space` MUST choose or toggle.
`Enter` or `→` MUST advance, and `←` or `Esc` MUST step back to the previous question or to Review while revising.
`s` MUST mark only the current question locally skipped and advance without dismissing the batch.
`n` or `a` (boolean uses `a`) MUST edit the question note, and `o` MUST edit an option note only for a chosen option.
`e` MUST edit an editor or `Other`, and `PgUp`/`PgDn` MUST scroll.
`p` MUST open the scrollable preview sub-panel, and `?` MUST open the scrollable actions sub-panel.
Clearing `Other` MUST remove it without restoring recommendations, and typed `Other` text MUST NOT match option labels.
While editing a field, the input line MUST show `Answer: `, `Other: `, `Note: `, or `Option note: `.
Edits MUST apply `internal/dal/textinput` grapheme boundaries, newline folding, NUL rejection, and the 2000-scalar limit, reporting rejections as `Edit refused: <cause>`.
`Ctrl+U` MUST clear the field, `Enter` MUST insert a newline in `textarea` (`Esc` finishes), and `Enter` in single-line `text` MUST advance.
While editing, shortcut letters such as `s`, `d`, and `n` MUST stay literal text.
Before advancing, the client MUST check that the current non-skipped question has a valid answer, date `YYYY-MM-DD`, or finite bounded JSON number.
When a structured Ask arrives over a non-empty composer draft, focus MUST start in composer steering (`Tab answer`).
Pressing `Tab` or `Esc` MUST return focus to the Ask card and re-arm the 500 ms guard.

Advancing past the last question MUST open `Review · 1 question` or `Review · <n> questions`, even for a single question, without submitting.
Review MUST list each question header, its status (`Recommended`, `Edited`, `Skipped`, or `Unanswered`), selected answers, notes, and `Submit`.
In Review, `Enter` or `e` on a question MUST reopen it for revision.
Pressing `Enter` on `Submit` MUST check every question, reopening the first invalid one for revision, before sending the structured JSON reply.
The primary action hint MUST carry the view fill once armed and show dim `arming…` without fill during the 500 ms disarm window.
Decision keys MUST NOT act when window height is under four rows or panel width is narrower than `Enter Submit`.
Pressing `d` MUST open `Dismiss questions?` (`Enter Dismiss · Esc keep`).
Outside editing and revision, pressing `Esc` on the first question MUST dismiss immediately when unedited, and MUST open `Dismiss questions?` when any edit exists.

After sending a reply or dismissal (`{"answers":{}}`), the card MUST stay open showing `Answer sent` and ignore action keys until resolution or correction.
A replay of an open structured Ask MUST keep the card, `sent` state, draft, and original deadline.
A matching `warning` with `reason`, `message`, and structured `field` path MUST reopen that question or Review and keep the draft and deadline.
That warning MUST show the error in bold failed text and re-arm the 500 ms guard.
A warning for another thread or request, or after `serverRequest/resolved`, MUST change nothing.
The host alone decides expiry.
At or after `0:00`, the card MUST show `0:00` and `Waiting for the host`.
When zero rows show or a mouse hint waits at `0:00`, the live row MUST show `0:00 · Waiting for the host`.
At or after `0:00`, the client MUST NOT close the card or send defaults, drafts, replies, or dismissals.
Any late correction warning arriving at or after `0:00` MUST keep edits local and unsent.
On `serverRequest/resolved`, the client MUST close the card, discard private drafts, and show `Question answered`, `Question dismissed`, `Question timed out`, `Question closed: the turn was interrupted`, or `Question closed: the agent continues without an answer`.
Structured Ask MUST NOT append local submission rows or timeout rows to scrollback.
Raw Ask inputs, drafts, options, selected answers, notes, outputs, and attachments MUST stay out of generic records, review, `/copy`, and search.

### Basic and host prompts

Untimed legacy and host prompts (including `Sandbox` for `sandbox_choice` and `Sandbox access` for `sandbox_root_grant`) retain the basic prompt card.
Its title MUST read `Question <i> of <n> · <header>`.
Basic prompts without explicit defaults MUST NOT display a `Recommended` label.
Rows mode moves with `up`, `k`, `down`, and `j`, `tab`/`right`/`l` moves forward, and `shift+tab`/`left`/`h` moves back across questions and Review.
Digits pick an option, and `space` toggles a multi-select option.
`enter` picks and advances in single-select or advances in multi-select, and opens Review on the last question.
On Review, `enter` submits, `s` submits from every tab in rows mode, and `esc` dismisses the card.
Basic question cards MUST disarm option selection, toggles, submission, and dismissal for 500 ms on arrival and warning reopen.

Review shows each question header in bold and its answers in option order, joined with `; `, or `(no answer)` in dim text.
Its title reads `Review · <n> questions`, or `Review · 1 question`.
Arrow keys scroll a Review body that does not fit, entering Review resets its scroll position, and returning to a question keeps its answers.

The marker slot of [Panels](#panels) applies to each body row, and the Other row MUST show its question's option mark while it holds text.
Typing uses the input line with the label `answer: `.
`enter` stores the typed text and advances, `esc` leaves typing or dismisses a free-text question, and `s` stays answer text while typing.
A question card that becomes the oldest request MUST show only its own typed text on the input line.
Typed answers MUST obey the 2000-scalar limit without truncating, advancing, or submitting, and whitespace-only checks MUST NOT trim accepted text.
Selected options MUST send their original server labels or identifiers, and display escaping MUST NOT change those identities.

The basic card keeps its title and hint rows.
A window of four rows shows the title and one hint row, and three rows or fewer do not draw the card.
The hint rows list `↑/↓ move`, `1-7 pick`, `Space toggle`, `Enter choose`, and `Tab next`, then `s submit · Esc dismiss`.
Hint rows MUST wrap at whole hints, keep `s submit · Esc dismiss` on one row, and take rows before the body.
From three rows, they MUST leave the title and the option under the cursor, dropping preview, question text, then scrolling options.
When rows cannot hold every hint, the card MUST drop whole hints and keep both actions.
A single-select question MUST drop `Space toggle` first, and a multi-select question MUST drop `Space toggle` last.
The preview shows the description and first preview line, ending with `… <n> more lines · Ctrl+O` when truncated.
For basic prompts, `ctrl+o` shows every question, option, and full preview, and `esc` returns at the same cursor without answering.
The `s submit` hint MUST carry the view's only fill in the thread hue when contrast permits.
Before the background reply, automatic themes MUST show the hint in bold reverse video with default ink.
The same rule applies when colour is off or the thread hue is unreadable.

A basic submit sends `{"answers":{"q1":{"answers":["chosen value"]}}}` and a dismiss sends `{"answers":{}}`.
A complete basic response that passes local validation and enters the retained sender MUST append a local submission entry.
Each question line MUST read `<header>: Local submission #<n>: <answers joined by "; ">` through its safe display projection.
An empty answer list MUST use `skip requested`, and an explicit dismissal MUST use `dismiss requested`.
These entries MUST describe local send attempts without claiming delivery, server acceptance, or the winning client.
A local validation or enqueue failure MUST create no entry and consume no attempt ordinal.
A later transport write failure MUST follow the existing error or connection-loss path without relabeling or silently resending the attempt.

The entry identity MUST keep row kind, `threadId`, `turnId`, `itemId`, `requestId`, and local attempt ordinal as separate fields without key collisions.
The `turnId` MUST come from the original question request, not the current turn when printed.
Attempt ordinals MUST start at 1, advance only on retained send, and survive correction and replay.
Each corrected response MUST receive a new ordinal and immutable entry, and repeated commit of the same full identity MUST produce no duplicate.

A matching `serverRequest/resolved` MUST close only the matching thread and request ID without promoting a local submission or draft to an accepted answer.
A basic question with no local submission MUST print no local submission entry.
A basic timeout MUST close the card with `Question timed out` and discard unsent text.
It MUST write `<header>: Timed out` once under a separate `question-status` row kind with the same thread, turn, item, and request identity.
Duplicate resolution MUST NOT print another status entry, and this behavior MUST NOT add question or answer events to the journal.

After a basic submit, the card MUST retain its answers until `serverRequest/resolved`, show `Answer sent; waiting for the agent`, and send nothing on keys.
A matching basic validation warning (`answers.<questionId>.answers[<index>]`) MUST restore editing at that question and keep the request ID, deadline, and answer text.
The notice MUST read `Answer not accepted: <message>; edit it and submit again`, and warnings for other threads or requests MUST change no card.
After this window sent an answer, an `answered` resolution MUST show `Question answered`, without treating local submission as proof of acceptance.
A replay of the same basic request MUST keep the card, its answers, and its attempt count, and MUST permit a new response.

The sandbox choice is a basic prompt with header `Sandbox`, options `Accept` and `Dangerously accept`, and no Other row.

## Presets, usage, agents, and run

- `/login` MUST group rows under `Signed in`, `Providers`, and `Runners`.
- `/model` MUST select a single model and thinking effort without duplicating Presets.
- `/preset` MUST support `global` and `thread` scopes, with `Reset` restoring `Inherited` global values.
- Preset and decider lists MUST wrap the highlighted row’s clipped detail in the preview below the items. A candidate row MUST drop `decisions:` before cutting an overlong detail.
- `/preset` MUST end with a fixed `Decider` row, so the row count never changes.
- The row MUST read `dalgona/decider/list` when the panel opens and MUST show `Loading` until the list arrives.
- The `Decider` row MUST read `<selection> · <state>`.
- `<selection>` MUST be `Automatic · <label>` when nothing is saved, and `<label>` when a decider is saved.
- `<state>` MUST be `Not checked`, `Checking`, `Ready`, `Unavailable`, or `Sign in with /login <provider>`.
- `Ready` MUST follow a successful check of that exact value in this panel visit.
- On `Unavailable`, the hint line MUST show the error message of the check.
- While a set runs, the row MUST read `Saving`.
- While a set runs, the `Decider` row MUST ignore Enter and Delete.
- The save guard MUST persist across picker visits until the matching response arrives or the connection ends.
- When the connection ends, the client MUST release the decider save guard without replaying the write.
- Every label and state of the row MUST come from the RPC results.
- Enter on the `Decider` row MUST open `Choose a decider` with `Automatic` and one row per candidate.
- Choosing a different candidate MUST call `dalgona/decider/set` and then `dalgona/decider/check` for the chosen value.
- Choosing the current value MUST only call `dalgona/decider/check` again.
- Choosing a candidate that is not authenticated MUST open `/login <provider>` and MUST NOT save it.
- A failed `dalgona/decider/set` MUST keep the previous value and show its message on the hint line.
- A check MUST NOT block the panel, and a check result for an older choice MUST NOT replace the newer one.
- Delete on the `Decider` row MUST restore automatic. Esc in `Choose a decider` MUST return to `/preset`.
- Returning from `Choose a decider` to `/preset` MUST focus the `Decider` row even after filtering.
- `/usage` MUST render the four-kind quota model (`windows`, `balance`, `localOnly`, `unavailable`) with zero raw token counts.
- `/run <target> [prompt]` and `dal run` MUST start built-in recipes (`boost`, `teamwork`, `swarm`) or workspace `.star` files.
- The agent loop MUST enforce a deterministic 64-call `loop_guard` ring (`loopRingCap = 64`).
- The [status band](#status-band) MUST keep its height when subagent counts change. Viewing a child thread MUST show a `Back to <parent>` navigation bar.
- `/agents` MUST show Wave-grouped agent cards and an opt-in 4-palette D2 `Graph` tab.
