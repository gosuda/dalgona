# Design

## Purpose

This file sets one visual system for both interfaces of dalgona: the terminal interface in `internal/dal/tui` and the web interface in `web/`. Both interfaces use the same themes, colours, type, components, motion, words, icons and marks. Read this file before you add or change a colour, a type size, a component, a glyph, a motion, a status item or a mark.

To change the system, follow [How to change this file](#how-to-change-this-file).

## Principles

- A little human warmth: the rabbit mark and plain words make the tool feel friendly. Keep that warmth small.
- Restraint: use few colours, few sizes and few weights. Remove any element that carries no meaning.
- Words carry state: every state has a word. Colour and icons add to the word. They never replace it.
- Nothing moves unless it changes: only the live dot and the elapsed time move.
- One point per view: each view has one solid fill, the point (see The point and the thread hue).

The terminal follows four stability rules:

- A finished row is written once and never redrawn.
- The dock keeps its height unless the user changes it.
- A value that changes with time keeps its place and its width.
- The client never clears the screen.

## Colour

The setting `theme` takes six values.

|Value|Behaviour|
|---|---|
|`auto` (default)|Follows the system. Uses `night` or `day`.|
|`auto-soft`|Follows the system. Uses `soft-night` or `soft-day`.|
|`night`|Fixed.|
|`soft-night`|Fixed.|
|`day`|Fixed.|
|`soft-day`|Fixed.|

The two night themes take their grounds from Radix Colors 3.0.0 slate dark. Every other value comes from Flexoki.

|Role|night|soft-night|day|soft-day|Rule|
|---|---|---|---|---|---|
|`canvas`|#111113|#212225|#FFFCF0|#E6E4D9|Page ground in the browser. The terminal paints no background.|
|`surface`|#18191b|#272a2d|#E6E4D9|#FFFCF0|Raised panel, card, field, status log and diff row ground.|
|`tone`|#212225|#2e3135|#CECDC3|#CECDC3|Fill of a secondary control, a disabled control, a selected row, a command block and an edit tag.|
|`line`|#363a3f|#43484e|#B7B5AC|#B7B5AC|Hairline rules: card and log borders, row dividers, option borders.|
|`strong`|#696e77|#777b84|#6F6E69|#6F6E69|Strong borders: buttons, fields, option marks and underlines.|
|`text`|#CECDC3|#CECDC3|#100F0F|#100F0F|Body text and the focus ring. In the terminal, the default foreground.|
|`dim`|#9F9D96|#9F9D96|#403E3C|#403E3C|Secondary text: notes, captions, descriptions, key hints. The words Done and Waiting, and the item status word Declined.|
|`faint`|#6F6E69|#6F6E69|#6F6E69|#6F6E69|Decoration only: tree rails. Never body text.|
|`accent-text`|#DA702C|#EC8B49|#71320D|#71320D|Links, the keyword mark and selection markers.|
|`failed-text`|#E8705F|#F89A8A|#6C201C|#6C201C|The word Failed and error text. Bold when it marks a failed state or an error. Never a fill.|
|`added-text`|#879A39|#A0AF54|#3D4C07|#3D4C07|Added lines and success text.|
|`warning-text`|#D0A215|#D0A215|#664D01|#664D01|Warnings.|

Only `canvas`, `surface`, `tone` and the point are fills. The text roles `failed-text`, `added-text` and `warning-text` are never fills. Only the thread table and the terminal’s explicit ANSI256 and ANSI16 equivalents may extend these roles.

Use explicit indexed roles on ANSI256 and redundant coloured marks with default text on ANSI16. Nonempty `NO_COLOR` or an ASCII colour profile removes colour but preserves bold and reverse. Never dim information with the faint attribute. Every state keeps its word.

## The point and the thread hue

Each view has at most one solid accent fill, the point. The order is: the primary action of a pending decision; else the live tag; else Send in the browser. The terminal has no Send button, so an idle terminal view has no fill, and the prompt mark carries the thread hue as its text colour. The point takes its colours from the thread hue. The product mark is not the point.

A failed state is the word Failed in bold `failed-text`. It is never a fill.

Each thread has one hue: `fnv1a32(threadID) % 4`. `fnv1a32` is FNV-1a 32-bit over the UTF-8 bytes of the thread id. In Go, use `hash/fnv` `New32a`. In TypeScript, use offset basis 2166136261, prime 16777619, `Math.imul`, and `>>> 0`.

|Index|Hue|Night and soft-night: fill|Night and soft-night: ink|Day and soft-day: fill|Day and soft-day: ink|
|---|---|---|---|---|---|
|0|Violet|#B4A1ED|#100F0F|#563790|#FFFCF0|
|1|Cyan|#3AA99F|#100F0F|#1C6C66|#FFFCF0|
|2|Blue|#66A0C8|#100F0F|#1A4F8C|#FFFCF0|
|3|Magenta|#E47DA8|#100F0F|#87285E|#FFFCF0|

Orange indicates emphasis, never thread identity. Informative ink, including point ink, needs at least 4.5:1 contrast. Interactive edges need 3:1. Truecolour and indexed thread hues need a CIE76 distance of at least 20 from failure red on each reference ground.

In the browser, the hue fills the point and an 8 px dot beside each thread in the list. In the terminal, the hue fills the live tag and colours the prompt mark with the fill colour. The dot and the prompt mark carry no information that the text does not also carry.

## Type for the web

|Use|Face|Stack|
|---|---|---|
|Titles and control labels|Bricolage Grotesque|`"Bricolage Grotesque Variable", "Pretendard Variable", sans-serif`|
|Text, and Hangul through the fallback|Hanken Grotesk, then Pretendard|`"Hanken Grotesk Variable", "Pretendard Variable", sans-serif`|
|Code and terminal text|System monospace|`ui-monospace, SFMono-Regular, Menlo, Consolas, monospace`|
|Nerd Font glyphs|Symbols Nerd Font Mono 3.5.1, subset|CSS family `"Symbols Nerd Subset"`. Used only for the glyphs in Icons.|

Elapsed time and percentages use `font-variant-numeric: tabular-nums`. Line heights are unitless. Optical tracking tokens (`trackingDisplay`, `trackingTitle`, `trackingBody`, `trackingCaption`) use `em` units so letter spacing scales proportionally with font size.

## Scale

Each non-colour token has one value. The browser reads these tokens from `web/src/lib/theme/scale.ts`.

|Token|CSS custom property|Value|Where it is used|
|---|---|---|---|
|`sizeCaption`|`--size-caption`|12px|Labels, notes, key hints, edit tags, diff text, and the sidebar overline|
|`sizeSmall`|`--size-small`|13px|Status tags, verb and target, time, working directory, option descriptions, decision buttons, counts, Open file|
|`sizeBody`|`--size-body`|15px|Body text, reason line, field input, primary decision button|
|`sizeHeading`|`--size-heading`|22px|Question title|
|`sizeTitle`|`--size-title`|26px|Card titles; empty-state heading|
|`sizeDisplay`|`--size-display`|30px|Command text in the approval card|
|`leadingTight`|`--leading-tight`|1|Buttons and status tags|
|`leadingBody`|`--leading-body`|1.5|Body text and field input|
|`leadingCode`|`--leading-code`|1.4|Verb, target and note text|
|`weightText`|`--weight-text`|400|Body text, field input, verb and target|
|`weightStrong`|`--weight-strong`|700|Failed word and error text; selected thread title; destructive button|
|`weightTitle`|`--weight-title`|600|Headings, decision buttons, labels, edit tag, Open file|
|`space1`|`--space-1`|4px|Edit tag padding|
|`space2`|`--space-2`|8px|Decision button grid gap; button padding; skip link padding|
|`space3`|`--space-3`|12px|Control gaps; skip link offset; thread row padding|
|`space4`|`--space-4`|16px|Row padding; button padding; skip link padding|
|`space6`|`--space-6`|24px|Approval card padding.|
|`space8`|`--space-8`|32px|Review body height limit.|
|`radiusTag`|`--radius-tag`|8px|Status tags|
|`radiusControl`|`--radius-control`|10px|Buttons|
|`radiusCard`|`--radius-card`|12px|Cards and the status log|
|`borderWidth`|`--border-width`|1px|Every hairline border in the component rows|
|`controlHeight`|`--control-height`|36px|Minimum height of buttons and selects|
|`controlHeightCoarse`|`--control-height-coarse`|44px|Buttons and selects under `@media (pointer: coarse)`|
|`targetMin`|`--target-min`|24px|Minimum pointer target. The target-size check requires every visible button, link, input, select and summary to be at least 24 by 24 CSS px, the WCAG 2.2 success criterion 2.5.8 minimum.|
|`motionBreath`|`--motion-breath`|1.8s|Period of the breathing dot; reduced-motion reset|
|`motionQuick`|`--motion-quick`|120ms|Button colour and border transitions; reduced-motion reset|
|`ease`|`--ease`|ease-out|Button transition timing|
|`breathFloor`|`--breath-floor`|0.4|Breathing-dot opacity floor|
|`leadingCardTitle`|`--leading-card-title`|32/26|Card title line height; unitless, ratio of the row's px values|
|`leadingCommand`|`--leading-command`|38/30|Command line height; unitless, ratio of the row's px values|
|`leadingDirectory`|`--leading-directory`|20/13|Working directory line height; unitless, ratio of the row's px values|
|`leadingReason`|`--leading-reason`|23/15|Reason line height; unitless, ratio of the row's px values|
|`leadingLabel`|`--leading-label`|16/12|Label line height; unitless, ratio of the row's px values|
|`leadingQuestion`|`--leading-question`|27/22|Question title line height; unitless, ratio of the row's px values|
|`leadingOption`|`--leading-option`|19/14|Option choice line height; unitless, ratio of the row's px values|
|`leadingDescription`|`--leading-description`|17/13|Option description line height; unitless, ratio of the row's px values|
|`trackingDisplay`|`--tracking-display`|-0.022em|Display command text and large card titles|
|`trackingTitle`|`--tracking-title`|-0.015em|Question titles, panel titles, and section headings|
|`trackingBody`|`--tracking-body`|-0.005em|Body prose and field input text|
|`trackingCaption`|`--tracking-caption`|0.01em|Captions, notes, labels, and compact metadata|
|`motionEnter`|`--motion-enter`|180ms|Discrete modal and dialog materialization only; reduced-motion reset. Forbidden on `/` or `@` autocompletes and high-frequency list rows|
|`easeOutCurve`|`--ease-out-curve`|cubic-bezier(0.22, 1, 0.36, 1)|Discrete button press, popover, and entrance transitions|
|`easeInOutCurve`|`--ease-in-out-curve`|cubic-bezier(0.65, 0, 0.35, 1)|On-screen layout and state morph transitions|
|`pressScale`|`--press-scale`|0.97|Active press scale on discrete action buttons only, never high-frequency rows; reduced-motion reset|
|`enterScale`|`--enter-scale`|0.96|Initial `@starting-style` entrance scale for modals and dialogs only; reduced-motion reset|
|`chromeOpacity`|`--chrome-opacity`|0.95|Translucent frosted chrome opacity over `surface`; reduced-transparency, increased-contrast, and forced-colors reset to `1`|
|`chromeBlur`|`--chrome-blur`|16px|Backdrop blur radius for translucent frosted chrome; reduced-transparency, increased-contrast, and forced-colors reset to `0px`|
|`scrimOpacity`|`--scrim-opacity`|0.8|Modal backdrop scrim opacity over `canvas`; reduced-transparency, increased-contrast, and forced-colors reset to `1`|

Every component value MUST use a named token. Component tokens take their values from the component tables below. A token MUST NOT introduce a value absent from those tables. Zero, intrinsic layout keywords, percentages that express available space, and content-derived row counts are structural values, not design tokens.


### Component token bindings

Each named token maps to its kebab-case CSS property and the cited existing table value. Equal values reuse the existing Scale tokens: `borderWidth`, `space1`, `space2`/`radiusTag`, `space3`/`radiusCard`, `space4`, `space6`, `space8`, and weights 400/600/700 use `weightText`/`weightTitle`/`weightStrong`. Discrete action buttons bind `motionQuick`, `easeOutCurve` (retaining `ease` for baseline colour and border transitions), and `pressScale` (`0.97`, excluded on high-frequency rows and disabled controls). Discrete modals and dialogs bind `motionEnter`, `easeOutCurve`, `enterScale`, and `scrimOpacity`, while translucent chrome bars and elevated surfaces bind `chromeOpacity`, `chromeBlur`, and `borderWidth`. Optical tracking binds `trackingDisplay`, `trackingTitle`, `trackingBody`, and `trackingCaption` by typographic scale role.

|Token|CSS property|Existing value or expression|
|---|---|---|
|`sizeLabel`|`--size-label`|Button label, 14px|
|`weightControl`|`--weight-control`|Button label, 650|
|`space5`|`--space-5`|Button inline padding and Card padding, 20px|
|`space7`|`--space-7`|Button row top margin, 28px|
|`focusWidth`|`--focus-width`|Focus ring, 2px|
|`focusOffset`|`--focus-offset`|Focus ring offset, 2px|
|`fieldHeight`|`--field-height`|Field, 60px|
|`radiusField`|`--radius-field`|Field, 14px|
|`fieldActionHeight`|`--field-action-height`|Field point button, 42px|
|`tagHeight`|`--tag-height`|Status tag, 28px|
|`tagMinWidth`|`--tag-min-width`|Status tag, 84px|
|`dotSize`|`--dot-size`|Dot, 6px|
|`commandMinHeight`|`--command-min-height`|Command block, 112px|
|`commandMargin`|`--command-margin`|Command block, 22px|
|`commandPaddingBlock`|`--command-padding-block`|Command block, 18px|
|`directoryMargin`|`--directory-margin`|Working directory, 5px|
|`reasonMargin`|`--reason-margin`|Reason, 18px|
|`decisionHeight`|`--decision-height`|Decision button, 42px|
|`radiusDecision`|`--radius-decision`|Decision button, 7px|
|`decisionPadding`|`--decision-padding`|Decision button, 13px|
|`primaryDecisionHeight`|`--primary-decision-height`|Primary decision button, 48px|
|`quietDecisionGap`|`--quiet-decision-gap`|Quiet decision button, 10px|
|`questionMargin`|`--question-margin`|Question title, 6px|
|`optionHeight`|`--option-height`|Option, 54px|
|`optionPaddingBlock`|`--option-padding-block`|Option, 7px|
|`optionPaddingInline`|`--option-padding-inline`|Option, 11px|
|`optionMarkColumn`|`--option-mark-column`|Option, 20px|
|`optionDescriptionRow`|`--option-description-row`|Option, 17px|
|`optionGap`|`--option-gap`|Option, 9px|
|`optionMarkSize`|`--option-mark-size`|Option mark, 16px|
|`selectionBarWidth`|`--selection-bar-width`|Selected option, 2px|
|`otherGap`|`--other-gap`|Other row, 14px|
|`questionActionWidth`|`--question-action-width`|Question buttons, 92px|
|`questionActionHeight`|`--question-action-height`|Question buttons, 38px|
|`metaHeight`|`--meta-height`|Meta row, 26px|
|`radiusEdit`|`--radius-edit`|Edit tag, 4px|
|`diffLineHeight`|`--diff-line-height`|Diff line, 24px|
|`diffNumberWidth`|`--diff-number-width`|Diff line, 29px|
|`diffSignWidth`|`--diff-sign-width`|Diff line, 17px|
|`diffPadding`|`--diff-padding`|Diff line, 5px|
|`radiusDiffLine`|`--radius-diff-line`|Diff line, 3px|
|`elapsedWidth`|`--elapsed-width`|Duration field, 7ch|
|`targetNoteWidth`|`--target-note-width`|Target, 112px|
|`threadDotSize`|`--thread-dot-size`|Thread hue dot, 8px|
|`leadingCardTitle`|`--leading-card-title`|Card title line height, 32/26|
|`leadingCommand`|`--leading-command`|Command line height, 38/30|
|`leadingDirectory`|`--leading-directory`|Working directory line height, 20/13|
|`leadingReason`|`--leading-reason`|Reason line height, 23/15|
|`leadingLabel`|`--leading-label`|Label line height, 16/12|
|`leadingQuestion`|`--leading-question`|Question title line height, 27/22|
|`leadingOption`|`--leading-option`|Option choice line height, 19/14|
|`leadingDescription`|`--leading-description`|Option description line height, 17/13|

## Components

Each table gives the part, its geometry, its type and its colour role. Browser sizes are CSS pixels. Terminal sizes are cells and rows. Each value appears once in its table.

No gradients, transition: all, system-ui font stacks or unregistered component literals are permitted.

### Browser controls

|Part|Geometry|Type|Colour|
|---|---|---|---|
|Button|Minimum height 36 px. Padding 0 20 px. Radius 10 px. Border 1 px. Inline flex, centred, no wrap.|Bricolage Grotesque, weight 650, 14 px, line height 1|Set by variant|
|Point button|Border 1 px.|As button|Fill and border: point. Label: point ink|
|Secondary button|Border 1 px.|As button|Fill `tone`. Border `strong`. Label `text`|
|Quiet button|No fill. No border. Padding 0 12 px.|As button|Label `dim`|
|Destructive button|No fill. Border 1 px.|Bricolage Grotesque, weight 650, 14 px, line height 1|Border and label `failed-text`. The label keeps the weight of every button label.|
|Disabled button|Cursor not-allowed.|As button|Fill `tone`. Border `line`. Label `dim`|
|Focus ring|Outline 2 px solid, offset 2 px. Drawn on every focusable control.|n/a|`text`|
|Field|Height 60 px. Padding 8 px 8 px 8 px 20 px. Gap 12 px. Radius 14 px. Border 1 px.|n/a|Fill `surface`. Border `strong`|
|Field input|Width 100%. Height 100%. Padding 0. Border 0. Background transparent. Focus ring drawn.|Hanken Grotesk, weight 400, 15 px, line height 1.5|`text`|
|Field point button|Height 42 px. Radius 8 px. Flex none.|As button|Point|
|Composer|Grid: `minmax(0,1fr)` and `auto`. Gap 12 px. Centred vertically. Top margin auto.|n/a|n/a|
|Button row|Gap 12 px. Top margin 28 px.|n/a|n/a|
|Status log|Four rows, 44 px each. Columns 92 px, 44 px, `minmax(0,1fr)` and 64 px. Gap 12 px. Row padding 0 16 px. Radius 12 px. Border 1 px. Overflow hidden. Rows divided by 1 px.|n/a|Fill `surface`. Border and dividers `line`|
|Status tag|Height 28 px. Minimum width 84 px. Padding 0 8 px. Gap 8 px. Radius 8 px. Start aligned, no wrap.|Bricolage Grotesque, weight 650, 13 px, line height 1|`dim` (Done, Waiting, and the item status Declined)|
|Live tag (Working)|As status tag, with a point fill.|As status tag|Fill point. Label point ink|
|Dot|6 px circle. Background `currentColor`.|n/a|Takes the label colour|
|Thread hue dot|8 px circle.|n/a|Takes the point colour|
|Failed tag|No fill. No border. The word only.|Bricolage Grotesque, weight 700, 13 px, line height 1|`failed-text`, bold|
|Verb|No wrap.|Monospace, weight 400, 13 px, line height 1.4|`text`|
|Target|Grid: `minmax(0,1fr)` and 112 px. Gap 12 px. Minimum width 0.|Monospace, weight 400, 13 px, line height 1.4|`text`|
|Note|Right aligned. No wrap.|12 px, line height 1.4|`dim`. Exit note `failed-text`, bold|
|Time|Right aligned. No wrap. Tabular numbers.|13 px|`text`|
|Duration field|Minimum width 7ch. Right aligned. Tabular numbers.|13 px|`text`|

### Browser cards

|Part|Geometry|Type|Colour|
|---|---|---|---|
|Board|Two columns of 460 px. Column gap 24 px. Row gap 20 px. Rows 420 px and 248 px. The approval card spans both rows.|n/a|n/a|
|Card|Padding 20 px. Radius 12 px. Border 1 px. Flex column.|n/a|Fill `surface`. Border `line`|
|Approval card|Padding 24 px.|n/a|As card|
|Card title|Margin 0.|Bricolage Grotesque, weight 600, 26 px, line height 32/26|`text`|
|Command block|Top margin 22 px. Minimum height 112 px. Compact native commands MUST use measured content height instead of the Board minimum. Padding 18 px 20 px. Left border 4 px. Flex column, centred vertically.|n/a|Fill `tone`. Left border `text`|
|Command|No wrap on the board. Native approval commands MUST wrap.|Monospace, weight 600, 30 px, line height 38/30. Native approval commands MUST use `sizeBody`, `weightText`, and `leadingCode`.|`text`|
|Working directory|Top margin 5 px.|Monospace, 13 px, line height 20/13|`dim`|
|Reason|Top margin 18 px.|Hanken Grotesk, 15 px, line height 23/15|`text`|
|Decision buttons|Grid of two columns. Gap 8 px. Top margin auto.|n/a|n/a|
|Decision button|Minimum height 42 px. Border 1 px. Radius 7 px. Padding 0 13 px. Space between.|Bricolage Grotesque, weight 600, 13 px|No fill. Border `strong`. Label `text`|
|Primary decision button|Full width. Minimum height 48 px.|Bricolage Grotesque, weight 600, 15 px|Fill and border point. Label point ink|
|Quiet decision button|Full width. Minimum height 36 px. No border. Centred. Gap 10 px. Underlined, underline offset 4 px.|Bricolage Grotesque, weight 600, 13 px|Label `dim`|
|Shortcut key|n/a|Monospace, 12 px|Inherits the label|
|Label|n/a|Hanken Grotesk, weight 600, 12 px, line height 16/12|`dim`|
|Question title|Top margin 6 px. Bottom margin 12 px.|Bricolage Grotesque, weight 600, 22 px, line height 27/22|`text`|
|Option|Height 54 px. Border 1 px. Radius 8 px. Padding 7 px 11 px. Columns 20 px and `minmax(0,1fr)`. Rows 20 px and 17 px. Column gap 9 px.|n/a|Border `line` on the Board and `strong` for interactive native options.|
|Option mark|16 px circle. Border 1 px. Top margin 5 px. Spans two rows. Centred.|n/a|Border `strong`|
|Selected option|Fill `tone`. Leading bar 2 px wide. Radio dot 8 px inside the mark.|n/a|Fill `tone`. Bar and dot `text`|
|Option choice|n/a|Hanken Grotesk, weight 600, 14 px, line height 19/14|`text`|
|Option description|n/a|Hanken Grotesk, 13 px, line height 17/13|`dim`|
|Other row|Height 42 px. Top margin 8 px. Border 1 px. Radius 8 px. Padding 0 11 px. Gap 14 px.|Hanken Grotesk, weight 600, 14 px|Border `line`. Label `text`|
|Other input|Flex 1. Minimum width 0. Border 0 except a 1 px bottom border. Padding 5 px 0. Focus ring drawn.|Hanken Grotesk, 13 px|`text`. Underline `strong`|
|Question buttons|Top margin auto. Gap 9 px. End aligned. Minimum width 92 px. Minimum height 38 px.|Primary button: 14 px|As decision buttons|
|Meta row|Height 26 px. Gap 9 px. Centred.|n/a|n/a|
|Edit tag|Padding 4 px 7 px. Radius 4 px.|Bricolage Grotesque, weight 600, 12 px|Fill `tone`|
|File path|Flex 1.|Monospace, 12 px|`text`|
|Count|n/a|Monospace, weight 600, 13 px|Added count `added-text`, bold. Removed count `failed-text`, normal weight|
|Diff block|Top margin 12 px.|n/a|n/a|
|Diff line|Height 24 px. Columns: old line number, new line number, sign, and `minmax(0,1fr)`. Each number column is 29 px, or wider to fit the largest line number of the file. The sign column is 17 px. A diff without line numbers has no number columns. Padding 0 5 px. Radius 3 px. Centred.|n/a|Ground `surface`|
|Line number|n/a|Monospace, 12 px|`dim`|
|Sign|n/a|Monospace, 12 px, normal style|Takes the line colour|
|Code|Whitespace kept.|Monospace, 12 px|Takes the line colour|
|Added line|n/a|n/a|`added-text` on `surface`|
|Removed line|n/a|Normal weight|`failed-text` on `surface`|
|Open file button|Top margin auto. Aligned to the start. No fill. Bottom border 1 px. Padding 3 px 0.|Bricolage Grotesque, weight 600, 13 px|Label `text`. Underline `strong`|

### Terminal rows

|Part|Geometry|Type|Colour|
|---|---|---|---|
|Line|Height 1 row. No wrap.|System monospace, regular|`text`|
|Prompt line|Columns: the prompt mark, then the text in the free column.|Bold|`text`|
|Prompt mark|The character `›` (U+203A, East Asian Width `N`).|Bold|Point colour of the thread hue|
|Answer line|Columns: a gutter, then the text in the free column.|System monospace|`text`|
|Spacer|Blank rows between blocks.|n/a|n/a|
|Row gutter|Two cells at the start of every transcript row. Only a row mark, such as `$`, uses them.|n/a|n/a|
|Code block|Each row after the row gutter, as typed. The fence rows stay. One blank row follows the closing fence.|Monospace|Fence delimiters and info language `dim`. Code `text`. No background|
|Tool row|Height 1 row. Columns: a mark or two blank cells, a state-word field of at least 8 cells ending with a space, verb, target in the free column, meta, time.|Mark and verb bold|Status word `dim`. Mark and verb `text`. Target `text`. Meta `dim`, tabular numbers (failed non-zero exit bold `failed-text`; file counts bold `added-text` and normal `failed-text`). Output body and `… N earlier lines · ctrl+o` summary `dim`. Time `dim`, right aligned, tabular numbers|
|Failed word|In the state-word field.|Bold|`failed-text`. No fill|
|Live tag|Width 10 cells: the dot, one space, and the state word in 8 cells. Height 1 row.|Bold|Point fill while a turn runs and no decision is open. Dot and label point ink. No fill in every other state|
|Live dot|The first cell of the live tag. Only Working alternates every 500 ms, between U+25AA and U+25AB or ASCII `*` and `o`. Reduced motion keeps the mark solid.|n/a|Point ink|
|Diff line|Columns: the old line number, the new line number, the sign, then the code in the free column. Each number column is as wide as the largest line number of the file, with one space after it. A diff without line numbers has no number columns.|Monospace; hunk header bold|Hunk header `dim`. Line numbers and no-newline notes `dim`. Context `dim`. Added `added-text`. Removed `failed-text`, normal weight|
|Hint line|Shown in the live row when no turn runs.|n/a|`dim`|
|Dock|The last rows of the screen, from the top: a horizontal hairline (`─`) when height allows, the composer, the open panel when there is one, the live row, and the status band. The hairline drops before the status band and live row on short viewports. The dock changes height only on a key press, a paste, or the open or close of a panel.|n/a|Hairline `faint` (`dim` without colour). No background|
|Composer|One row per line of input. The composer grows only as the user adds lines, up to a fixed limit, and scrolls inside itself beyond it. Columns: the prompt mark, then the text in the free column. The terminal's cursor marks the insertion point, and the client draws no cursor glyph.|n/a|Prompt mark point colour. Text `text`|
|Live row|One row, below the open panel and above the status band. Fields from the left: the live tag in 10 cells (the dot, one space, the state word in 8 cells), an optional 20-cell diagnostic after one space, the elapsed time in 7 cells, the progress fields, then free text. Nothing is right-anchored. A message (a key hint, the retry countdown, a notice, or a wait for an approval or an answer) covers the progress fields until the free text has 22 cells, and a key hint also covers the tag and the elapsed time below 40 columns. One space separates the free text from the field before it when the text still fits.|As tool row|As tool row|
|Status band|One row of fixed fields. The left group holds `machine`, `model`, the icons and the optional subagent summary. Only worker counts may use state words here. The right group holds `cost`, `context` and `mark`.|n/a|`dim`|

### Terminal panels

|Part|Geometry|Type|Colour|
|---|---|---|---|
|Open panel|At most one, below the composer and above the live row. Responsive width capped at 78 cells, shrinking to viewport width minus 1 on narrower terminals. Its height is fixed for its kind, in rows, and never changes while it is open. When the window is short, it has fewer rows and scrolls inside itself.|n/a|n/a|
|Caption|One row, above the body.|System monospace, regular|`dim`|
|Body|Responsive width up to 76 cells after the rail, shrinking with the viewport. Each row starts after the rail and a marker slot of 2 cells. Height is the open panel's fixed height. Content longer than that scrolls inside the panel.|System monospace, regular|`text`|
|Rail|`╭─ ` on the first row, `│` on body rows, `╰─ ` before the key row (rounded corners `╭` U+256D and `╰` U+2570, measured dynamically under `RUNEWIDTH_EASTASIAN=1`).|Monospace|`faint`|
|Selected row|Leading `┃` in `text`. No fill, because the terminal paints no background. Bold.|Bold|`text`|
|Selection marker|`●` in the marker slot of the selected row. Other rows keep the slot blank, so labels align in one column.|Bold|`accent-text`|
|Recommended label|n/a|Bold|`accent-text`|
|Title line|Question or heading, in sentence case. Scrollable panels right-align a `i/n` position counter on the same row when space permits.|Title bold; counter regular|Title `text`; counter `dim`|
|Detail line|n/a|Regular|`dim`|
|Detail column|The details of a list sit in one column, 2 cells after the widest label.|Regular|`dim`|
|Key row|Key hints. Each hint is the key, then the action. ` · ` joins the hints. Keys use the names of the Keys list, such as `Enter`, `Esc`, `Ctrl+O` and `↑/↓`. During the 500 ms approval guard, show `Please wait` without decision keys or fill. Give `y accept` the point fill only when acceptance is available.|Regular|`dim`|

## Motion and words

The live tag and the Working rows each carry one breathing dot. The elapsed time on a Working row ticks once a second. The dot and the tick use these values.

|Property|Browser|Terminal|
|---|---|---|
|Dot size|6 px|One cell|
|Animation|`breathe`, 1.8 s, ease-in-out, infinite|Working alternates U+25AA and U+25AB (ASCII `*` and `o`) every 500 ms|
|Opacity at 50 %|0.4|n/a|
|Colour|`currentColor`|`currentColor`|
|Stopped by|`prefers-reduced-motion: reduce`|`reduce_motion=true`, nonempty `DAL_NO_MOTION` or nonempty `NO_MOTION`, dot only|

In the browser, reduced motion stops the dot and the elapsed time. In the terminal, reduced motion freezes only the Working mark. Elapsed time still updates once per second. The elapsed time keeps its tabular figures so that digits do not change width.

Idle ambient motion remains limited to the breathing dot and the elapsed counter. Discrete tactile and entrance transitions obey three preconditions:

- Discrete action buttons transition on active pointer press with `motionQuick` (`120 ms`), `easeOutCurve` (`cubic-bezier(0.22, 1, 0.36, 1)`), and `pressScale` (`0.97`), while baseline colour and border transitions keep `ease` (`ease-out`). High-frequency list rows (thread rows, thread choices) and disabled controls MUST NOT scale on press.
- Modal and dialog overlays materialize over `motionEnter` (`180 ms`) with `easeOutCurve` from `@starting-style` `enterScale` (`0.96`). On-screen state morphs use `easeInOutCurve` (`cubic-bezier(0.65, 0, 0.35, 1)`). Entrance transitions are strictly forbidden on `/` or `@` autocompletes, keyboard-initiated actions, and high-frequency list rows.
- Under `@media (prefers-reduced-motion: reduce)`, `--motion-breath`, `--motion-quick`, and `--motion-enter` reset to `0s`, and `--press-scale` and `--enter-scale` reset to `1`.

A duration has one form. Under one second in a finished row: `<n> ms`. Under one minute: `<s>s`. Under one hour: `<m>m <ss>s`. From one hour: `<h>h <mm>m`. A ticking duration sits in a field of 7 cells, right-aligned. Token counts are not shown. There are two exceptions. The refusal text of a rate-limit wait reads `rate limited for <s> s, over the <limit> s wait limit`. The retry countdown of a rate-limit wait always shows minutes and seconds, also under one minute: `rate limited · retrying in <m>m <ss>s · esc stops`.

The state words are written in sentence case. The terminal's state-word field MUST be at least 8 cells wide. It MUST fit the word and a trailing space. Both clients use the same words.

Use Threads for navigation, New thread for creation, and Log in, Logged in and Log out for authentication.
Native state marks `: Ready`, `▪ Working`, `? Waiting`, `+ Done`, `x Failed`, `- Declined`, `/ Stopped`, `~ Timed out` and `! Offline` MUST accompany their words and remain silent to assistive technology.

|Word|Colour and form|
|---|---|
|Working|Live tag: point fill, point ink label, breathing dot.|
|Done|`dim`.|
|Failed|Bold `failed-text`. No fill.|
|Waiting|`dim`. Shown with a note such as needs approval.|
|Declined|`dim`. An item status, not a state.|
|Ready|`dim`. The thread waits for a prompt.|
|Stopped|`dim`. Shown for an interrupted turn.|
|Timed out|`dim`. A request or item expired without a reply.|
|Offline|`warning-text`. Shown when the connection to the daemon is lost.|

The terminal reserves the live row at idle. Its state word starts at cell two, after the mark slot. A diagnostic replaces the idle word or follows the activity tag at cell eleven. High context · 85%+ takes priority over `Stuck · <n> fails`, then Verified. Warnings use `warning-text` and Verified uses `dim`. Diagnostics take precedence over hints and activity when space runs out. If the row drops, the diagnostic prefixes the composer, shortened to leave editing space.

## Status band

The status band shows these items, in this order.

|Order|Id|Shows|Hideable|
|---|---|---|---|
|1|`machine`|Terminal `dalgona` only: the machine label and the connection phase, as `<label> [<phase>]`. Shown only when a machine is set.|No|
|2|`model`|The model name as text|No|
|3|`effort`|One icon|Yes|
|4|`approval`|One icon|Yes|
|5|`sandbox`|One icon|Yes|
|6|`folder`|Browser: one icon, with the folder name as its `title` and `aria-label`. Terminal: the glyph and the folder name, cut to 16 cells.|Yes|
|7|`queue`|One icon and the count. Shown only when a follow-up is queued.|Yes|
|8|`agents`|Terminal only: Working, Waiting and Failed counts when all fit at 80 columns or more. Otherwise show the compact summary. Hide when all are zero.|No|
|9|`cost`|Browser: not shown. Terminal: the thread cost in US dollars, with no glyph. Shown only when the server reports a cost.|Yes|
|10|`context`|A moon gauge and the percent of the context window in use|Yes|
|11|`mark`|Browser: the small product mark. Terminal: the product name.|Yes|

The setting `status_hide` lists item ids to hide. Its default is empty. Its wire name is `statusHide`. Setting `model` fails with `status_hide: model cannot be hidden`.

In the terminal, label the approval, sandbox, queue and context values when room permits. Shed the labels before removing a field. When space runs out, drop whole items in order: `folder`, `queue`, `agents`, `cost`, `effort`, then `mark`. Skip absent items. Keep `model`, `context`, `approval` and `sandbox` unless only `machine` fits. If they still do not fit, `model` is cut from the right with `…` in the browser and with `...` in the terminal. The `machine` item outranks all of them: if the row still does not fit after that cut, the terminal shows `machine` alone, cut to the row.

Terminal layout: one row of fixed fields. `machine`, `model`, the icons and `agents` sit in the left group. `cost`, `context` and `mark` sit in the right group. Items are separated by spacing, not by a glyph. The configuration text, the moon gauge and the percent use `dim`. Free text in the band (the model name and the folder name) is cut to a fixed number of cells, so the right group keeps its place.

Browser layout: the thread header has the title at the left. A right-aligned margin column holds three rows: `model`; then `effort approval sandbox folder queue`; then `context mark`. Below 640 px, the margin column becomes one row under the title. The browser drops `folder`, `queue`, `effort`, then `mark`. Every icon has an `aria-label` that states its value in words.

## Icons

The setting `icons` takes `auto` (default), `unicode`, `nerd` or `ascii`, independently of colour. The browser always draws Nerd glyphs from its own subset font, `symbols-nerd-subset.woff2`. The subset comes from Symbols Nerd Font Mono 3.5.1. Its licences are MIT for the font, Apache-2.0 for Material Design Icons and SIL OFL 1.1 for Weather Icons. The browser ignores the `icons` setting.

The terminal uses ASCII chrome for explicit `ascii`, a `linux` or `dumb` terminal, or a non-UTF-8 locale. This takes precedence over probing. Otherwise `auto` starts with `unicode`. In eligible auto mode, when `KITTY_WINDOW_ID` is set, the client sends the capability request `kitty-query-font_family` once at start. When a reply names `kitty-query-font_family`, the client reads the value after `kitty-query-font_family=`. When the value matches `(?i)nerd ?font` or `NF[MP]?(-|$)`, the client switches to `nerd`. A reply that does not name `kitty-query-font_family` leaves the glyphs unchanged. With no reply, `unicode` stays. The client sends no other probe and sets no timeout.

|Item|Value|Nerd glyph|Code point|Unicode glyph|Code point|
|---|---|---|---|---|---|
|Effort|low|`md-gauge_empty`|U+F0873|⣀|U+28C0|
|Effort|medium|`md-gauge_low`|U+F0875|⣤|U+28E4|
|Effort|high|`md-gauge`|U+F029A|⣶|U+28F6|
|Effort|max|`md-gauge_full`|U+F0874|⣿|U+28FF|
|Approval|ask|`md-hand_back_right`|U+F0E47|?|U+003F|
|Approval|auto|`md-robot_outline`|U+F167A|✓|U+2713|
|Approval|yolo|`md-fire`|U+F0238|!|U+0021|
|Sandbox|read-only|`md-lock_outline`|U+F0341|⊠|U+22A0|
|Sandbox|workspace-write|`md-package_variant_closed`|U+F03D7|⊡|U+22A1|
|Sandbox|off|`md-alert_outline`|U+F002A|⊘|U+2298|
|Folder|any|`md-folder_outline`|U+F0256|▸|U+25B8|
|Queue|count above 0|`md-timer_sand`, then the count|U+F051F|`+`, then the count|U+002B|
|Context|fraction f|Moon gauge: 15 glyphs U+E38D to U+E39B, index round(f × 14). The percent follows.|U+E38D to U+E39B|The percent alone, with no glyph|n/a|

Map the ordered effort levels onto the four effort glyphs by rank: `round(rank × 3 / (levels − 1))`. The effort item shows only when the model has two or more levels.

Every Unicode glyph that the terminal puts in a fixed field or in the status band has East Asian Width `N`, `Na` or `H`, so a fixed field has the same cells in every terminal setting. A test checks each Unicode glyph token with `golang.org/x/text/width`. Nerd Font glyphs are private-use characters and are exempt: each counts one cell, and one space follows it. The prompt mark `›` (U+203A) has East Asian Width `N`. Text that is cut in the terminal ends with `...`, and a cut free text of fewer than 3 cells shows one `.` for each cell. The terminal measures all text with the method of its renderer, shows every character as typed, and replaces none.

The terminal key list (`?`) shows one legend line for each shown item, so that every icon has a text meaning.

## Product marks

The mark is a crescent moon with a small smiling rabbit. The rabbit rests its chin on the inner curve of the moon. The rabbit is named 고나 (Gona). 달 (moon) + 고나 = 달고나 (dalgona), the caramel candy. `dalgona` is a caramel candy with the crescent and the rabbit pressed in as a line. Its highlight is one flat shape of the mark, not a gradient and not an effect that a component may copy. `dal` is the crescent and the rabbit alone, in one colour.

|File|Use|
|---|---|
|`assets/brand/dalgona.svg`|`dalgona` at 24 px and above. App icon and start screen.|
|`assets/brand/dalgona-small.svg`|`dalgona` below 24 px. Favicon and status band.|
|`assets/brand/dal.svg`|`dal` at 24 px and above.|
|`assets/brand/dal-small.svg`|`dal` below 24 px.|

The candy uses fixed brand colours in every theme. Face #DA702C. Rim #9D4310. Highlight #FFFCF0 at 45 % opacity. The `dal` SVG files use `currentColor`. `dalgona` always shows the candy mark. `dal` always shows its one-colour mark. `dal` has no browser surface, so it has no favicon. The terminal shows the `dal` mark tinted to `accent-text`.

The SVG files hold the geometry. The construction values are:

|Element|Value|
|---|---|
|Canvas|viewBox 0 0 120 120|
|Candy face|Circle, centre (60, 59), radius 50|
|Candy rim|Circle, centre (60, 66), radius 50|
|Crescent|Centre (60, 59). Radius R = 33. Angle −40°. Line width 4.0. Inner offset 0.576. Inner radius 0.803.|
|Rabbit head|Radius 0.21 × R. Eyes are dots.|
|Ears, full|x 0.58, y −1.48, rx 0.24, ry 0.96, rotation 7°. Position and radii in head-radius units.|
|Ears, small|x 0.62, y −1.44, rx 0.30, ry 0.96, rotation 10°. Position and radii in head-radius units.|

Below 24 px, use the small files. They carry the small cut.

The name 고나 appears only in this file and in image alternative text. The interface shows no text about the rabbit.

|Mark|Alternative text|
|---|---|
|`dalgona`|a caramel candy stamped with a crescent moon and the rabbit Gona|

## Accessibility

|Topic|Rule|
|---|---|
|Text contrast|Text meets 4.5:1 against its ground, using the role table in Colour, including over translucent chrome (`chromeOpacity` `0.95` on `surface`) across `night`, `soft-night`, `day`, and `soft-day`. The terminal paints no background, so there the ratio holds for the grounds of the table: the client picks the night or the day palette from the background colour that the terminal reports.|
|Interface contrast|Interface parts, such as `strong` control edges and the focus ring, meet 3:1 against their ground, including over translucent chrome.|
|Diff rows|In `night`, added and removed text on `surface` meets 4.5:1. Diff rows use `added-text` and `failed-text` on `surface`.|
|State|No state is shown by colour alone. Every state keeps its word, and every icon has a text meaning.|
|Focus|Every focusable control draws a 2 px solid `text` ring with a 2 px offset. No rule sets `outline: 0` without drawing this ring.|
|Reflow|The browser reflows at 320 px width without two-dimensional scrolling.|
|Live regions|A live region exists in the page before its text changes.|
|Reduced motion|In the browser, with `@media (prefers-reduced-motion: reduce)`, the breathing dot and the elapsed-time tick stop, `--motion-breath`, `--motion-quick`, and `--motion-enter` reset to `0s`, and `--press-scale` and `--enter-scale` reset to `1`. In the terminal, reduced motion stops only the Working mark.|
|Reduced transparency|In the browser, under `@media (prefers-reduced-transparency: reduce)`, translucent chrome and scrims fall back to opaque surfaces (`--chrome-opacity: 1`, `--chrome-blur: 0px`, `--scrim-opacity: 1`).|
|Increased contrast|Under `@media (prefers-contrast: more)` in the browser and `WithHighContrast()` in the native client, `line` and `strong` promote to `text` and translucent chrome falls back to opaque (`--chrome-opacity: 1`, `--chrome-blur: 0px`, `--scrim-opacity: 1`), preserving 4.5:1 body text and 3:1 interactive boundaries across all four concrete themes.|
|Forced colours|Under `@media (forced-colors: active)`, controls, state tags, and active thread rows keep visible borders in system colour keywords (`ButtonText`, `CanvasText`, `Highlight`), focus rings remain visible, and translucent chrome falls back to opaque (`--chrome-opacity: 1`, `--chrome-blur: 0px`, `--scrim-opacity: 1`).|
|Minimum size|Controls have a minimum height of 36 px.|
|Terminal colour|Under `NO_COLOR` or with fewer colours, every state keeps its word (see Colour).|

## How to change this file

1. Get the owner's approval before you change a value, a component, a glyph, a motion, a status item or a mark.
2. Change `internal/dal/tui` and `web/` in the same commit, so that the two interfaces stay the same.
3. Record each rejected option, with its reason, in `docs/dal/decisions/`.
4. Check the accessibility gates in the section Accessibility before you commit.
