# Web UI server

## Scope

`internal/dalgona/webui` serves the built web UI and relays JSON-RPC between a browser and the daemon.
The caller supplies the listen address, the token, the TLS files, a daemon dialer, and an output writer.

## Assets

The package MUST embed `internal/dalgona/webui/dist` with `//go:embed all:dist`.
If the root of `dist` holds no entry other than `.gitkeep`, every path except `/rpc` MUST return status 503 with the body `web UI not built; run just web`.
Otherwise the server MUST serve the files in `dist`. `/` MUST serve `index.html`.

## Token

A loopback listen address is `localhost` or a loopback IP. Every other address, including an empty host, is a LAN address.

A LAN address MUST have a configured token of at least 32 characters. Characters are Unicode code points.
Otherwise startup MUST fail before it listens, with this exact error:

```text
web: listening on <addr> needs [web] token (32+ characters)
```

`<addr>` is the configured listen address.

A loopback address MUST use the configured token when one is set.
Otherwise it MUST use a new token for each start. The token MUST be 32 bytes from `crypto/rand`, encoded as unpadded base64url.

A configured token with any other character MUST fail startup with `web: [web] token must contain only [A-Za-z0-9_-]; '+' and '&' cannot survive the URL fragment`.

The server MUST compare SHA-256 digests of the presented token and the expected token with `crypto/subtle.ConstantTimeCompare`.

## TLS

A LAN address MUST use TLS. Without `CertFile` and `KeyFile`, startup MUST fail before it listens with `web: listening on <addr> needs cert_file and key_file for TLS`. `<addr>` is the configured listen address.

When `CertFile` and `KeyFile` are both set, the server MUST serve TLS with `tls.VersionTLS13` as the minimum version.
When only one of them is set, startup MUST fail with `web: cert_file and key_file must both be set`.
A file that does not load MUST fail startup with an error that starts with `web: load cert_file and key_file: `.

## Startup output

All output goes to the caller's writer. Each message is one line.

The server MUST write `http://<addr>/#token=<token>`, or `https://<addr>/#token=<token>` with TLS.
In both lines `<addr>` is the bound listener address. The token stays in the URL fragment, so a browser does not send it in page requests.

If the listener cannot bind, startup MUST fail with `web: listen on <addr>: <error>`.

## Device pairing

Device pairing MUST use the explicit local daemon home for discovery, grant exchange, and device RPC, not a configured remote through the legacy web session.
The owner MUST enable the TLS listener explicitly.
SSH onboarding MUST NOT enable a public listener.

The pairing card MUST contain the canonical TLS origin, persistent machine identity, and relay-specific TLS public-key pin.
The one-use code MUST be displayed separately from that card.
The client MUST verify TLS and the expected machine identity before sending the code.
Every subsequent secret-bearing connection MUST retain those checks.
The client MUST NOT follow redirects.
Grant exchange MUST read `/pairing/v1/identity` on the verified connection before it sends the code.
A device RPC connection MUST first send an unauthenticated upgrade request to `/pairing/v1/rpc`.
That request MUST return `401` with a bearer challenge and the daemon machine identity, without starting RPC.
The client MUST check that identity before it sends the credential on the same TLS connection.
A closed verified connection MUST fail the attempt without retrying the credential on another connection.
Grant exchange MUST POST one machine frame to `/pairing/v1/exchange` with version 1, a two-byte big-endian length prefix, and a body of at most 1024 bytes.

The daemon MUST own grant exchange, device admission, and revocation.
An exchange MUST check expiry and machine identity before it consumes the grant.
Only one concurrent exchange MAY succeed.
The daemon MUST commit the device credential digest before it returns the credential.
A failed or uncertain exchange MUST NOT automatically issue another credential.
Unused grants MUST expire after five minutes and MUST be lost on daemon restart.

The device RPC route MUST accept the credential only in the authorization header.
It MUST NOT accept the legacy query-token fallback.
Rejected credentials MUST NOT start an RPC session.
Device admission MUST complete before the websocket upgrade.
The daemon MUST associate each admitted stream with its device.
Revocation MUST prevent new admissions and request dispatch for that device.
It MUST durably disable the credential and close all registered device streams before it returns success.
The ordinary device RPC surface MUST exclude grant issuance, device administration, and daemon retirement.
These API restrictions MUST NOT be described as an operating-system isolation boundary.

The consent surface MUST state that a paired device receives full access to the daemon account.
Revocation MUST NOT claim to reverse prior actions or remove independently created access.
Codes and device credentials MUST NOT enter URLs, command arguments, logs, or restored frontend state.
Unauthenticated exchange requests MUST have bounded input size and execution time.

## RPC relay

`/rpc` MUST accept `Authorization: Bearer <token>` from native clients.
The scheme name `Bearer` is case-insensitive.
When an `Authorization` header is present, it alone decides acceptance and the query token is ignored.
Without that header, the existing query parameter `token` decides acceptance for the browser client.
The server MUST use the digest comparison defined above for the selected credential.
A missing token, unsupported authorization scheme, or wrong selected token MUST get status 401.
The server MUST NOT dial the daemon for a rejected request.
The relay MUST NOT copy a bearer token into a URL or log.

For an accepted token, the server MUST dial the daemon with a 10 second limit before the websocket upgrade.
A dial failure MUST get status 502 and MUST write `web: dial daemon: <error>`. A dial failure MUST return the body `daemon unavailable`.
The upgrade MUST use `github.com/coder/websocket` with its default origin check.

The relay MUST NOT decode, re-encode, or change message bytes.

- Browser to daemon: each websocket text message MUST become one line: the message bytes followed by one `\n`, in one write.
- Daemon to browser: each `\n`-terminated line MUST become one websocket text message without the `\n`. The relay MUST stream a line longer than the 64 KiB read buffer as one message.
- A browser message MUST be at most 16 MiB minus 1 byte, which is the daemon line limit without the newline.
- A browser message larger than that limit MUST close the websocket.

Failure behavior:

- A binary message MUST close the websocket with status 1003 (`rpc message is not text`). The daemon MUST receive no bytes from it.
- A text message that contains a NUL byte MUST close the websocket with status 1003 (`rpc message is not text`). The daemon MUST receive no bytes from it.
- A text message that contains `\n` MUST close the websocket with status 1007 (`rpc message contains a newline`). The daemon MUST receive no bytes from it.
- When the daemon closes, the server MUST drop an unterminated last line and close the websocket with status 1001.
- When the browser closes, the server MUST close the daemon connection.
- Any other relay failure MUST close the websocket with status 1011 and MUST write `web: rpc relay: <error>`.

## Server limits and shutdown

The HTTP server MUST set a 10 second header read timeout. The HTTP server MUST set a 30 second read timeout. The HTTP server MUST set a 60 second write timeout. The HTTP server MUST set a 120 second idle timeout. A websocket connection is not subject to these limits after the upgrade.

When the context ends, the server MUST stop accepting, end every live relay, close every daemon connection, and only then return.
A clean shutdown MUST return `nil`. Shutdown waits at most 5 seconds for open page requests.

## Browser client

The client in `web/` reads the token from the URL fragment and opens `/rpc`. It speaks the Codex v2 protocol. `web/src/lib/validation.ts` parses each payload the client reads. A parser MUST reject a payload that lacks a member that the schema in `internal/dal/rpc/testdata/codex-schema` or `internal/dal/rpc/testdata/dalgona-schema` requires. `web/src/lib/schema.test.ts` checks this for every Codex payload parser and for the dalgona result and notification parsers.

The page holds one `Session`, which owns the connection and the page state.

Text input MUST follow [input-text.md](../../dal/spec/input-text.md).
`web/src/lib/text/` and `web/src/lib/ime.ts` are the browser input adapters for that contract.
The composer, the question answers, the resume filter, the API key field, and the review target fields use these adapters.
The adapter tests read the shared [corpus](../../dal/spec/input-text-cases.json) and the pinned upstream Unicode 18.0.0 GraphemeBreakTest.
The web client has no free-text title or path field. The Settings panel offers fixed choices, a whole-number usage reserve, and one writable root per line.
Cluster deletion uses the UAX #29 revision 49 rules in `web/src/lib/text/graphemes.ts` with the property table `web/src/lib/text/tables.ts`.
`internal/dal/textinput/ucdgen.go` writes that table from the pinned Unicode 18.0.0 data files and checks their SHA-256 hashes first.
Question text, chips, and file completions show non-layout controls and bidirectional controls as visible code-point marks. The marks are CSS content, so a copy keeps the source text. No real browser copy test is recorded.
The question card MUST keep the submitted draft until resolution. A matching correction MUST preserve the original request ID and deadline.
No real browser or IME evidence is recorded.

### Layout

- Completion popups, expanded status lists and export previews MUST contain vertical scrolling. Usage tables, preformatted text in dialogs and rendered diagrams in dialogs MUST contain horizontal scrolling.
- Composer picker menus MUST add their padding and border width to the button radius for concentric corners.
- The parent thread arrow MUST point right in right-to-left text and left in left-to-right text.
- Above 52rem the page has two columns, the thread list and the workspace. `Cmd/Ctrl+B` and the header sidebar control MUST collapse and restore the desktop sidebar. The workspace holds the thread header with its status band, the transcript, and the composer. The transcript scrolls inside its own column.
- At 52rem or narrower the sidebar MUST open as a slide-over drawer over a scrim and close on Escape, scrim tap, or thread selection. The document scrolls behind the workspace without horizontal overflow at 320px or 375px.
- The open sidebar drawer MUST focus Close and make the workspace and skip link inert.
- The thread drawer MUST keep at least 1rem of inline padding and place Start thread and Close below the wordmark.
- Dismissing the drawer MUST restore Threads focus. Choosing or starting a thread MUST transfer focus to the composer or transcript.
- The sidebar MUST group threads by working directory (`cwd`) and provide an inline filter field and a `Waiting` triage toggle.
- Threads waiting on an approval or question MUST stay visible regardless of the sidebar filter and show a `Waiting` word tag with an attention cue.
- An idle row MUST show its latest known finished turn as `Done`, `Failed`, or `Stopped`. It MUST show `Ready` before the first known finished turn.
- Waiting attention from a known subagent thread MUST bubble up to its ancestor thread in the sidebar.
- A waiting row MUST identify the first known reason as `needs approval` or `needs an answer`.
- Child rows MUST preserve unknown status words and show `Status unavailable` when the child summary is missing.
- At 52rem or narrower the transcript MUST NOT be a scroll container. Wheel input MUST scroll the document.
- The open thread has an inline-start bar, a strong title, and a fill so it stays distinct under forced colours.
- At 320px nothing MUST clip or scroll sideways. Long tokens wrap anywhere.
- The thread drawer MUST slide from the leading edge. The actions menu MUST align to the trailing edge.
- Project names and settings actions MUST wrap. The settings body MUST fit without horizontal scrolling.
- The header and expanded composer controls MUST follow document order. The page MUST reserve the sticky header height when scrolling to targets.
- The viewport meta tag MUST include `viewport-fit=cover` and `interactive-widget=resizes-content`. The client MUST sync `--vvh` and `--vv-offset` from `window.visualViewport`. The header, dock, and overlay sheets MUST pad all four `env(safe-area-inset-*)` edges. The thread drawer MUST add safe-area padding only at the top, bottom, and leading edge.
- The transcript follows new output only while the reader is within 32px of its end. Opening a thread follows its end. While no thread is open the client MUST NOT scroll to follow the transcript. While following, a `ResizeObserver` on `.transcript-inner` MUST keep streaming updates anchored to the end. Output that arrived after the client's last scroll or scroll event MUST NOT count as the reader leaving the end.
- Transcript rows MUST have distinct keys even when a provider repeats a call id within one turn or across turns. Appending rows MUST preserve settled row keys for rendering, disclosure and search. A render failure MUST name the page display problem and offer a `Reload` button.
- Upward wheel input, downward touch drag, or `PageUp` on a scrollable transcript MUST disengage auto-follow immediately from pixel zero. A small upward scroll after that gesture MUST NOT snap back to the end.
- The client MUST observe the actual scroll container: the transcript when it overflows, else its nearest scrolling ancestor, else the document. The client MUST resolve it on each scroll, so content that overflows only after it arrives is observed. Streaming MUST preserve the reader's position after scrolling away.
- While a thread is open, the transcript MUST show Jump to latest whenever the reader is over 32px from the end. Whether a turn runs MUST NOT change that. The button MUST show appended items as `· N new`. Activating it MUST scroll to the end and focus the last row without changing that scroll position. Showing the button MUST NOT move focus.
- At 52rem or narrower the Jump to latest button MUST sit above the dock, whatever the dock's height. The client MUST measure the dock and publish its height to the button.
- The skip link MUST name the transcript and target `#transcript`.
- At 52rem or narrower the dock (notices, request card, composer) MUST stay at the bottom of the viewport at every scroll position. At the end of the document the dock MUST NOT cover the last transcript row. The dock MUST span the width of the viewport. While no request is open, the dock MUST leave at least 6rem of the viewport above it. The dock MUST scroll inside itself when its content is taller than that. Form text is at least 16px.
- With an idle composer, the header and dock MUST leave at least 96 CSS pixels for the transcript.

### Theme

The `theme` setting takes `auto`, `auto-soft`, `night`, `soft-night`, `day`, or `soft-day`. Any other value MUST read as `auto`.
`auto` MUST follow the system colour scheme and use `night` or `day`. `auto-soft` MUST follow the system colour scheme and use `soft-night` or `soft-day`.
The client MUST cache the setting under the browser key `dalgona.theme` and apply it before the first render.
Each theme MUST use only the colour roles of `DESIGN.md`. The client MUST NOT paint a gradient.
Every text role MUST meet 4.5:1 against its ground. Placeholder text MUST meet 4.5:1 against the rendered field background in every theme. Control edges and the focus ring MUST meet 3:1 against their ground. The ink on the point MUST meet 4.5:1.
Under forced colours, every button edge and focus ring MUST keep a visible border.
Outside forced colours, a quiet button MUST draw no fill at rest. A quiet button that is not destructive MUST draw no edge. The label of that button MUST use `dim`. A destructive quiet button MUST draw its edge and its label in `failed-text`. A disabled quiet button MUST draw the `tone` fill, the `line` edge and the `dim` label. A quiet button that is not destructive MUST take the padding 0 12 px of `DESIGN.md`. Each button MUST take the type of the Button row of `DESIGN.md`. That type is weight `--weight-control`, size `--size-label`, line height `--leading-tight`, inline flex, centred, and no wrap. Thread rows, thread choices of the Resume panel, the model button of the status band, and request card actions MUST NOT take that type. Thread rows and thread choices are list rows whose labels wrap. The model button is a band item that the Status band section of `DESIGN.md` cuts with `…`. Request card actions are the decision actions of the card, whose labels wrap in its grid. `web/checks/quiet-buttons.js` checks these rules for each quiet button in view, and the Button type for each other button in view.
Each component value MUST use a named token of `DESIGN.md`. A token MUST NOT hold a value absent from the `DESIGN.md` component tables. The contract test in `web/src/lib/theme/design-contract.test.ts` checks each `DESIGN.md` citation against `web/src/lib/theme/scale.ts`.
The Settings panel MUST save the choice under the setting path `theme`.

### Type

Titles and control labels MUST use Bricolage Grotesque.
Body text MUST use Hanken Grotesk, and Hangul text MUST fall back to Pretendard Variable.
Code and terminal text MUST use the reader's own monospace face.
Pretendard MUST load only the subsets that a page uses.
Prose MUST use `word-break: keep-all`, `overflow-wrap: anywhere`, and `text-wrap-style: stable`.
Headings MUST use `text-wrap-style: stable` and optical tracking tokens from `DESIGN.md`.
The document root MUST set `font-optical-sizing: auto` and `font-synthesis-weight: none` so Pretendard Variable never faux-bolds Hangul or CJK text.
Elapsed time, timers, costs, counts, and percentages MUST use tabular figures, including in buttons and notices.
Uppercase captions MUST use the caption tracking token.
Markdown MUST follow the prose wrapping rules in both the transcript and review. Markdown headings MUST be at least as large as body text.
Nerd Font glyphs MUST come from the `Symbols Nerd Subset` font that `web/src/lib/theme/fonts.css` declares.
The licence texts of the fonts and the icon subset MUST ship in `web/static/licenses`.

### Thread header and status band

The thread header shows the open thread title and its state tag on one compact row above 40rem. The state tag is `Working`, `Waiting` while the open thread waits for the user, `Done`, `Stopped`, or `Failed`. The tag shows `Ready` when the thread is idle, and `Offline` when the connection is down.
Each state tag MUST follow the Status tag, Live tag, and Failed tag rows of `DESIGN.md`. It MUST take the colour that the State words table of `DESIGN.md` gives its word. `web/checks/state-tags.js` checks these rules for each tag in view.
The visible thread title MUST use at most two lines.
The header MUST retain the full title as text and as a `title` attribute.
Status MUST disclose the full thread title by touch and keyboard. The heading MUST show at least twelve characters or the whole title when shorter.
The client MUST map thread status `notLoaded` to idle and display `Ready` when no completed turn is known.
A `turn/started` notification for a turn already shown as `Done`, `Stopped`, or `Failed` MUST NOT replace that status or clear its error.

The client MUST keep the highest applied `seq` for each thread. It MUST ignore a `thread/status/changed` whose `seq` is lower, as `docs/dal/spec/protocol.md` requires.

The status band sits at the end of the header. It shows these items in this order: model, effort, approval, sandbox, folder, queue, context, and mark.
Only the status band MAY show the Dalgona moon mark, including when no thread is open.
The client MUST NOT render an item whose id is in `statusHide`. The client MUST NOT hide `model`.

- Model shows the model name. Activating it MUST open the model panel.
- Effort shows one glyph by rank among the model's efforts. It MUST NOT show when the model has fewer than two efforts.
- The effective effort is the thread effort, or the model default when the thread sends none.
- When the configured effort is `auto`, the status band and the effort picker MUST show `auto`.
- After a `dalgona/turn/effort` notification with `auto` true for the shown thread and turn, they MUST show `auto · <level>`.
- The effort item MUST reserve the same width for a glyph, `auto`, and `auto · <level>` at a given band width.
- A notification with `auto` false MUST show the plain level.
- A notification for another thread or turn, or a pick from an older turn, MUST NOT change the display.
- The client MUST NOT save the picked level as the setting.
- On resume, the client MUST seed the display from `turnEffort` and `turnEffortAuto` while the turn runs.
- A live effort notification received during resume MUST override the snapshot for the same thread and running turn.
- The role effort list MUST offer `auto` when a model supplies it.
- Approval and sandbox show one glyph each. Sandbox `read-only` shows the read-only glyph, `workspace-write` shows the confined glyph, and `off` or fallback shows the none glyph.
  For an open thread the band MUST show the effective sandbox and any fallback reported by the latest `thread/start` or `thread/resume` response. A requested mode MUST NOT replace either value, even when the backend is available or its capabilities are unknown. Before a thread opens, the band MUST show `off` if the backend reports that it is unavailable.
- Folder shows one glyph, and its title is the folder name.
- Queue shows one glyph and the count, only when a follow-up is queued.
- Context shows a moon gauge and the percent of the context window in use. It MUST NOT show when the window is unknown. It MUST NOT show token counts. The percent MUST use the temporary context estimate while one is present, even at zero, until a provider usage report supersedes it.
- Mark shows a static pre-baked Dalgona candy SVG at 24px or larger paired with a plain status word. The asset MUST embed without external fetches and MUST use zero animation frames. The intact state pairs with `Ready`. Context at 85 percent or above switches to `hairline-crack` with `High context · 85%+`. Three consecutive verification failures switch to `hairline-crack` with `Stuck · <n> fails`. A clean verified turn displays `stamped-clean` with `Verified`. Compaction, a new thread, or a clean verification MUST heal `hairline-crack`. The header MUST NOT show raw token counts. While disconnected, the mark MUST say `Offline` instead of the turn verification word.

Each icon MUST carry an `aria-label` that states its value in words. The browser draws Nerd glyphs from its own subset font, and it ignores the `icons` setting.

The band MUST keep a details list under `Status` that holds every shown item as text. The list MUST appear when `statusHide` names an item, and when the window is 40rem or narrower.

Above 40rem the band is three rows at the end of the header. The first row holds `model`. The second row holds `effort`, `approval`, `sandbox`, `folder`, and `queue`. The third row holds `context` and `mark`. Each row MUST end at the right edge of the band.

At 40rem or narrower the band is one row under the title. Below a band width of 30rem the folder item MUST drop. Below 26rem the queue item MUST drop. Below 16rem the effort item MUST drop. Below 12rem the mark item MUST drop. Model, context, approval, and sandbox MUST NOT drop.
At drawer widths, More MUST expose Commands, Settings and any available Files action. At drawer widths up to 28rem tall, More MUST also expose the status band. Status MUST disclose the full selected model label at every width.

The document title MUST be `dalgona · <title> · <state>`, with the same state word as the header tag.


### Transcript

- The transcript is not a live region. One status region announces turn changes and waiting requests.
- While a transcript loads, the status region announces `Loading transcript…`.
- The status region MUST announce a non-empty `reviewNote` for an edit-review notice.
- Items with `waitingOnRequest` or `awaitingApproval` MUST show `Waiting`. A status alone MUST NOT offer a reply.
- Other recognized item states use the [client state words](../../dal/decisions/client-state-words.md). Unrecognized public states retain their text.
- Unknown item kinds show their type in plain words, such as `Web search`.
- A `dynamicToolCall` item with tool `advisor` shows as a note card: `advisor · <severity>: <note>`. The note is the text of `contentItems`. The severity is always text. The card's inline-start border marks the severity as a second cue.
- Other dynamic tools MUST hide their `contentItems` text until disclosure or full text opens. Disclosed arguments and output MUST render as literal text without automatic links. An output line shaped `[<path>#<tag>]` or `[<path>@<ref>]`, where `<tag>` is a hashline tag and `<ref>` is a snapshot reference, MUST NOT show.
- Search MUST use only the tool name for a private `ask` record.
- `turn/plan/updated` shows the latest plan of the current turn as a checklist. Each step has a text status: `Done`, `Working`, or `Pending`. The step in progress carries `aria-current="step"`. A new turn clears the plan.
- The reasoning row reads `Thinking` inside an inline collapsible block with line count and duration in default verbosity.
- Each message row MUST expose hover-reveal and keyboard-focusable turn actions for `Copy`, `Fork`, and `Rewind`.
- `Cmd/Ctrl+F` on an open thread MUST toggle incremental transcript search with `Previous`, `Next`, and `i/n` match count without adding live regions.
- Each command row MUST read `$ <command>`, show its state word, and show `exit <code>` and its duration when the server reports them.
- Each nested call MUST be its own row, placed directly after its `eval` row.
- The browser MUST identify each transcript item by its turn id and item id together.
- Repeated item ids in different turns MUST keep distinct rows. Notifications MUST update only the item in their named turn.
- A user message MUST underline each keyword that the server reports, and MUST list those keywords on a `Keywords:` line.
- A user message MUST show its text when its image entries hold more than 4096 bytes. The `userMessage` item carries these entries inline, so the browser reads no content reference for them.
- The composer MUST list the keywords of the draft as words on a `Keywords:` line.
- A subagent of the open thread MUST appear in a subagent block with an `Open` button.
- A fixed one-row subagent dock MUST appear above the composer while subagents exist. The dock MUST coalesce status updates to 150 ms. It MUST promote `Waiting` transitions immediately without live regions.
- A failed turn ends with `The turn failed: <message>. Send your message again to retry, or start a new thread.`
- A turn that is retrying after an error shows `Retrying after an error: <message>`.
- An interrupted turn shows `Turn interrupted. Send a message to continue.`
- Each expanded applied file change MUST show one diff card with its path and its kind word. A declined file change MUST show each known proposed path and any decision reason, even without a diff.
- A diff card MUST show its line counts as text when the server sends `additions`.
- The kind word MUST read `Added`, `Changed`, or `Deleted`.
- A diff card MUST mark each added line and each removed line with its own element, and MUST keep the prefix character.
- A diff card MUST show the old line number, the new line number, and the sign before each line of a hunk. The numbers, the end of a hunk, and an unreadable hunk header MUST follow the diff line rules in Transcript rows of `docs/dal/spec/tui.md`.
- Each number column of a diff card MUST be at least `diffNumberWidth` wide and MUST fit the largest line number of the file. A diff card without line numbers MUST show no number columns.
- The line numbers MUST NOT be part of the text of a line.
- The Changed Files drawer and full-text review MUST show every available diff line without a verbosity cap.
- A diff card MUST show `Diff not shown.` when the server omits the diff.
- Rows and diffs MUST be chosen by item kind, not by tool name.
- A diff card MUST show its lines without an inner scroll container and MUST support unified and split diff views.
- When `astSummary` reports structural deltas, a diff card MUST render a structural header with a `Callers` action.
- When `collapseBody` is true, the diff card MUST collapse raw lines behind an `Expand diff` toggle. When `collapseBody` is false, raw lines MUST render verbatim.
- `Cmd/Ctrl+Shift+D` and the header `Files` trigger MUST toggle the Changed Files drawer with file filter and unified or split toggle. When no changed files match, the drawer MUST tell users to clear the filter.
- Changed Files buttons MUST expose invisible controls in path labels and titles using the approval text rules. Accessible names MUST match visible button text. Selection MUST use the original path.
- Above 70rem the Changed Files drawer MUST stay non-modal beside the transcript with frosted chrome (`--chrome-opacity`, `--chrome-blur`) and no dimming scrim.
- At 70rem or narrower the Changed Files drawer MUST open as a modal sheet along the inline-end edge.
- Mobile drawer drag MUST use pointer capture, keep the grab offset, stay interruptible mid-flight, and rubber-band at bounds.
- Releasing the mobile drawer MUST project velocity via `requestAnimationFrame` on `transform` and `opacity` only.

Each expanded file change MUST show its edit review as one line under its diff cards, for every verdict. A review line MUST show the summary text that the server sends, such as `No problems found`. The turn review MUST show as one line after the last row, and MUST show only for the open turn. A `flagged` review MUST use the warning text role, an `error` review MUST use bold failed text, and other reviews MUST use dim text. Review lines MUST NOT use a background. Review lines are live only, so the history MUST NOT show a verdict.

### Verbosity

- The client MUST read `verbosity` from `dalgona/settings/read`. Valid levels are `low`, `medium`, and `high`. The default is `medium`.
- At `high`, the thinking block MUST show full reasoning. At other levels, it MUST show the line count and duration.
- While reasoning streams at `medium` or `low`, its collapsed block MUST preview only the last line.
- Painting a streaming delta for the last item MUST read a bounded number of transcript items regardless of history length.
- Every level MUST show one collapsed record per command, edit, nested call, or other tool. Completion and failure MUST NOT open it.
- A record MUST retain its state and any known target, duration, exit code, and progress. Unknown totals MUST NOT become percentages.
- A failed or declined call MAY show a short reason or the first nonblank diagnostic from complete, available output.
- Disclosure MUST affect only the chosen call and keep focus on its control. Later updates MUST preserve that choice.
- `Copy command` MUST copy the received command rather than its display projection.
- Full text MUST preserve copy feedback across output updates, clear it when the received command changes, and ignore earlier commands’ late results.
- Collapsing a command MUST discard unfinished copy announcements.
- An `ask` record MUST expose only its name, observed question count, and state or confirmed resolution for that turn and call.
- It MUST NOT expose questions, options, answers, notes, attachments, or other private content through disclosure, search, copy, or full text.
- `Ctrl+O` in the transcript or composer MUST open full text for the latest finished non-private row.
- Full text MUST follow the chosen row through completion. Escape MUST return focus to its opener. Changing threads MUST close it.
- Spilled output MUST load one page at a time from `dalgona/item/output/read`.
- Pages MUST advance within their original total. A failed read MUST leave the transcript available.
- If two visible rows share an item ID, review MUST mark ambiguous spilled output unavailable instead of fetching another call's pages.
- A spill descriptor with the wrong JSON type for path, bytes, or sha256 MUST fail validation without counting as no spill.

### Markdown

- The client MUST render model text with the renderer in `web/src/lib/markdown.ts`.
- Asterisks MUST allow punctuation inside emphasis beside Chinese, Japanese, or Korean characters.
- Only runs of exactly two tildes MAY mark strikethrough.
- Both streaming and complete renderers MUST limit combined quote and list nesting to 32 levels per line before parsing. Each marker MUST count once, plus one level per two preceding indentation spaces. Each tab MUST count as four spaces.
- The renderer MUST show over-limit blank-line-delimited blocks as escaped preformatted text and preserve their contents.
- Parser failures MUST display the affected input as escaped preformatted text without interrupting the transcript.
- The renderer MUST shift each heading down two levels, so `#` renders as `h3`.
- The renderer MUST highlight code blocks in bash, css, diff, dockerfile, go, ini, javascript, json, markdown, python, rust, sql, typescript, xml and yaml.
- The renderer MUST accept `sh` and `shell` as bash, `toml` as ini, `html` as xml, `ts` as typescript and `js` as javascript.
- The renderer MUST show raw HTML as escaped text.
- The renderer MUST keep a link only when its target starts with `http:`, `https:` or `mailto:`. Any other link MUST show its text alone.
- Each kept link MUST open in a new tab with `rel="noopener noreferrer nofollow"`.
- The renderer MUST NOT render images. An image MUST show its alternative text as `image: <text>`.
- The sanitizer MUST drop every tag and attribute that the renderer does not produce.
- Streaming Markdown MUST reuse completed blocks and sanitize each new fragment before display.
- Plain paragraph continuations MUST reuse the rendered prefix when appending text cannot change earlier Markdown syntax.
- Changed link definitions MUST invalidate only completed blocks that depend on those definitions.
- The renderer MUST normalize only appended text on append and treat CRLF split across frames as one newline.
- A fenced block with info `mermaid`, `d2`, `nomnoml` or `svg` MUST render to a sanitized SVG figure.
- Rendered diagrams MUST reuse a bounded content-hash LRU cache in `web/src/lib/diagrams.ts`.
- Each rendered diagram MUST open an interactive 2D pan-zoom modal viewer anchored to its trigger origin.
- The reset button’s accessible name MUST start with the displayed zoom percentage.
- Pan-zoom drag MUST use pointer capture, keep the grab offset, stay interruptible mid-flight, rubber-band at bounds, and project release velocity via `requestAnimationFrame` on `transform` only.
- A failed diagram render MUST mark the block `diagram-error` and MUST keep the source text.
- Diagram SVG MUST drop `style` elements and attributes and every element that loads a resource.

### Motion

A live thread shows one breathing dot and one elapsed counter. Both MUST stop under `prefers-reduced-motion: reduce`.
Under `prefers-reduced-motion: reduce` the counter MUST NOT tick on a timer. It MUST keep its value until the transcript changes.
A turn that starts under that preference MUST show a fresh counter.
The counter MUST follow a change of that preference while the page is open. A change to reduce MUST NOT change the counter. When motion is allowed again, it MUST show the real elapsed time at once and tick every second.
The elapsed counter MUST read in the duration form of `web/src/lib/format.ts`: `0 ms`, `1s`, `1m 00s`, and `1h 00m`.
The counter MUST start from the turn start that the server reports, in `turn/started` or in a resumed turn. A `turn/start` response without a start for the open turn MUST NOT clear the start. A different turn MUST NOT inherit the start of an earlier turn. The counter MUST stay empty until the server reports a start.
A thread that waits for a user answer or an approval MUST show `Waiting`.
During a rate-limit wait the tag MUST show `rate limited · retrying in <m>m <ss>s · esc stops` in place of the counter until `dalgona/retry/wait` reports zero.
A finished row MUST NOT tick.
After an agent message, reasoning row, or tool call finishes, the client MUST ignore later starts, deltas, and completions for that item in that turn.

### Approvals

The client records subagent threads from `dalgona/thread/childSpawned`. An approval from a subagent of the open thread MUST appear in the approval card of the open thread. The answer MUST carry the subagent request id. An approval from any other thread MUST count as waiting on another thread. The client MUST keep subagent links per parent thread id when it rebuilds the transcript from `thread/resume` or `thread/read`. It MUST NOT apply links from another thread.

The approval card MUST show `Approval required`, a title, the request details, and the decision actions. The title MUST read `Run this command?` for a command and `Apply these changes?` for a file change. The kicker MUST add `· <n> of <total>` when more than one approval is open.

The request details MUST scroll inside their own region. The decision actions MUST stay outside that region. The card MUST offer `Accept`, `Accept for thread`, `Decline`, and `Cancel and interrupt`. At 28rem or narrower the decision actions MUST stack in one column with wrapped labels so 320px viewports never overflow horizontally.
The card MUST explain that a matching thread grant survives restarts.
ArrowUp and ArrowDown MUST scroll the approval details by 48 px. PageUp and PageDown MUST scroll the approval details by the height of the details minus 48 px. Each PageUp and PageDown scroll MUST move at least 48 px.
The dock MUST fit within the viewport. Approval details MUST shrink with the viewport and scroll without hiding the card header or actions.
Approval details MUST retain a readable scroll region. The card header, actions, and composer MUST NOT overlap at any viewport size.
The request card MUST NOT shrink below the height of its header, details, and actions.
While a request is open, the composer MUST give up height before the card does, down to its label and one field row.
When the card, the notices, and the composer at that height are taller than the viewport, the dock MUST scroll inside itself.
While the dock scrolls, the sticky actions MAY cover part of the details until the dock reaches its end.
While a request is open, the composer MUST keep its label, field, and actions reachable by scrolling the composer or the dock.

While the card has focus, `y` MUST accept and `a` MUST grant approval for the thread (`acceptForSession`). `n` MUST decline. Escape MUST send `cancel` and interrupt the turn. Escape MUST answer the card at once, and the two-press guard of the composer MUST NOT apply to it.
These shortcuts MUST NOT run while a text field or IME composition owns the event.

The card MUST move focus to its title when it appears. When the card closes and no other control has focus, focus MUST move to the message field.

Requests from other threads appear as one notice inside the workspace with an Open thread action.

A file-change approval shows the diffs carried in the request.

The dock shows one request at a time, the oldest of the open thread. Approvals, questions and the sandbox choice share that order.

### Questions

The client MUST request `initialize.capabilities.structuredAsk: true` on every new connection.
Model questions MUST follow the [structured offer and reply](../../dal/spec/ask.md#offer-and-reply).
Invalid structured offers MUST NOT fall back to basic prompts.
Untimed host requests retain their own reply format.

A basic card MUST show `Question required`, each header, prompt, and available choices.
A queue of several requests MUST show the current position and total.
Ordinary basic cards mark the first option `Recommended` without selecting it. Sandbox prompts use the offered action identities instead.
`multiSelect` permits several choices. `isOther` adds a text field. A question without choices uses a text field.
The chosen preview MUST appear in monospace.

A structured card MUST show one question at a time, its position, header, prompt, optional context, and remaining time.
Only explicit defaults MAY preselect or recommend an answer. Option order MUST NOT imply a recommendation.
The countdown MUST start at `max(0, expiresAt - serverTime)` on receipt and subtract elapsed monotonic time.
Waiting in the queue, switching threads, editing, and correction MUST NOT restart it.
The card MUST show `Recommendations apply at timeout` through Review and correction.
At zero, an unsent card MUST show `Waiting for the host` and send neither answers nor dismissal.
Only the host decides expiry.

`Next` MUST require a valid answer. `Skip` MUST skip only the current question and preserve its note.
`Review` MUST list every answer or skip and let the reader edit each one without losing other drafts.
Every structured batch MUST reach Review before `Submit`, including a single question.
Only explicit activation of `Submit` on Review MAY send the batch.
`Dismiss` MUST ask for confirmation before discarding edits. `Keep editing` MUST preserve them.

Question fields, errors, and Review MUST scroll inside one details region.
The header and actions MUST remain outside that region. Only the primary action MAY use a solid fill.
Changing pages MUST reset the scroll position. A correction MUST bring the affected field into view.
Scrolling shortcuts MUST leave field editing, choice navigation and IME composition alone.
While the title or an action of the question card has focus, ArrowUp and ArrowDown MUST scroll the question details by 48 px.
PageUp and PageDown MUST scroll the question details by the height of the details minus 48 px. Each scroll MUST move at least 48 px.
Home and End MUST scroll the question details to their top and to their end. The details region MUST NOT take a tab stop.

Basic Submit MUST send original option labels or offered IDs in option order, then the accepted typed text.
Structured replies MUST preserve option IDs in offer order and keep typed text, Other, notes, and per-option notes distinct.
Display escaping MUST NOT change an option's original label or identifier.
Typed answers MUST obey the shared 2000 Unicode-scalar limit. They MUST NOT be trimmed or silently truncated.
An over-limit candidate MUST remain recoverable, with a field error, and MUST NOT submit or advance.
HTML `maxlength` MUST NOT enforce this quota because it counts UTF-16 code units.
Basic Skip MUST send every question with an empty list. Basic Dismiss and Escape MUST send `{"answers": {}}`. In a structured editor, Escape MUST focus the heading without losing text. Elsewhere it backs out before dismissing the first page.
After submitting, the card MUST retain its answers until `serverRequest/resolved` closes the request.
While it waits, the basic card MUST show `Answer sent. Waiting for the question to close.` and MUST NOT send another response. A submitted structured card MUST show `Answer sent` without sending again or exposing the draft.
Before expiry, a validation warning for that request MUST restore editing and keep its original request ID, deadline, and complete answer text.
Its field error MUST stay until that answer changes, and an unchanged answer MUST NOT submit again.
A correction whose field names no question of the card MUST show its error for the whole card until an answer changes.
An unchanged card MUST NOT submit again while that error shows.
A warning without `threadId`, `requestId`, `reason`, and `field` MUST NOT change a card.
A warning whose `threadId` differs from the open request's thread MUST NOT change a card.
The card MUST NOT treat local submission as proof that the daemon accepted an answer.
The card MUST show each label, header, question, and description through a single-line projection and each preview through a block projection.
Labels that look alike after projection MUST show each scalar as `<U+XXXX>` unless it is printable ASCII other than space and `<`.

The card MUST move focus to its title when it appears. A `serverRequest/resolved` for a request this window still shows MUST show its notice in the notice stack.
After this window submitted, an `answered` resolution MUST show `Question answered` and MUST NOT name the window that answered.

A `serverRequest/resolved` with `timedOut` closes the card and shows the notice `Question timed out`. The transcript row of the question item shows `Timed out`.

### Empty states and errors

- With no open thread the transcript says `Pick a thread or start a new one`. The connected empty workspace MUST say `Earlier threads appear in the list.` When not connected, it says to connect to dalgona.
- On a fresh load the client MUST NOT open a thread by itself.
- With no connection the thread list says `Threads unavailable` and does not claim that no threads exist. A thread without a title shows its preview. A thread with neither shows `Untitled thread`.
- The `thread/list` request MUST carry `limit` and `cursor` only. It MUST NOT carry `sortKey` or `sortDirection`.
- The sidebar and resume panel MUST request 100 threads at a time. If a page has a next cursor, `Load more threads` MUST use that cursor and append unseen threads in response order. Loading a page MUST keep the current thread open. A failed request MUST keep the listed threads and offer a retry.
- When pages overlap, the client MUST check earlier pages for threads that moved before the requested offset.
- On a final page without overlap, the client MUST check the first page. If its thread IDs and update times match in order, the client MUST stop there. If they changed, the client MUST check the other earlier pages.
- A retry MUST request the failed page with the same cursor. The sidebar MUST remove the error notice when it retries that page.
- Selecting Reconnect loads the thread list, then resumes the open thread on the new connection, so its transcript keeps streaming. The resume MUST keep queued follow-ups. Opening a different thread MUST discard them.
- A successful manual resume during reconnect MUST satisfy the pending resume for that thread.
- A late reconnect page MUST preserve the successfully resumed active thread even when that page omits it.
- A `thread/resume` that fails with `-32602` (unknown thread) MUST clear the open thread and its transcript.
- A new connection MUST discard thread resumes still in flight from the previous connection.
- In the approval card, Decline and Cancel use the quiet style. The composer's `Interrupt` button has the danger style.

### Notices

Two regions MUST be on the page before any notice arrives.
The alert region holds errors. The status region holds warnings and information.
A notice MUST name only the controls that it shows.
Dismiss MUST remove its notice and move focus to the message field.
A notice with the same text as a notice on the page MUST replace it.
The page MUST keep at most five notices. It MUST remove the oldest first.
A failed request MUST show `<action>: <detail>.`. While connected, the notice MUST offer `Try again`, which repeats the request. Otherwise it MUST offer `Reconnect`.
A failed thread start MUST omit RPC codes and direct users without a configured model to `/model` or `/preset`.
A queued follow-up whose send fails MUST leave the queue. Its notice's `Try again` MUST send it once.
A dropped connection MUST show `Disconnected from dalgona.` with `Reconnect` once no attempts remain.
A failed first or manual connect MUST show `Unable to connect to dalgona: <detail>. Check that dalgona web is still running.` with `Reconnect`.
A socket error MUST show `Connection error: <message>.` with `Reconnect`.
The header MUST show `Offline` while the connection is down.
A connect that starts from a down connection MUST NOT show `connecting`. The header MUST show `Offline` until that connect reports `connected`.
For a local daemon, `dalgona web` MUST permit auto-start until its first successful daemon connection.
After that connection, each relay connection MUST attach to an existing daemon without auto-start.
This rule applies to all browser windows served by that `dalgona web` process.
If the daemon stops, start it separately before reconnecting. Remote connections keep their configured bridge behavior.
After a drop, the client MUST start connects by itself. Each connect that the client starts is an attempt.
The client MUST start at most 3 attempts in a row. They start 1 second, 2 seconds, and 4 seconds after the failure before them.
Each attempt MUST fail after 30 seconds without an open socket.
A manual connect is a connect that the user starts with `Reconnect`.
A failure of a manual connect or of the first connect of a page load MUST NOT start attempts.
While attempts remain, the notice MUST read `Reconnecting to dalgona (attempt <n> of 3).` with `Reconnect`.
A drop or a failed attempt MUST remove the error notices. The header MUST keep `Offline` until an attempt connects.
The client MUST ignore notifications, requests, and errors that arrive from the connection that it dropped.
The attempt count MUST reset when a connection stays up for 20 seconds. A drop MUST cancel that wait.
Selecting `Reconnect` MUST cancel the next attempt and connect at once.
An attempt MUST resume the open thread as `Reconnect` does. It MUST NOT send a turn again, because the server owns running turns.

### Notifications

The client MUST send a desktop notification only while the tab is hidden and the browser has granted permission.
A waiting request MUST send `Waiting for your reply`.
A turn that ends `completed`, `failed`, or `interrupted` MUST send `Done`, `Failed`, or `Stopped`.
Each notification MUST name its thread in the body and use the thread id as its tag.
The client MUST NOT ask for permission on load. It MUST ask only when the user chooses `Allow desktop notifications`.
The Notifications row of the Settings panel MUST show `Desktop notifications are on`, `Desktop notifications are blocked in this browser`, or `Desktop notifications are off`.
The Settings panel row MUST show the button only while permission is undecided.
A browser without the Notification API MUST show no Settings panel row.

The Terminal section MUST offer Reduce motion only when the server sends `reduce_motion`.
Icons MUST follow the server's supported choices in order.
Without a choice list, the browser MUST offer only Auto, Unicode and Nerd.
Saving these preferences MUST NOT change browser glyphs, motion or notification permission.

### Focus

A control that disappears while focused hands focus to the message field. The submit control keeps its element and changes only its label.

Start thread stays focusable and reports `aria-disabled` while a start is in flight.
Starting a thread from the empty transcript MUST move focus from Start thread to Message.
Load more threads stays focusable and reports `aria-disabled` while a page loads.
Each panel action and the API key field MUST stay focusable while the request they started is in flight. The action MUST report `aria-disabled` while that request runs and MUST take the disabled styling while it does. Activating it again MUST NOT send a second request.
When the focused button disappears, the sidebar MUST move focus to the message field, or to the transcript if the field is disabled.
When the focused button disappears in the resume panel, the panel MUST move focus to its filter.
When the focused `Continue` button disappears as the login waiting view opens, the panel MUST move focus to its `End login` button.

Only one control in one view MUST carry the point fill. The holder is the primary action of an open request, or the open panel.
With no request or panel open, it is the live state tag of a running open thread.
With no running turn, it is `Send` in the message field of an idle open thread. With no open thread, `Send` MUST NOT carry the point fill.
On the empty view, it is the main `Start thread` button. The sidebar `Start thread` button MUST NOT carry the point fill.

The open thread view MUST carry the hue of its thread.
A view with no open thread MUST carry no hue.
Checked native radios and checkboxes MUST use the point colour and maintain at least 3:1 contrast against their ground. Panel actions MUST inherit the open thread's hue.

### Text input

The shared input contract applies to every editable field, including prompts, question answers, search, review targets, credentials, titles, and paths.
Authored text MUST retain its accepted scalar sequence. Whitespace-only eligibility checks MUST NOT trim nonblank text before storage or submission.
Derived search keys and display escapes MUST remain separate from canonical text and selected server identities.
Multiline adapters MUST fold CRLF and lone CR to LF once under [input-text.md](../../dal/spec/input-text.md).
A multiline paste into a one-line field MUST fail atomically with a field error and preserve the old value and selection.
A dropped text with a line break MUST fail the same way.
The one-line fields include basic Other answers, single-line editors, the API key, the base branch, the commit id, and the thread filter. Structured notes and textarea answers accept multiline text.
The one-line field error MUST read `This field takes one line. Nothing was pasted.`, and the next edit MUST clear it.
The rejected candidate MUST remain recoverable without inserting a prefix.

The browser owns native editing, selection, composition, and undo within each field.
Native editing MUST pass the shared grapheme corpus. A failing browser MUST receive a tested adapter correction before release.
Application replacements and range conversions MUST preserve the extended grapheme boundaries required by the shared contract.
DOM selection offsets and JavaScript string indices are UTF-16 code units. They MUST NOT be used as UTF-8 byte or grapheme counts.
Conversion to protocol byte offsets MUST validate the original scalar sequence and both range endpoints.
An invalid or stale keyword span MUST leave the original text visible without marks, as the shared offset contract requires.
`TextEncoder` replacement of a lone surrogate MUST NOT turn an invalid candidate into accepted input.
Transient unpaired surrogates MAY remain in adapter-owned composition state. They MUST NOT enter requests, history, storage, search, or keyword calls.

Composition ownership MUST cover `compositionstart`, updates, the final text commit, and the key event that ends that composition.
`isComposing`, `Process`, and legacy `229` signals supplement that ownership. A single false flag MUST NOT release a committing key to application shortcuts.
Enter, Escape, arrows, Tab, approval keys, history, palettes, steer, and follow-up shortcuts MUST defer while composition owns them.
Composition cancellation MUST restore the prior committed text and selection without sending, interrupting, dismissing, or accepting a request.
An oversized composition commit MUST remain recoverable and unsent. It MUST NOT become a truncated prefix or a partial cluster.
Synthetic event tests MUST be supplemented by the real browser and IME gates in [input-text.md](../../dal/spec/input-text.md).

A completion MUST bind its field, draft revision, query, and selection range before replacement.
An asynchronous result MUST be discarded when any binding changes. It MUST NOT edit active composition or split a grapheme.
An accepted replacement MUST form one undoable edit and preserve the chosen path's original scalar sequence.
Draft recovery, question review, chip expansion, history, and follow-up editing MUST preserve the same committed text.
Each invalid field MUST expose its error through `aria-describedby` and an alert without moving focus away from the recoverable draft.

### Composer

The composer presents one unified card containing the message field, attachments, inline pickers, and submit controls.
Inline pickers let the user open `/model` and choose effort, approval, and sandbox without leaving the composer.
The sandbox picker and `/sandbox` panel MUST mark the requested mode and distinguish it from the effective mode when they differ.
A choice made before a thread opens MUST apply to the next new thread. Switching threads MUST restore each thread's own choice.
The client MUST send that choice as `sandboxPolicy` on each `turn/start` without changing `settings.toml`.
An explicit `off` MUST send `dangerFullAccess`. Without a choice the client MUST omit `sandboxPolicy`.
Inline pickers hide while a request card is open.
The primary submit control MUST read `Send` while idle, `Interrupt` while working with empty input, and `Steer` when text or attachments exist.
Activating `Interrupt` MUST interrupt the running turn, and a secondary `Interrupt` control MUST stay available when drafting during a turn.
Floating `/` and `@` completion popups MUST overlay above the composer card without shifting input height or animating on entrance. Slash, mention and prompt history completions MUST mark only the ranker's matched spans in the winning field using the command palette's emphasis.
Completion lists MUST fit between the visible header and composer and keep the keyboard selection visible. Completion help MUST NOT overlap the message label. Compact layouts MUST expose full picker values to touch and keyboard users.

While a turn runs, Alt+Enter MUST queue the message as a follow-up. Enter MUST steer the turn instead.
The queue MUST refuse a 33rd follow-up with the warning `Follow-up queue is full (32); wait for the active turn or press Esc`.
A refused follow-up MUST leave the composer draft and its recovery copy intact.
The tucked follow-up queue MUST sit directly above the composer card and list each follow-up by its first line.
While a turn runs, each queued follow-up MUST offer `Steer now` to remove it from the queue and steer the turn.
Pressing `Cmd/Ctrl+ArrowUp` in the message field MUST recall the latest queued follow-up into the composer.
Edit MUST put the follow-up's text into the message field and remove the follow-up from the queue.
Remove MUST drop only the follow-up that it names.

ArrowUp MUST recall the previous message when the caret is at the start of the message field and nothing is selected.
ArrowDown MUST recall the next message when the caret is at the end or while you browse. It MUST restore the draft after the newest message.
Typing into a recalled message MUST make the edited text the draft. The caret MUST move to the start of the message field after each recall.

Text of 10 or more lines pasted into the message field MUST become a chip that shows its line count. Show MUST expand the chip text in a read-only block, and Remove MUST drop the chip.
Line counting MUST occur after the shared line-ending conversion. The chip MUST preserve the final LF and every other accepted scalar.
Chip identities MUST remain separate from Unicode text. Expanding a chip MUST recover its exact accepted text.
Pasted images MUST be PNG, JPEG, WebP, or GIF files of at most 5 MiB. The composer MUST keep at most 10 images. When a model cannot accept images, the composer MUST refuse the image and direct the user to `/model`.

Enter MUST send or steer with the typed text, then the pasted texts, then the images, as one message. A follow-up MUST keep the chips for the next send.
An empty typed text MUST NOT add a text item to the message.
Send, steer, and queue MUST carry the typed text exactly as typed.
A whitespace-only typed text alone MUST NOT be sent.
The composer MUST then show `Enter a message before sending.`
A whitespace-only typed text that goes with chips or images MUST be sent as typed.
A message with NUL or an unpaired surrogate MUST stay in the composer with an error, and MUST NOT be sent.
A message whose input array exceeds 15 MiB of JSON MUST stay in the composer with an error, and MUST NOT be sent. The limit is measured on the input array, not on the whole turn/start request.
The client MUST count UTF-8 bytes of the complete serialized input array, including expanded chips, JSON escapes, and image items.
It MUST NOT estimate that limit with JavaScript string length. Rejection MUST retain text, selection, chips, and the unsent candidate.
The client MUST remove one slash from a message that starts with `//` on the send, steer and queue paths.

A message that starts with `!` MUST be a shell command, and Enter MUST run it in the thread's working directory.
The command MUST be the exact text after `!`, spaces included.
The field MUST be labelled `Shell command` in shell mode.
The help line MUST read `Enter runs the command in <cwd>. It is not sent to the agent.`
The client MUST call `command/exec` with `sh -c`, or with `cmd /C` on Windows.
The client MUST time out a shell command after 120 seconds and keep at most 64 KiB of output.
A shell command MUST commit one row to the transcript and MUST NOT be journaled.
The output MUST become a chip labelled `[Shell #n exit N, L lines]`. The next message MUST send the chip's text as one more text block.

Review quotes, side answers, and keyword insertions MUST preserve the draft's command, shell, and mention classification.
During a command, shell line, or active mention, the composer MUST reject insertion and explain how to retry.
Inserted text classified alone as a command, shell line, or escaped slash MUST become a removable text chip.
Text ending in a mention at the insertion caret MUST also become a chip.
The chip MUST send the original text unchanged.
Other insertions MUST append editable message text.

In unified and split review views, each diff line number MUST offer a button that starts or extends a quote range.
Button names MUST distinguish old and new lines with the same number.
The first click MUST select the side and line number of the clicked button, even on unchanged lines.
Shift-click MUST extend the range on the original side.
A quote range MUST contain consecutive line numbers from one side of one hunk.
It MUST include unchanged lines and skip lines without a number on that side.
Quote lines MUST insert the path, side, range, and fenced lines into the open draft as plain text.
The header MUST start with `File ` so every path enters an empty draft as message text.
The path MUST appear in double quotes inside a code span longer than any backtick run in the path.
The client MUST escape double quotes, backslashes, line breaks, control characters, and bidirectional controls in the path.
The fence MUST be longer than any backtick run in the quoted lines.
Diff cards outside the review view MUST NOT offer quote buttons.

A shell line that the shared blank rule accepts MUST NOT run. It MUST ask for a command after the shell prefix.
A shell command whose call fails MUST show a failed row and MUST NOT make a chip.
A shell command with no open thread, or in a thread with no working directory, MUST show `Open a thread before running a shell command` and MUST keep the draft.
A shell command that finishes after the user opens another thread MUST NOT add its row or its chip to that thread.
Alt+Enter MUST NOT queue a message that starts with `!`. It MUST show `Shell commands run with Enter`.
The output fence MUST be longer than any run of backticks in the output, and MUST be at least three backticks.

A message that starts with `!!` MUST run as a local shell command out of agent context.
Local shell mode MUST label the field `Local shell command` and MUST NOT attach a shell context chip.
Both `!` and `!!` shell drafts MUST NOT trigger prompt keyword matching.
`Shift+Tab` in the composer MUST cycle reasoning effort when the model supports efforts, or cycle approval mode otherwise.
`Ctrl+R` in the composer MUST open reverse prompt history search without adding live regions.
The composer MUST persist unsent drafts per thread under `dalgona.draft:<threadId>` and clear them on submit.
`@` completion MUST support `@folder/` prefixes, `@path:L1-L2` line ranges, and `@Symbol` results from `dalgona/symbol/search`.

| Key | Caret and selection | Effect |
|---|---|---|
| ArrowUp | At the start, nothing selected | Recalls the previous message you sent. |
| ArrowDown | At the end, or while browsing, with nothing selected | Recalls the next message, or restores the draft. |

While a turn runs, the first Escape MUST show `Esc again to interrupt` in the help line for two seconds.
A second Escape within those two seconds MUST interrupt the turn.
During a rate-limit wait, one Escape MUST interrupt the turn at once.
Failed interrupts MUST show `Interrupt failed: <cause>`.
Escape while no turn runs MUST do nothing.

An `@` that starts a word MUST start a file search for the text after it, up to the next whitespace.
The file search MUST wait 120 milliseconds after the last keystroke and MUST NOT run for an empty query.
The file search MUST use the open thread's working directory as its only root, even when the thread is not listed.
The client MUST take that directory from the required top-level `cwd` of the `thread/start` or `thread/resume` response.
With no working directory known, the file search MUST send no request and MUST show no files.
The file list MUST show up to 20 files, each with its file name and its path.
Arrow keys move only through the shown rows, at most 20.
Enter or Tab MUST insert the highlighted path as `@<path>` followed by a space, and MUST NOT send the message.
A bare `@` MUST list files only.
`@m:` MUST list active thread preset roles and visible models without starting a file search.
The empty query MUST show roles with their target models before catalog entries.
Accepting a role MUST insert `@<role>` followed by a space.
In any other open query, up to 4 visible models matching by id or name MAY follow the files and MUST precede the symbols.
A model row matches when its id or display name matches exactly, by prefix, or by substring.
Model rows MUST use the shared completion ranker.
File rows MUST keep server order and fill the rest of the list cap.
Enter or Tab on a model row MUST insert `@<provider>/<model>` followed by a space, without `m:`.
That insert MUST NOT send the message or change the model.
The list heading MUST be `Files`, `Models`, or `Files and models` by what it holds.
The file and symbol rows MUST keep the order of the server.
The server resolves `@<provider>/<model>[:<effort>]` as a model mention only when no workspace file has that path.
The loaded catalog MUST list the model with a usable credential, else the text stays as typed.
Unresolved model mentions MUST remain plain text and produce one notice naming each distinct mention and its reason.
The client MUST send the text unchanged.
A change to the text after `@` or to the search root MUST clear the file list at once.
A reply for an earlier search MUST NOT change the list.
When the root changes and the mention still has a query, the client MUST search again under the new root.
While a mention lookup is pending, Enter MUST send the draft and Tab MUST move focus.
A caret move inside the same `@` word MUST NOT start another search.
Escape MUST close the file list and MUST keep the message field.
A change to a different search root MUST clear that dismissal.

### Commands and panels

Only literal ASCII `/`, `!`, and `@` MAY trigger their command grammar.
Unicode lookalikes MUST remain text. Parsing MUST NOT normalize the draft or trim argument payloads.
Removing the explicit `//` escape or `!` shell marker MUST preserve the remaining text exactly.

A message that starts with `/` MUST open the command list.
The command list MUST rank command names against the text after `/` with the shared completion ranker.
The ranker MUST order matches as exact, prefix, substring, subsequence, then trigram overlap.
The ranker MUST compare NFC text and retry misses with decomposed text. Highlights MUST cover complete graphemes in the original field.
Ties MUST keep declaration order.
An empty text MUST list every command in declaration order.
An ASCII space in a slash command MUST hide the command list.
The composer MUST NOT offer file completion for a command argument.
Enter on a command with an ASCII space MUST keep the draft.
Enter in this state MUST NOT open a panel, send the draft, or show an unknown-command error.
ArrowUp and ArrowDown MUST move the highlight through the list.
Enter or Tab MUST open the highlighted command's panel and clear the message field only when its preconditions hold.
An unavailable slash command MUST show its precondition label and MUST preserve the draft on activation.
Without an open thread, `/model`, `/preset`, `/settings` and `/help` MUST remain available when connected. The menu MUST show the first applicable label in this table.

| Condition | Label | Slash commands |
|---|---|---|
| Disconnected | `Needs connection` | All except `/exit`, `/help` and `/sandbox` |
| No open thread | `Needs active thread` | `/clear`, `/compact`, `/fork`, `/tree`, `/revert`, `/advisor`, `/mail`, `/review`, `/flow`, `/agents`, `/btw`, `/undo-files`, `/handoff`, `/copy` |
| Turn running | `Needs idle thread` | `/new`, `/clear`, `/compact`, `/fork`, `/tree`, `/revert`, `/undo-files`, `/handoff`, `/run` |

Menu activation and form submission MUST check the same command preconditions before clearing the draft.
Escape MUST close the command list and MUST keep the message field.
Recalling a message or editing a follow-up MUST reopen the command list when the text starts with `/`.
A message that starts with `//` MUST be sent with one slash removed.
A first word that holds a second slash, such as `/etc/hosts`, MUST be sent as text.
The client MUST handle `/exit` locally, even while offline, during a turn, or without an open thread.
It MUST preserve thread history and leave other clients connected.
Outside editable fields, typing `/exit` then Enter MUST work in open dialogs and during pending requests without answering them.
The client MUST recognize a slash entered with Shift.
Message and Local command MUST exit on Enter only when the field contains exactly `/exit`.
Other editable fields MUST handle `/exit` as field input without triggering the global exit shortcut.
The client MUST release its connection without interrupting the turn, stop automatic reconnects and request tab closure.
If the tab stays open, only a closed notice and a Reconnect action MUST remain.
Reconnect MUST receive focus when the client closes.
Activating Reconnect MUST move focus to the composer.
The `/clear` confirmation MUST ask `Clear the model context?`
After confirmation, `/clear` MUST send `thread/clear` for the idle thread and keep the transcript visible.
Success MUST acknowledge that context was cleared and thread history kept.
The Keys panel MUST list every slash command with its summary.
Keys MUST describe `@` search across paths, symbols, and models. Keys MUST explain that `@m:` lists preset roles first, then models. Keys MUST explain `auto` on supported models and the focus and finished-row requirements for `Ctrl+O`.

Submit with a command name that no command has MUST NOT send the message.
That submit MUST show `No command named /<name>. Start with // to send a message that begins with /.`
Once the error appears, the command menu MUST NOT repeat it.
The `/preset` palette title MUST match the slash command summary.

| Command | Panel | Summary |
|---|---|---|
| `/model` | model | Choose a model or preset |
| `/run <target> [prompt]` | agents | Run `boost`, `teamwork`, `swarm`, or a workspace `.star` file while connected with no turn running |
| `/sandbox [mode]` | sandbox | Inspect sandbox status or request `read-only`, `workspace-write`, or `off` for this thread |
| `/settings` | settings | Change theme, verbosity, approval, status items, edit review, and notifications |
| `/login` | login | Log in to a provider |
| `/resume` | resume | Open an earlier thread |
| `/new` | new | Start a new thread |
| `/clear` | clear | Reset model context without changing the thread or removing its history |
| `/exit` | none | Disconnect this client and stop automatic reconnects |
| `/compact` | compact | Compact this thread |
| `/fork` | fork | Fork this thread at a turn |
| `/tree` | tree | Move to another branch of this thread |
| `/revert` | rewind | Rewind to before a turn |
| `/advisor` | advisor | Show or change the advisor |
| `/mail` | mail | Show mail and turn run-on-mail on or off |
| `/review` | review | Review changes |
| `/help` | keys | Show keys |
| `/preset` | preset | Choose a model preset or configure the Decider |
| `/usage` | usage | Show spending and provider quotas |
| `/flow` | flow | Inspect callers of changed symbols |
| `/agents` | agents | Inspect subagent topology and lanes |
| `/btw` | btw | Ask a side question without changing the thread |
| `/undo-files` | undo-files | Restore files edited in the last turn |
| `/bug` | bug | Prepare a redacted diagnostic bundle |
| `/handoff` | handoff | Start a fresh thread with a handoff brief |
| `/copy` | copy | Copy or export the current thread |
| `/mcp` | mcp | Inspect and manage MCP servers |
| `/keywords` | keywords | Inspect active prompt keywords |

Pressing `Cmd/Ctrl+K` MUST toggle the global command palette without entrance animation.
The global command palette MUST rank Commands and Threads with the shared completion ranker.
It MUST match a command title before its keywords and a thread title before its project, preview, and identifier.
It MUST highlight only matched title characters and display shortcut keycaps.
A command whose active-thread, idle-thread, or connection precondition is unmet MUST show its precondition label and MUST NOT run.
Pressing `?` while no field has focus MUST open the key list.
Escape MUST close a panel and MUST return focus to the element that opened it.
When the opener of a panel is gone, disabled, or the page body, closing the panel MUST move focus to the message field.
While the message field is disabled, that focus MUST go to the transcript.
Focusing the transcript MUST NOT scroll the page or the transcript.
Choosing a thread in the resume panel MUST keep the panel open until the attempt to open that thread ends.
While that attempt runs, the resume panel that started it MUST disable its thread choices.
During that attempt, the resume panel that started it MUST show `Opening thread…` as status text inside its dialog.
A resume panel that opens while an attempt from an earlier resume panel runs MUST enable its thread choices.
That resume panel MUST NOT show `Opening thread…` for the earlier attempt.
An action that a panel starts and that ends after that panel closed MUST NOT close the panel that is open then.
A panel MUST keep its title and footer inside the viewport.
When a panel is taller than the viewport, only its body MUST scroll.
`web/checks/panel-footer.js` checks these rules for the open panel and for each provider choice of the login panel.

The resume panel ranks thread titles, previews, and identifiers with the shared completion ranker as the user types.
Reverse prompt history search and the login provider filter MUST use the same ranker.
The provider filter MUST match name, id, and aliases.
Conversation search starts after a 300 ms pause only when the filter contains at least one Unicode-whitespace-separated term.
Every term MUST contain at least three Unicode scalars, matching the daemon's conversation search eligibility rule.
Padding and separators MUST NOT count toward a term's minimum length.
The search MUST send the unchanged filter. Derived local matching keys MUST NOT change the field or result identities.
`ab ` and `abc de` MUST stay in local filtering without a search request. ` abc ` MUST search with its spaces preserved.
Each new keystroke cancels the pending search and discards its results.
The client discards search results from an earlier connection.
The `Matches in conversations` section shows each matching title and snippet.
Selecting a match opens its thread and closes the panel.
An empty conversation search MUST name the query and suggest another search.
A failed search shows `Search failed: <cause>.` and a Try again button.

The Settings panel MUST save only the settings whose values changed, in one `config/batchWrite` call.
After a model change, the client MUST refresh settings and their version before closing the model panel.
When Save returns focus to Message, typing MUST work immediately without another focus change.
Each Approval option MUST explain who decides, and Yolo MUST say it skips approval prompts.
Save MUST stay visible while the settings list scrolls. Hidden status items MUST start below their heading and each checkbox MUST be within 16 pixels of its accessible label.
The Settings panel MUST use the wire names that `dalgona/settings/read` lists for the current product.
The panel MUST compare edits with the settings shown when editing began.
It MUST NOT write an untouched setting or a value that is already saved.
A save MUST send the `version` of the settings it read as `expectedVersion`.
When the read has no `version`, the save MUST omit `expectedVersion`.
On `-32600`, the client MUST read the settings again, update untouched fields, and keep unsaved edits.
It MUST then show `Settings changed elsewhere. Review your edits and save again.` and wait for the user.
A rejected value MUST stay in its field so the user can correct it.
An empty or unknown choice MUST NOT be saved, and the panel MUST show `Choose a <label>.` in its body.
After a save, the client MUST apply the theme at once and MUST reload the settings.
A save that changes `approval` or `sandbox.mode` MUST show `Settings saved. Open threads keep their approval and sandbox.`

The login panel MUST list each provider target from `dalgona/auth/providers`.
An API key MUST be sent with `dalgona/auth/start` and `dalgona/auth/submit` only after the user submits it.
A non-empty `keyHint` on an auth target MUST show beneath the API key field and MUST be named in `aria-describedby`.
A login panel opened for a provider MUST start with that provider picked once.
A later plain `/login` MUST start with no provider picked.
Every auth mutation MUST send a canonical RFC 9562 UUIDv7 `operationId`.
The field MUST preserve accepted key text exactly. Invalid provider syntax MUST produce an error without trimming, normalizing, or changing the key.
A provider with multiple advertised flows MUST offer every flow in its descriptor, including `manualCode` paste submission via `dalgona/auth/submit`.
A signed-in provider MUST offer `Sign out` via `dalgona/auth/logout`.
A failed API-key login MUST keep the panel open and MUST show the error under the key field.
An OAuth or Cursor login MUST wait for `dalgona/auth/completed` with its `transactionId`.
A successful login MUST show `Signed in to <provider>`, reload the models, and close the panel.
A failed OAuth or Cursor login MUST show `Login failed` with a Try again action.
The login panel MUST show a Close button in every state, so that a pointer or touch user can leave it.
Closing the login panel or opening another panel MUST cancel a pending transaction with `dalgona/auth/cancel`.
A start response that arrives after the cancel MUST be cancelled with the `transactionId` it returns.

The model panel MUST list each visible model under `Models`, with its description.
Close and Use model MUST stay in the panel footer while model and effort choices scroll.
The model panel MUST list each preset under `Presets`, as the preset, the model, and its default effort.
Choosing a preset MUST fill the model and its default effort.
The model panel MUST save the model and its effort in one `config/batchWrite` call, with the key paths `model` and `model_reasoning_effort`.
The model panel MUST NOT save a model that the list lacks, or an effort that the model does not offer.
Saving a model MUST NOT change the approval or sandbox of the open thread.
A model panel with no models MUST show `No models. Log in to a provider to list its models.` with a Log in action.

The resume panel MUST list threads from `thread/list` with a filter field.
The fork panel MUST list the turns of the open thread and MUST send `thread/fork` with the chosen turn.
The tree panel MUST list the turns with their preview and an Active mark, and MUST send `dalgona/thread/leaf/set` for the chosen turn.
The rewind panel MUST ask for confirmation before it sends `thread/revert`.
The advisor panel MUST show each advisor and MUST offer turning the advisor on or off and resetting it.
The mail panel MUST show run-on-mail, the pending mail count, the automatic-turn count, and the held reason.
It MUST offer turning run-on-mail on or off with `dalgona/mail/set` and MUST show the returned status.
The review panel MUST send `review/start` with the chosen target and MUST NOT send it with an empty branch, commit, or instructions.
Each user message MUST show a Rewind to here control that opens the rewind panel on that turn.
While a turn runs, `/new`, `/clear`, `/compact`, `/fork`, `/tree`, `/revert`, `/undo-files`, and `/handoff` MUST NOT open a panel.
That refusal MUST show `/<name> is unavailable while a turn is working; wait for it to finish or interrupt it first` with Interrupt and Close actions.

The preset panel MUST list presets from `dalgona/preset/list` and apply selections with `dalgona/preset/set`.
Saving or resetting one role MUST preserve every other role's unsaved model and effort in the same scope.
The preset panel MUST end with a Decider section.
The section MUST read `Loading` until `dalgona/decider/list` answers.
It MUST then list an Automatic row and the candidates in server order.
Each row MUST read `<name> · <state>` with names and states in separate left-aligned columns. The saved choice MUST carry an Active tag even when absent from the candidates. State words MUST NOT break across lines.
The Automatic name MUST be `Automatic · <resolved label>`.
The state MUST be `Not checked`, `Checking`, `Ready`, `Unavailable`, `Saving`, or `Sign in with /login <provider>`.
`Ready` MUST follow a successful check of that exact value in the current panel visit.
Choosing a candidate MUST call `dalgona/decider/set` and then `dalgona/decider/check`.
Activating the selected row MUST only check it again. Automatic MUST save an empty spec.
A row that needs sign-in MUST open the login panel for its provider and MUST save nothing.
`Unavailable` MUST show the message of the check as the row detail, linked with `aria-describedby`.
A failed list MUST read `Decider · Unavailable` and MUST retry on activation.
Only a failed save MAY use the single alert of the panel. List and check failures MUST stay in their rows.
The usage panel MUST read `dalgona/usage/read`, show model spend, and display up to 24 provider quota rows with an `unavailable` fallback.
The flow panel MUST query `dalgona/flow/query` and group callers under `Untouched callers` and `Updated callers`.
The topology viewer (`/agents`) MUST read `dalgona/topology/read` and render a 2D pan-zoom D2 SVG canvas at 640 px and wider.
Below 640 px or when D2 rendering fails, the topology viewer MUST fall back to a vertical lane tree.
The `/btw` drawer MUST open as a scrim-free frosted non-modal dialog and call `dalgona/btw/ask` without mutating thread transcript or prompt history.
The `/undo-files` panel MUST run a dry-run preview with `dalgona/thread/undoFiles` before restoring files on confirmation.
The `/bug` panel MUST build a Tier 1 local redacted preview with `dalgona/bug/bundle` and require explicit consent before Tier 2 submission.
The `/handoff` panel MUST call `dalgona/thread/handoff` and open the returned thread.
The `/copy` panel MUST copy the latest assistant reply or export Markdown and JSON via `dalgona/thread/export`.
Copy and side question panels MUST report success only after the clipboard accepts the text.
The `/mcp` panel MUST inspect servers from `mcpServerStatus/list` and `dalgona/mcp/config/read`, reconnect with `dalgona/mcp/reconnect`, and remove editable entries with `dalgona/mcp/config/write`.
The `/keywords` panel MUST list active keywords, test matches with `dalgona/keywords/match`, and insert keywords into the composer.

### Accessibility

Text MUST meet a contrast ratio of 4.5 to 1 against its ground, and interface parts MUST meet 3 to 1. The contrast test in `web/src/lib/theme/contrast.test.ts` checks each theme.

Reverse history search and unselected, enabled preset, Decider, and sandbox buttons MUST use the strong border role.

Each focusable control MUST show a 2 px focus ring. The keyboard paths test in `web/src/lib/components/App.dom.test.ts` MUST pass for each path.
Each keyboard path MUST send a message, accept an approval, open and close each panel, or open the review with Ctrl+O.

A scrolling region MUST NOT take a tab stop of its own.
While the title or an action of a request card has focus, ArrowUp, ArrowDown, PageUp, PageDown, Home, and End MUST scroll its details.
Inside the details, those keys MUST keep their native meaning.
Each thread button MUST be a native button, so Tab reaches it and the browser scrolls the thread list to it.

Each visible control MUST be at least 24 by 24 CSS pixels. Under a fine pointer, each button and select MUST be at least `--control-height` tall. Under a coarse pointer, every visible interactive target MUST measure at least 44 by 44 CSS pixels (`--control-height-coarse`). Radio and checkbox inputs measure through their enclosing label. `web/checks/target-size.js` checks these rules.

Form text MUST be at least 16 pixels. `web/checks/input-size.js` checks this rule.

Under `prefers-reduced-motion: reduce`, continuous animations MUST stop, and the elapsed text MUST NOT change without a new item. `web/checks/reduced-motion.js` checks this rule.

The sticky thread header, non-blocking Changed Files drawer, and narrow-viewport dock MUST use translucent frosted `surface` chrome (`--chrome-opacity`, `--chrome-blur`).
Under `prefers-reduced-transparency: reduce`, `prefers-contrast: more`, or `forced-colors: active`, translucent chrome and modal scrims MUST use solid `surface` or `canvas` with `backdrop-filter: none`.
Discrete modal panels MUST materialize along their trigger origin from `@starting-style` `scale(var(--enter-scale))` over `var(--motion-enter)` with `var(--ease-out-curve)`.
Under `prefers-reduced-motion: reduce`, modal transitions and gesture springs MUST drop scale and spring motion.
Pointer-opened panels and drawers MUST retain only a quick opacity fade under reduced motion.
Gesture springs MUST stop at their target without crossing it, or stop immediately when reduced motion takes effect.
Theme changes MUST NOT animate controls, including when the system palette changes.
The narrow sidebar MUST close faster than it opens when sliding.
Thread rows and list options MAY transition only their background colour for at most 150 ms.
Keyboard-initiated dialogs and `/` or `@` popups MUST NOT animate on entrance.
Discrete action buttons MUST transition active press `scale(var(--press-scale))` over `var(--motion-quick)` with `var(--ease-out-curve)`.
High-frequency list rows, `[role="option"]` items, and disabled controls MUST NOT scale on press.

Under forced colours, each state tag and the point button MUST keep a visible border. `web/checks/forced-colors.js` checks this rule.

The page MUST have one status region and one alert region. They MUST be the notice regions.
The question card MUST show each field error and its card error as an alert inside the card. It MUST send its sent status to the notice status region.
The transcript MUST NOT be a live region.
Notice regions MUST announce changes without repeating earlier messages.
A focused approval heading MUST describe any escalation without a second live announcement.
The composer MUST mount its role lookup status before loading starts.
Reverse prompt history MUST expose its controls as a named group.
The sidebar filter and command palette MUST associate each validation error with its input until corrected.
Invalid login submissions MUST focus the field and expose its invalid state.
The side question drawer MUST close when it would fully cover keyboard focus, preserving the newly focused control.

The web client MUST reserve Cancel for approvals and use Close for ordinary panel dismissal. Interface text MUST use thread and thinking for the corresponding wire terms. Client errors MUST identify the failed action and offer a recovery step in text or an adjacent control. Empty filters MUST identify the query and explain how to change or clear it. Placeholders MUST show examples of accepted input.

The compact, fork, tree, rewind, advisor, mail, review, resume, and preset panels MUST show their own error as an alert inside their dialog. They MUST NOT add a notice for it.
The resume panel MUST show its search progress as status text inside its dialog. It MUST NOT add a notice for it.
A failed save in the model or settings panel MUST show a notice.
Failed settings and model saves MUST begin with `Could not save settings:` and `Could not save:` respectively, followed by the cause.
Closing Settings MUST NOT suppress a later save failure notice on the same connection.
The composer MUST show its error as an alert beside the message field. The message field MUST name that alert in `aria-describedby`. The composer MUST NOT add a notice for its error.
The `page live regions` tests in `web/src/lib/components/App.dom.test.ts` check these rules.
`web/checks/approval-actions.js` checks the approval card at 320x568, 375x812 and 667x375. It checks that the card holds its actions and that they do not cover the composer, at both ends of the dock's scroll. It checks that the composer shows its label and one field row, and that it is no taller than that while the dock scrolls. `web/checks/dock.js` checks the composer dock at the start, the middle and the end of the document. `web/checks/sidebar-cap.js` checks the thread list cap and its scroll. `web/checks/status-band.js` checks the band drops and keeps items at narrow widths. `web/checks/band-rows.js` checks, in a window wider than 640 px, that no band item drops and every row ends at the band's right edge. `web/checks/forced-colors-selection.js` checks the selected thread border under forced colours. `web/checks/skip-link.js` checks the skip link to the transcript at 1280x800, on a thread whose transcript holds more than its column shows.

`just live-browser-dalgona` MUST run `web/checks/run.mjs` in headless Chrome or Chromium against the live fixture.
The driver MUST fail on setup errors, page errors or failed checks.
The driver MUST check layout at 667x375 and measure desktop and drawer sidebar width caps.
The driver MUST accept and decline separate pending commands and verify each command's outcome.
The driver MUST check reduced motion during a running turn.
An exhausted poll MUST name the failed check and exit nonzero.
Operators MUST run checks outside the driver separately at their specified viewports.

## Wave 2D and 2E parity

- `/login` MUST group rows under `Signed in`, `Providers`, and `Runners`.
- `/model` MUST select a single model and effort without duplicating Presets.
- `/preset` MUST support `global` and `thread` scopes, with `Reset` restoring `Inherited` global values.
- `/usage` MUST render four kinds (`windows`, `balance`, `localOnly`, `unavailable`) with zero raw token counts.
- `/run <target> [prompt]` MUST dispatch `dalgona/recipe/run`.
- The subagent dock MUST hold a fixed-slot `Agents · N waiting · M working` capsule. Viewing a child thread MUST show a `Back to <parent>` bar.
- `/agents` MUST render Wave-grouped cards and an opt-in 4-palette D2 `Graph` tab from flat `dalgona/topology/updated`.
