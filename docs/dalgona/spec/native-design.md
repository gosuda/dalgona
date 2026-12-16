# Native design

Status: Required design. `internal/dalgona/gui/theme` implements the V02 palettes, the V03 hue rule, and the V05 bindings. `internal/dalgona/gui/chrome` implements shared V05, V07, and V09 chrome. It provides elevated cards, frosted bars, press scale, hover highlights, concentric radii, optical tracking, and keycaps. `internal/dalgona/gui/shell` implements the V06 regions, endpoint lanes, stacked layout, and dock clearance against headless tests. It implements the V07 button color roles and the focus ring. Its application menu stays inside the window at the minimum dimensions. `internal/dalgona/gui/panel` implements the V07 common panel. `internal/dalgona/gui/manage` uses that panel for files, terminals, remote management, diagnostics, and reports. No test covers the other V06 rules for minimum dimensions. This document certifies no desktop client.
The source baseline is `2c036c60b379e7718255a23ebd2c5079d76ec50c`.

## V01: Authority and scope

The Gio client MUST follow the visual system in [DESIGN.md](../../../DESIGN.md).
The [native decision](../decisions/native-client.md) selects Gio and the native client boundary.
The [native overview](native.md) defines completion.
The [component contract](native-components.md) defines interactions.

This document registers native bindings for existing design values.
It also registers the native additions stated below.
These visual bindings MUST NOT change existing terminal or browser design.
This specification PR MUST NOT change values in `DESIGN.md`.

The client MUST retain the browser's thread navigation, workspace, and composer structure.
Each additional feature MUST use a compact panel or an existing control.
Every visible element MUST support a named user action or state.
The client MUST NOT add a permanent dashboard for auxiliary features.

The implementation MUST use the requirement identifiers in this document for [verification](native-verification.md).

## V02: Themes and color roles

The theme setting MUST accept these values.

| Setting | Native behavior |
|---|---|
| `auto` | Follow the operating system and choose `night` or `day`. |
| `auto-soft` | Follow the operating system and choose `soft-night` or `soft-day`. |
| `night` | Use the fixed night palette. |
| `soft-night` | Use the fixed soft night palette. |
| `day` | Use the fixed day palette. |
| `soft-day` | Use the fixed soft day palette. |

An unknown stored theme MUST display as `auto` and MUST NOT be written back without a user action.
The client MUST apply its cached theme before the first visible frame.
Daemon settings MUST replace that cache after initialization.
Only the theme of the endpoint that the most recent window shows MUST replace the cache.
When that window shows no thread, the first endpoint that reports a theme MUST replace the cache.
A theme borrowed from another endpoint MUST NOT replace the cache.
System theme changes MUST update a following theme while the window remains open.
The cached theme MUST contain no credential or workspace content.

The palette MUST use the exact values in [Colour](../../../DESIGN.md#colour).
That table remains the single authority for every theme role.
The client MUST NOT introduce an additional palette or gradient.

Only `canvas`, `surface`, `tone`, and the point MUST provide control fills.
The product mark retains its separate registered brand colors.
Failure, addition, and warning roles MUST color text rather than control backgrounds.
The `faint` role MUST remain decorative.
Text MUST NOT use `faint`.
Syntax and diagram colors MUST resolve through these roles under the [document contract](native-documents.md).

## V03: The point and thread hue

Each view MUST show at most one solid accent control fill.
The point holder MUST follow this order.

| Priority | Holder |
|---|---|
| First | The primary action of the active request or modal panel. |
| Second | The live state tag of the running open thread. |
| Third | Send in an idle open thread. |
| Fourth | New thread in the empty workspace. |

The sidebar New thread control MUST remain quiet.
Controls inside a docked right inspection drawer MUST NOT claim the solid point fill while a thread is active.
An inactive window MUST retain the same point assignment.
Focus MUST use its own ring rather than taking the point fill.
Thread-list hue dots MUST retain their existing identity role.
They MUST NOT become additional filled action controls.

Each thread hue MUST equal `fnv1a32(threadID) % 4` over UTF-8 bytes.
The Go implementation MUST use `hash/fnv.New32a`.
A view without an open thread MUST carry no thread hue.
Its point fill uses hue 1, the empty-view fill of the browser.

The hue order, fills, and inks MUST match [the thread-hue table](../../../DESIGN.md#the-point-and-the-thread-hue).
Those values MUST NOT be copied into another normative palette table.

Soft themes MUST use the corresponding night or day hue pair.
The GUI MUST preserve this registered palette rather than introducing an unrelated desktop accent.

## V04: Typography and text

| Role | Native face |
|---|---|
| Titles and control labels | Bricolage Grotesque, then Pretendard. |
| Prose | Hanken Grotesk, then Pretendard. |
| Hangul | Pretendard through the registered fallback chain. |
| Code and terminal | The user's configured system monospace face, then bundled Source Code Pro, then Pretendard. |
| Figure text | Hanken Grotesk, then Pretendard. Code text in a figure uses Source Code Pro, then Pretendard. |
| Registered icons | Symbols Nerd Font Mono 3.5.1 subset. |

The [platform contract](native-platform.md) defines font packaging and fallback discovery.
The release MUST include required font licenses.
The client MUST use native font data supported by its text shaper.
It MUST NOT require CSS or a browser font loader.

Prose MUST preserve whole Korean words where space permits.
An overlong token MUST wrap within the available width.
Code MUST preserve source whitespace and expose horizontal scrolling inside its explicit code viewer when needed.
Window resizing MUST NOT change stored text, selection anchors, or copied bytes.
Elapsed values, counts, and percentages MUST use tabular figures.
Missing glyphs MUST trigger the registered fallback chain.
The client MUST NOT replace valid input with a guessed character.
Heading sizes MUST NOT increase with depth or fall below body size.

## V05: Native token bindings

All geometry MUST use named tokens.
Geometry values below use Gio logical pixels, represented by `unit.Dp`.
Text sizes use `unit.Sp` and MUST respect the user's text scale.
Physical pixels MUST be derived from the current window metric.

Every entry in [Scale](../../../DESIGN.md#scale) MUST receive its corresponding native binding.
The [component token bindings](../../../DESIGN.md#component-token-bindings) remain authoritative for component-specific geometry.
Native identifiers MUST retain each source token's identity through a documented mechanical name mapping.
For example, `--space-8` maps to `space8`.
The Go package `internal/dalgona/gui/theme` exports each identifier with an upper-case first letter, so `space8` is `theme.Space8`.

Existing pixel geometry MUST map one-to-one to dp at the default desktop metric.
Existing text sizes MUST map one-to-one to sp before user scaling.
Unitless line heights MUST retain their ratios.
Font weights MUST retain their registered numeric values.
Character-based widths MUST use measured advances from the selected font.
Optical tracking values in `em` MUST map to unitless `float32` multipliers of the active font size.
Custom `cubic-bezier(x1, y1, x2, y2)` curves MUST map to four unitless `float32` constants suffixed `X1`, `Y1`, `X2`, and `Y2`.
Motion durations MUST map to `time.Duration`.
Tactile scale ratios and layer opacities MUST map to unitless `float32` constants.
Translucent backdrop blur values MUST map one-to-one from CSS pixels to `unit.Dp`.
Gio MUST retain the binding without simulating backdrop blur.
Under reduced transparency or increased contrast, native translucent chrome MUST fall back to opaque `Surface` (`1`) with `0` blur.
Native bars and scrims MUST become opaque when macOS reduces transparency or Windows disables transparency effects.
Linux MUST follow the application's own transparency setting. A missing Windows transparency setting MUST leave the application default unchanged.
The implementation MUST NOT reinterpret component-showcase geometry as application-shell geometry.

The native client MUST register these shared motion, tracking, and chrome bindings from [Scale](../../../DESIGN.md#scale).

| Shared token | Native constant | Native value |
|---|---|---|
| `trackingDisplay` | `theme.TrackingDisplay` | `-0.022` |
| `trackingTitle` | `theme.TrackingTitle` | `-0.015` |
| `trackingBody` | `theme.TrackingBody` | `-0.005` |
| `trackingCaption` | `theme.TrackingCaption` | `0.01` |
| `motionEnter` | `theme.MotionEnter` | `180ms` |
| `easeOutCurve` | `theme.EaseOutCurveX1..Y2` | `0.22, 1, 0.36, 1` |
| `easeInOutCurve` | `theme.EaseInOutCurveX1..Y2` | `0.65, 0, 0.35, 1` |
| `pressScale` | `theme.PressScale` | `0.97` |
| `enterScale` | `theme.EnterScale` | `0.96` |
| `chromeOpacity` | `theme.ChromeOpacity` | `0.95` |
| `chromeBlur` | `theme.ChromeBlur` | `16 dp` |
| `scrimOpacity` | `theme.ScrimOpacity` | `0.8` |

The native client MUST register these additional bindings.

| Native-only token | Value | Origin |
|---|---|---|
| `inputTextSize` | 16 sp | Native mapping of the browser accessibility minimum. |
| `windowDefaultWidth` | 1280 dp | Desktop first-open client-area width. |
| `windowDefaultHeight` | 800 dp | Desktop first-open client-area height. |
| `windowMinWidth` | 320 dp | Small-window width contract. |
| `windowMinHeight` | 320 dp | Desktop minimum with scrollable panels. |
| `railDefault` | 272 dp | Navigation width before a user preference. |
| `railMin` | 200 dp | Minimum docked navigation width. |
| `railMax` | 420 dp | Maximum docked navigation width. |
| `transcriptMaxWidth` | 896 dp | Existing `56rem` content maximum. |
| `shellStackWidth` | 832 dp | Existing `52rem` shell breakpoint. |
| `threadListStackCap` | 288 dp | Existing `18rem` list cap. |
| `statusCompactWidth` | 640 dp | Existing `40rem` header breakpoint. |
| `statusDropFolderWidth` | 480 dp | Existing `30rem` band threshold. |
| `statusDropQueueWidth` | 416 dp | Existing `26rem` band threshold. |
| `statusDropEffortWidth` | 256 dp | Existing `16rem` band threshold. |
| `statusDropMarkWidth` | 192 dp | Existing `12rem` band threshold. |
| `followDistance` | 32 dp | Existing transcript follow threshold. |
| `requestScrollStep` | 48 dp | Existing request scrolling increment. |
| `modalMaxWidth` | 1120 dp | Existing `70rem` modal maximum. |
| `idleDockClearance` | 96 dp | Existing `6rem` narrow-window clearance. |
| `titleBasis` | 256 dp | Existing `16rem` header title basis. |
| `bandMinWidth` | 128 dp | Existing `8rem` status band minimum. |
| `drawerDockWidth` | 1120 dp | Wide viewport threshold for docking the right inspection drawer. |
| `drawerMinWidth` | 360 dp | Minimum drag-resized width of the docked right inspection drawer. |
| `drawerDefaultWidth` | 440 dp | Default width of the docked right inspection drawer. |
| `drawerMaxWidth` | 680 dp | Maximum drag-resized width of the docked right inspection drawer. |
| `workspaceMinWidth` | 480 dp | Minimum center workspace width preserved beside the docked drawer. |
| `leadingWrapped` | 1.4 | Minimum baseline advance in em for multiline text. |
| `railMaxFraction` | 0.30 | Maximum fraction of the window width for docked navigation. |
| `headerWideMaxHeight` | 64 dp | Header limit at 1280×800 and default text scale. |
| `headerCompactMaxHeight` | 80 dp | Header limit at 900×600 and default text scale. |
| `smallHeaderHeight` | 96 dp | Minimum-window header allocation at 1×. |
| `smallZoomHeaderHeight` | 80 dp | Minimum-window header allocation at 2×. |
| `smallReadingHeight` | 96 dp | Minimum-window reading allocation at either text scale. |
| `smallDockHeight` | 128 dp | Minimum-window idle dock allocation at 1×. |
| `smallZoomDockHeight` | 144 dp | Minimum-window idle dock allocation at 2×. |
| `requestToolbarHeight` | 56 dp | Minimum-window toolbar during a decision at 2×. |
| `requestViewportHeight` | 264 dp | Minimum-window decision area at 2×. |
| `requestHeadingHeight` | 88 dp | Decision heading and context allocation. |
| `requestEvidenceHeight` | 64 dp | Scrollable evidence allocation. |
| `requestFooterHeight` | 112 dp | Decision action allocation including focus clearance. |
| `resizeEdgeWidth` | 4 dp | Navigation and inspection divider width. |
| `scrollTrackWidth` | 10 dp | Scrollbar track reservation. |
| `scrollThumbWidth` | 4 dp | Resting thumb width. |
| `scrollThumbActiveWidth` | 6 dp | Hovered or dragged thumb width. |
| `scrollInset` | 2 dp | Space around a scrollbar thumb. |
| `scrollThumbMinLength` | 28 dp | Minimum thumb length when the track permits. |
| `terminalCursorWidth` | 2 dp | Terminal bar and underline cursor thickness. |
| `turnRailWidth` | 18 dp | Turn marker strip width. |
| `turnRailTickWidth` | 6 dp | Resting turn marker width. |
| `turnRailTickHeight` | 2 dp | Resting turn marker thickness. |
| `turnRailActiveTickHeight` | 3 dp | Active or hovered marker thickness. |
| `emptyMarkSize` | 48 dp | Mark on an empty workspace. |
| `folderPopoverWidth` | 360 dp | Folder detail width limit. |
| `tooltipMaxWidth` | 320 dp | Tooltip width limit. |
| `choiceRowHeight` | 34 dp | Row estimate for completion list previews. |
| `selectorWidth` | 240 dp | Quick selector width. |
| `selectorMaxHeight` | 220 dp | Quick selector height limit. |
| `paletteTopOffset` | 72 dp | Command palette top offset limit. |
| `paletteMaxWidth` | 620 dp | Command palette width limit. |
| `paletteListMaxHeight` | 320 dp | Command result list height limit. |
| `paletteRowHeight` | 38 dp | Command palette row height. |
| `panelCompactSpan` | 256 dp | Physical panel clearance before text scaling. |
| `panelCompactTextHeight` | 256 sp | Height threshold for compact padding at the active text scale. |
| `topologyMinWidth` | 480 dp | Width required for the topology graph. |
| `topologyCanvasHeight` | 280 dp | Topology graph viewport height. |
| `findBarWidth` | 460 dp | Find bar width limit. |
| `filePreviewHeight` | 480 dp | File image preview height limit. |
| `thumbnailHeight` | 240 dp | Transcript thumbnail height limit. |
| `figureDefaultHeight` | 180 dp | Initial height for a figure with unknown dimensions. |
| `figureMinHeight` | 64 dp | Lower bound for a pending figure. |
| `figureMaxHeight` | 480 dp | Upper bound for a pending figure. |

Native geometry tokens MUST bind the diff-line radius to 3 dp and the nested radius to `max(0, outer radius minus inset)`.
Send MUST use a 6 dp radius inside the field's 14 dp radius.
Compact actions MUST use 8 dp of horizontal padding.
The turn gap MUST be 16 dp.

The rem conversions above use the browser's 16-pixel baseline.
Text scaling MUST NOT change those logical geometry definitions.
Minimum heights MUST expand when scaled text or wrapped content needs more space.

The native `inputTextSize` overrides the generic 15-pixel Field input value only for editable native form text.
This override implements the stronger 16-pixel form requirement in [the web contract](web.md#accessibility).
It MUST NOT change the 15-sp prose size.
Multiline native text MUST use at least 1.4 leading, with prose, lists, headings and notices limited to 40 em and 75 grapheme clusters per line.
No existing browser or terminal token changes in this PR.

## V06: Shell and responsive layout

The main shell MUST follow [App.svelte](../../../web/src/lib/components/App.svelte).
Above `shellStackWidth`, it MUST contain a collapsible, drag-resizable sidebar and a workspace.
Navigation MUST default to 272 dp wide and start collapsed on first entry into an active thread.
Docked navigation MUST stay between 200 and 420 dp and use at most 30% of the window width.
Docking MUST leave at least 480 dp for the workspace after accounting for inspection.
If docking cannot fit, navigation MUST overlay the workspace without changing saved preferences.
Sidebar width and collapsed state MUST persist alongside the window frame.
The sidebar header, thread filter input, and Waiting filter pill MUST stay pinned above the scrollable thread list.
Threads MUST group by workspace directory under endpoint headers when multiple endpoints exist or an endpoint is not connected.
Each lane header MUST show the endpoint display label and its phase word.
The phase words display sentence case for the canonical phase tokens `idle`, `connecting`, `connected`, `reconnecting`, `offline`, `incompatible`, and `failed`.
`Idle` MUST NOT carry a warning or failure treatment.
A lane header MUST use text roles only, with no lane fill, point, thread hue, or per-endpoint accent.
The workspace MUST contain the header, transcript, and dock in that order.
At default text scale the header MUST keep controls named and reachable within 80 dp at 900×600 and 64 dp at 1280×800.
The connected empty workspace MUST tell users how to select a thread.
The transcript MUST scroll within its workspace column.
On wide windows, the dock MUST center notices, request cards, and the composer within `transcriptMaxWidth` with outer padding and a top frosted divider.

At or below `shellStackWidth`, the shell MUST collapse navigation into a slide-over drawer toggled from the header or `Cmd/Ctrl+B`.
The conversation MUST receive full viewport height by default when the drawer is closed.
The drawer MUST dismiss on backdrop scrim click, `Escape`, or thread selection and MUST settle within `motionEnter` with zero idle frames.
The navigation scrim MUST multiply its resolved opacity by the drawer's visible fraction.
The dock MUST remain reachable at the window bottom.
Its measured height MUST reserve space after the final transcript row.
An idle dock MUST preserve `idleDockClearance` when the available window height permits it.

At minimum dimensions, every action MUST remain reachable through explicit scrolling.
At 320×320 dp, the idle shell MUST reserve space for the header, reading area and dock, in that order.
It MUST reserve 96/96/128 dp at 1× text scale and 80/96/144 dp at 2×.
At 320×320 dp with 2× text, decisions MUST use a 56 dp toolbar and a 264 dp request viewport.
The viewport MUST reserve 88 dp for the heading, 64 dp for evidence and 112 dp for the footer.
The shell MUST NOT acquire horizontal scrolling from prose or controls.
Long model names, paths, errors, and titles MUST wrap or truncate through their declared rules.
Complete values MUST remain available to selection, details, or accessible descriptions.
The narrow layout MUST NOT remove a required action.

Files, terminals, remote management, diagnostics, and reports MUST use the common panel shell.
At or above `drawerDockWidth`, Changes, Files, and Terminal MUST dock as a collapsible non-modal right inspection drawer beside the workspace.
The right drawer MUST start closed on application startup and MUST NOT persist its open state across restarts.
Its drag-resizable left edge MUST default to `drawerDefaultWidth`, clamp within `drawerMinWidth` to `drawerMaxWidth`, and preserve `workspaceMinWidth`.
Drawer width MAY persist alongside the window frame, and drawer slide motion MUST settle within `motionEnter` with zero idle frames.
Below `drawerDockWidth`, inspection routes MUST open in the centered modal panel shell and transfer across `drawerDockWidth` without dropping live state.
Inspection and full output MUST share one host and preserve operation, position and input owner across presentation changes.
Displaying changes MUST NOT start review work.
Opening inspection or full output MUST NOT permanently add workspace columns.
Closing a panel MUST restore the prior transcript position and composer draft.

## V07: Controls and panels

Button variants MUST retain the roles in `DESIGN.md`.
Secondary controls MUST use `tone`, `strong`, and `text`.
Quiet controls MUST have no fill or edge at rest.
Destructive controls MUST use a failed-text label and edge.
Disabled controls MUST use `tone`, `line`, and `dim`.
Every focusable control MUST draw the registered focus ring.
When the transcript itself has keyboard focus, its viewport MUST show the full focus ring inside all four edges.
The client MUST paint each focus ring outside its control clip boundary so focus outlines never clip.
Content images MUST retain one clip and an inset 10% palette-ink edge through loading, success and failure, with a separate Strong boundary when interactive.
Full-width rows MUST keep the entire focus ring inside the scroll viewport and clear of the scrollbar and option mark.

Shared native chrome MUST render through `internal/dalgona/gui/chrome`.
Elevated cards MUST pair the `surface` fill and `line` hairline border with a top highlight edge when high contrast is inactive.
Rounded borders MUST paint their full width inside the bounds and preserve the declared color along straight edges.
Frosted chrome bars MUST apply `chromeOpacity` over `surface` and MUST fall back to opaque `surface` with `0` blur under reduced transparency or high contrast.
The `/btw` zero-journal side modal MUST render its header and controls through `chrome.FrostedBar` under those same fallback rules.
Hover highlights on buttons and rows MUST preserve V13 contrast without adding fills outside the registered palette.
Nested rounded controls MUST use the concentric inner radius defined in V05.
Discrete action buttons MAY apply `pressScale` while pressed.
High-frequency list rows, disabled controls, and reduced-motion views MUST NOT apply `pressScale`.
Prose, titles, labels, and captions MUST apply their V05 optical tracking tokens.
Monospace code MUST keep zero tracking.
Visible keyboard hints MUST use the shared keycap treatment.
Inline keycap borders inside filled buttons MUST reach at least 3:1 contrast against their button ground.
Overflowing native scroll containers MUST show a thin draggable scrollbar with zero idle frames.
Native approval commands MUST use regular body-size monospace and prefer word and path boundaries when wrapping.
Scrollbars MUST use `line` at rest and `strong` when hovered or dragged.
Interactive controls MUST emit native pointer cursors: pointer hand on buttons and rows, text beam on editors, and column resize on dividers.
The sidebar and inspection drawer MUST expose named, focusable separators with visible focus rings and current widths in dp.
Left and Right MUST move the divider by 8 dp, or 32 dp with Shift. Home and End MUST select minimum and maximum widths.
Keyboard focus MUST reveal tooltips immediately. Escape MUST dismiss the tooltip until focus and hover leave.
A tooltip MUST NOT take Escape from an open dialog.
Divider limits MUST reflect available space. At maximum width, the separator MUST report that limit to assistive technology.
Delayed hover tooltips MUST use a 700 ms one-shot wakeup timer and MUST stop scheduling frames once shown or hidden.
Multiline tooltips MUST use body leading.
Bounded enter and slide animations MUST settle within `motionEnter` (180 ms) with zero idle frames and MUST complete immediately under reduced motion.

The common panel MUST keep title, `Esc`, Close or Cancel and footer reachable while reserving one usable body row with focus clearance.
Only the body MUST scroll when the panel exceeds the available client area.
Panels MUST pin resolved context unless it displaces the reserved row, then place it first in the body with its accessible association.
Panel widths MUST cap standard form and picker dialogs at `statusCompactWidth` (640 dp) with `space8` outer clearance.
Wide review, changes, file, terminal, and management panels MUST retain `modalMaxWidth` (1120 dp).
When docked in the right inspection drawer, the common panel MUST omit the scrim, outer modal margin, and enter-scale animation.
Modal panels MUST scale from `enterScale` over `motionEnter` for eligible pointer entry and settle immediately for keyboard entry or reduced motion.
They MUST show a scrollbar on body overflow.
On dismissal, desktop modal panels, the palette and decision cards MUST release input and semantics immediately.
Only inert, non-sensitive pointer paint MAY reverse from its displayed value for up to 120 ms.
Painting MUST stop immediately for keyboard dismissal, protected content or reduced motion.
Clicking the backdrop scrim outside a clean or read-only modal MAY dismiss it through the unified dismiss callback.
At minimum window dimensions, clearance MUST shrink before required controls become unreachable.
At 320 by 320 dp with 200 percent text, panels MUST keep footer actions visible and reserve a scrollable body for overflowing lists.
The decider status and its action MUST stack when the action would leave less than half the row for status.
Decision cards MUST show a scrollbar when the card exceeds the viewport.
A panel MUST retain its close action while an operation runs.
Closing a panel MUST follow the cancellation contract of that operation.
Dismiss button activation, panel `Escape`, and editor cancellation MUST route through one unified panel dismiss callback.

The component showcase Board geometry in `DESIGN.md` MUST NOT become the desktop shell.
Component colors, typography, and control geometry remain binding.

## V08: State and status band

| Word | Native treatment |
|---|---|
| Working | Point-filled live tag with breathing dot. |
| Done | Dim text. |
| Failed | Bold failed text with no fill. |
| Waiting | Dim text with an explicit waiting reason. |
| Declined | Dim item-status text. |
| Ready | Dim text for a thread awaiting a prompt. |
| Stopped | Dim text for an interrupted turn. |
| Offline | Warning text for a lost daemon connection. |

The lane phase words `Idle`, `Connecting`, `Connected`, and `Reconnecting` MUST use `dim` text.
The `Offline` lane phase word MUST use `warning-text`.
The `Incompatible` and `Failed` lane phase words MUST use `failed-text`.
Lane phase text MUST NOT become a fill.
Unknown item statuses MUST retain their server text.
Endpoint phase MUST remain distinct from thread outcome and from every other endpoint's phase.
Offline MUST NOT erase a recorded Done, Failed, or Stopped outcome.
A thread on an offline endpoint MUST keep its recorded outcome word in its tag, its row, and the window title.
Such a thread MUST show Offline only when it has no recorded outcome.
The header endpoint line and the lane header MUST show the endpoint phase.
The window title MUST use `dalgona · <thread title> · <state>`.

The header status band MUST follow the browser order.
It MUST show model, effort, approval, sandbox, folder, queue, context, and mark.
It MUST NOT add terminal-only cost text to the compact header.
Complete registered status values MUST remain available through a compact details panel.
Token counts MUST NOT appear outside the existing design exception.
The native client MUST NOT add a permanent cost or usage dashboard.
Spend and provider quotas MUST open only on demand through the compact `/usage` sheet.
Model MUST remain visible except at minimum size with enlarged text, where Status MAY carry it.
Queue MUST appear only when follow-ups exist.
Context MUST show a percentage only when the context window is known.
A present temporary estimate of zero MUST remain authoritative until provider usage replaces it.

Above `statusCompactWidth`, the band MUST use three right-aligned rows unless header limits require a toolbar and status line.
The three rows MUST contain model, then effort through queue, then context and mark.
The three-row band MUST show every registered item.
At narrower widths, the band MUST use one row below the title.
The one-row band MUST apply the registered folder, queue, effort, and mark drop thresholds.
The native client MUST compare the workspace column width with `statusCompactWidth`.
The browser compares the viewport width.
Model, context, approval, and sandbox MUST remain reachable.
Sandbox MUST distinguish `read-only`, `workspace-write`, and `off` or fallback states using the registered glyphs in [DESIGN.md](../../../DESIGN.md).
An icon MUST have a textual accessible name containing its current value.

## V09: Motion and formatting

The dot MUST use a 1.8-second cycle with an opacity floor of 0.4.
Active dot redraws MUST be at least 84 ms apart and stop when inactive or settled.
The elapsed counter MUST update once each second while motion is allowed.
Finished rows MUST NOT tick.
Reduced motion MUST stop the dot but keep visible elapsed and retry clocks updating once each second.
An inactive window MUST stop the dot.
An inactive window MUST keep the elapsed update at once each second.
A data update MAY refresh the displayed elapsed value under reduced motion.
Resuming motion MUST show the current elapsed value immediately.
Animations MUST request frames only while their visible content changes.
The 1-row subagent dock MUST coalesce non-urgent updates over 150 ms with a one-shot timer and emit zero idle frames.
The `/agents` 2D pan-zoom topology viewer MUST cache its recorded operations and emit zero idle frames.
Discrete button press feedback MUST animate over `motionQuick` using `easeOutCurve`, MUST settle with zero idle invalidation frames, and MUST stop under reduced motion.

| Duration | Display |
|---|---|
| Less than one second | `<n> ms` |
| Less than one minute | `<s>s` |
| Less than one hour | `<m>m <ss>s` |
| One hour or longer | `<h>h <mm>m` |

Elapsed time MUST start from the server's turn timestamp.
The client MUST leave it empty until that timestamp arrives.
A new turn MUST NOT inherit an earlier turn's timestamp.
A resumed turn MUST use its recorded start.
Rate-limit waiting MUST display `rate limited · retrying in <m>m <ss>s · esc stops`.
The next zero wait notification MUST restore normal duration presentation.

## V10: Selection, scrolling, and content stability

Selections MUST refer to document positions rather than rendered widget instances.
Virtualization MUST preserve selection across rows outside the viewport.
Copy MUST use the text projection and line endings defined by the document contract.
Styling, wrapping, resizing, and incoming output MUST NOT silently change selected content.
The UI MUST visibly separate a new output indicator from the user's reading position.

The transcript MUST follow while its end is within `followDistance`.
A user scroll away MUST suspend following.
Incoming content MUST preserve the selected visible anchor and its offset.
First visits MUST follow the tail and Back MUST restore the prior draft, anchor and focus.
Jump to latest MUST restore following and focus the latest row without a second scroll.
Displaying that action MUST NOT move focus.

## V11: Focus and keyboard ownership

The client MUST retain one focused control per window.
Modal panels MUST contain Tab and Shift+Tab navigation.
A foreground request MUST take title focus when the current input owner releases it.
Ordinary streaming updates MUST NOT move focus.
Closing a panel MUST return focus to its opener when that opener remains usable.
Otherwise focus MUST move to the composer, or transcript when the composer is disabled.
Focus restoration MUST preserve the current scroll position.

Selection and editing keys MUST belong to the focused editor before global commands.
The terminal panel MUST receive terminal input while its terminal viewport owns focus.
Global interrupt keys MUST NOT consume terminal escape sequences.
Only the focused request card MUST interpret its decision shortcuts.
Shortcuts MUST remain visible in [the key list](native-components.md#c23-key-list).

## V12: IME and text entry

The [shared input contract](../../dal/spec/input-text.md) is the authority for GUI, TUI, web, and daemon text semantics.
The native client MUST use its Unicode 18.0.0 default extended-grapheme target and UAX #29 revision 49 rules.
This is the specified conformance target, not a claim about the Unicode version bundled with Gio or an operating system.
Every editable component MUST preserve accepted source text and reject invalid or oversized candidates atomically.
Secret and structured fields MUST validate their declared grammar without rewriting values.

Every text editor MUST support native composition, selection, clipboard, and caret movement.
The platform adapter MUST own preedit and the complete start, update, commit, and cancellation transaction.
An active composition MUST own Enter, Escape, arrows, Tab, and candidate selection keys through the final committing event.
These keys MUST NOT send a prompt, close a panel, choose an approval, or open a command.
Composition commit MUST insert the resulting text once.
Composition cancellation MUST restore the prior committed draft and selection.
Preedit MUST NOT enter requests, persisted drafts, history, or keyword matching.
The platform work in [P05](native-platform.md#p05-finish-text-input-and-ime-integration) MUST supply missing composition ownership or event signals.
Gio editor methods alone MUST NOT count as evidence that this gate passes.
The candidate window MUST track the caret after scrolling, window movement, and DPI changes.

The client MUST preserve grapheme boundaries when deleting or moving through displayed text.
Selection, replacement, undo, and redo MUST preserve the shared editing invariants.
Protocol byte offsets MUST be converted through explicit UTF-8 scalar boundaries and Gio rune offsets.
Keyword ranges MUST NOT be treated as rune or glyph offsets.
Painted keyword ranges MUST follow the semantic-span distinction in [C14](native-components.md#c14-keywords).
Paste MUST follow the shared newline and single-line rules and the attachment rules in [native components](native-components.md#c12-attachment-chips).
Korean, Japanese, and Chinese IME verification MUST cover every declared desktop platform and input-engine pair.

## V13: Accessibility semantics

Every actionable control MUST expose its role, name, state, value, and applicable action through the native accessibility bridge.
Custom drawing MUST NOT substitute for those semantics.
Text alternatives MUST preserve each state that color or an icon also represents.
Text contrast MUST reach 4.5:1 against its ground.
Control edges and focus rings MUST reach 3:1.
Point ink MUST reach 4.5:1 against its fill.

High-contrast settings MUST preserve visible edges, selection cues, and focus rings.
Text scaling MUST preserve every action and label through wrapping or scrolling.
Screen readers MUST receive discrete turn and request announcements.
Each distinct event MUST be announced once, even when consecutive events have identical wording.
They MUST NOT receive every streamed token as an announcement.
The [platform contract](native-platform.md) defines the required operating-system bridges.
The [verification contract](native-verification.md) defines the assistive-technology checks.

## V14: Product marks and assets

The client MUST use [dalgona.svg](../../../assets/brand/dalgona.svg) at 24 logical pixels and above.
It MUST use [dalgona-small.svg](../../../assets/brand/dalgona-small.svg) below that size.
The header band and empty workspace MUST render the mark at 24 logical pixels or larger as a static zero-FPS three-state vector.
The three states MUST be `intact`, `hairline-crack`, and `stamped-clean`.
Each state MUST pair with a plain status word (`Ready`, `High context · 85%+`, `Stuck · 3 fails`, or `Verified`).
Three consecutive failed turns or context usage at 85 percent or above MUST select `hairline-crack`.
An idle thread whose latest turn completed without error below 85 percent context MUST select `stamped-clean`.
All other states MUST select `intact`.
The candy face MUST retain `#DA702C`.
Its rim MUST retain `#9D4310`.
Its registered highlight MUST retain `#FFFCF0` at 45 percent opacity.
The highlight MUST remain the existing flat SVG shape.
Other components MUST NOT copy that treatment.

The mark's accessible description MUST name the caramel candy, crescent moon, and rabbit Gona.
The interface MUST NOT add explanatory rabbit prose.
Decorative repetitions MUST be hidden from accessibility traversal.
The app icon and installer assets MUST derive from the committed mark.

## V15: Rendering and frame ownership

The UI event loop MUST own Gio widget and layout state.
RPC, decoding, filesystem operations, document parsing, and figure compilation MUST execute outside the frame's blocking path.
Completed background work MUST publish bounded messages with identity and generation checks.
The [architecture contract](native-architecture.md) defines those ownership boundaries.
The [protocol contract](native-protocol.md) defines ordering and cancellation.

A frame MUST layout visible content and the bounded overscan required by [native documents](native-documents.md).
It MUST NOT reparse the whole transcript after each token.
Unchanged text shaping and completed document blocks MUST be reused.
Completed figure display lists MUST cache their recorded Gio call operations across unchanged frames.
An idle window MUST stop requesting animation frames.
Native resource failures MUST produce a readable error without replacing content with an empty surface.

## V16: Design acceptance

The implementation MUST satisfy all V01 through V16 requirements before completion.
Every applicable route and visual state MUST pass at 320×320, 900×600 and 1280×800 dp in day and night at 1× and 2× text scale.
Verification MUST cover every theme, compact layout, large text, high contrast, reduced motion, and keyboard path.
It MUST inspect merged endpoint lanes, all seven phase words, and the absence of per-endpoint fills.
It MUST cover the shared Unicode corpus, Korean, Japanese, and Chinese IME transactions, emoji, and mixed-script content.
It MUST cover long paths, large diffs, pending requests, and disconnected states.

Pixel comparisons MUST use registered tokens and known font assets.
They MUST NOT replace behavior or accessibility checks.
Source parity MUST be checked against [the browser contract](web.md) and the component inventory.
Any intentional difference MUST be stated in this specification before implementation changes it.
