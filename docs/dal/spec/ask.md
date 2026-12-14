# Ask tool

## Tool

Every model receives one serial, read-class `ask` tool in top-level `dal` and `dalgona` threads.
Child and advisor tool lists exclude `ask`.
A child calling it receives `Tool ask not found`.
The description MUST explain safe recommendations, the five-minute timeout and the difference between answers and defaults.
It MUST include choice and boolean examples and prohibit permission requests.

## Arguments

Only `questions`, an ordered array of one to four objects, is allowed at the root.
All objects reject unknown and duplicate members.
Null is invalid throughout.
Limit encoded model arguments and structured reply results to 1 MiB each.
An unknown member fails with `ask: unknown field "<name>"`.
Other schema errors name the violated constraint.
Question and option positions in validation errors start at one.

Count decoded Unicode scalars before display projection.
Reject rather than truncate overlong values.
Each question has these fields:

| Field | Contract |
|---|---|
| `header` | Required, 1 to 30 characters. Prefer 12 or fewer. |
| `question` | Required, 1 to 500 characters. Text must be unique within the batch under Unicode simple case folding. |
| `context` | Optional plain text preceding controls, at most 2000 characters and 40 lines. |
| `options` | Optional array of two to six choices. |
| `multi_select` | Optional boolean, false by default. True requires ordinary choices. |
| `input` | Optional `text`, `textarea`, `number`, `range`, `date`, `email`, `url` or `boolean`. |
| `placeholder` | Optional editor hint of at most 80 characters. |
| `value` | Optional editor recommendation of at most 2000 characters. |
| `min`, `max` | Optional inclusive finite numeric bounds for number and range only. |

Each option requires `label` of 1 to 80 characters and `description` of 1 to 300 characters.
Optional `preview` follows the context limits.
Count lines as one plus the number of LF characters in nonempty text.
Optional `recommended` is boolean and defaults to false.
Labels within one question MUST differ under Unicode simple case folding and cannot equal `Other` under that comparison.
Required text MUST remain nonblank after ignoring complete escapes, Unicode whitespace, controls and default-ignorable code points.
The host MUST reject masked labels that collide and masked defaults that fail validation.

### Choices and editors

Without `input`, options mean ordinary choice and no options mean text.
Each ordinary choice gets one automatic Other editor.
Other replaces a single pick or accompanies multiple picks.
Clearing Other removes it without restoring defaults.
Only options marked `recommended: true` supply choice defaults.
Option order MUST NOT imply a recommendation.
Only multiple choice allows several marks.

A boolean question requires exactly two options, true then false.
All questions in that batch MUST be boolean.
Boolean questions forbid Other and multiple selection.
Only an explicit `recommended: true` mark supplies a boolean default. The host MUST NOT assume Yes.
Choices forbid `value` and `placeholder`.
All other inputs forbid options.
A nonempty `value` supplies the editor default.

A range requires both bounds with `min < max`.
Numbers permit either bound and require `min <= max` when both exist.
Numeric values use finite JSON number syntax and preserve their spelling.
Dates MUST parse as calendar dates in `YYYY-MM-DD` form.
Email and URL are keyboard hints only.
The host applies these checks to defaults and submitted text.
Empty strings mean absent and whitespace remains data.

## Text validation and display

Every text field MUST follow [Input text](input-text.md).
Malformed UTF-8 and unpaired JSON surrogate escapes MUST fail validation instead of becoming U+FFFD.
Literal U+FFFD is valid content and MUST NOT be mistaken for a decoding failure.
NUL MUST fail validation in question arguments and answers before the host offers or accepts them.

The cleaning rules below apply only to derived displays of model-authored questions.
They MUST NOT rewrite submitted user answers or an offered option's wire value.
The host MUST retain each exact offered option label for comparison and submission.
Model-authored question fields remain display content under the shared field matrix.
Painting a question on one line MUST NOT apply the single-line user-input rejection rule to its source.
Its source MAY contain line breaks that the display projection represents as spaces.

A terminal escape sequence MUST NOT execute in a display.
A terminal projection MAY remove complete sequences recognized by the profile below, including their parameters.
Sequence recognition MUST preserve UTF-8 scalar boundaries and recognize ASCII control syntax before consuming a span.
An incomplete or invalid escape prefix MUST display its ESC as a visible code-point escape without consuming following ordinary scalars.
The projection MUST then process those scalars under their usual display rules.
A non-ASCII scalar after ESC is not an ASCII escape final byte and MUST remain intact.
UTF-8 continuation bytes MUST NOT be interpreted as standalone C1 controls.
Required-field eligibility and display projection MUST use the same complete-sequence recognition rule.
Other control and bidirectional formatting characters MUST use the safe display policy in [Input text](input-text.md).

In a single-line question projection, a newline MUST become one space, and a tab MUST become one space.

In a preview projection, a newline MUST stay, and a tab MUST become four spaces.

A single-line projection MAY omit leading and trailing spaces.
A preview projection MAY omit leading blank lines and trailing spaces.
Those display choices MUST NOT modify the accepted source text.
An accepted required field MUST remain visible after projection, using source-preserving fallback when its font lacks a glyph.

Two distinct offered labels MUST remain distinguishable after projection.
When a projection hides their difference, the display MUST expose the differing code points with visible escapes.
Structured clients MUST submit the option ID. Basic clients MUST submit the exact offered label.
Neither may submit the display projection.

### Escape recognition profile

Question eligibility and display MUST share the following recognition profile.
It selects seven-bit forms for safe question display. It is not the raw PTY parser or full XTerm command support.
Unsupported forms MUST use visible escaping and preserve their ordinary text.
Only ASCII ESC starts a candidate. Recognizers MUST NOT mask high bits or interpret UTF-8 continuation bytes as controls.

A header contains zero or more ASCII parameter bytes, then zero or more intermediate bytes, then one final byte.
Parameter bytes are `0x30` through `0x3f`. Intermediate bytes are `0x20` through `0x2f`.
The mandatory final byte is `0x40` through `0x7e`.
ST means ESC followed by one U+005C.

|Form|Complete recognition rule|
|---|---|
|CSI|ESC, `[`, and one header.|
|DCS|ESC, `P`, one header, a payload, and ST. The header MUST complete before any payload is scanned.|
|OSC|ESC, `]`, one or more ASCII decimal digits, then BEL or ST. A semicolon MAY introduce a payload before that terminator.|
|SOS, PM, APC|ESC, respectively `X`, `^`, or `_`, a payload, and ST.|
|Other short escape|ESC, zero or more intermediate bytes, and one ASCII final byte `0x30` through `0x7e`.|

The listed introducers MUST use their own full rule. They MUST NOT fall back to the short-escape rule.
A payload contains zero or more complete UTF-8 scalars, subject to the terminator and invalidation rules below.
OSC payloads are opaque after the decimal selector and semicolon. DCS payloads are opaque only after a valid header.
OSC forms with a missing decimal selector or a legacy letter selector MUST use visible escaping.
This includes unsupported forms even when a terminal might recognize them.
Every payload MUST be scanned as complete UTF-8 scalars within the field limit.

CAN, SUB, or an ESC that does not begin the required ST MUST invalidate the pending candidate.
Recognition MUST NOT cross that boundary to borrow a terminator from a later sequence.
The display MUST visibly escape the original ESC, then rescan its suffix under the ordinary rules without dropping text.
Eligibility MUST use that same recognition result before ignoring its separately specified whitespace, control, and formatting scalars.
These rules do not interpret command payloads, execute terminal actions, or change canonical text.

The profile uses control forms from [XTerm](https://invisible-island.net/xterm/ctlseqs/ctlseqs.html) and the [DEC VT510 manual](https://www.zx.net.nz/documentation/mds-199909/cd3/term/vt510rmb.pdf).
The DCS header is the selected DEC form, not a requirement for every device-defined control string in ECMA-48.

## Offer and reply

Clients negotiate `initialize.capabilities.structuredAsk: true` under [Protocol](protocol.md#server-requests).
The host sends `item/tool/requestUserInput` with `threadId`, `turnId`, `itemId`, `isBlocking: true`, `expiresAt`, `serverTime` and ordered `questions`.
`expiresAt` and `serverTime` are Unix milliseconds on the host clock.
Sample `serverTime` for each delivery, including replay.
At receipt, start the countdown at `max(0, expiresAt - serverTime)` milliseconds and subtract monotonic elapsed time.
The request ID identifies one batch.
Assign `q1` through `q4` and option IDs `o1` through `o6` by position within each offer.
Each question carries its masked header, question, options, `isOther`, `isSecret`, `multiSelect` and applicable `input`, `context`, `placeholder`, `min`, `max`.
Each `default` contains `picks` with option IDs, `text` with the editor recommendation, or neither.
Clients MUST display the remaining countdown and preselect only these defaults. Only the host decides expiry. Clients MUST NOT submit defaults or drafts when the countdown reaches zero.
Basic windows receive only ordinary choices and free text without editor fields, context or explicit recommendations.
Unsupported windows count as unable to answer.
Host prompts retain their own reply formats. A timeout outside the `ask` tool MUST mean no answer.
A recommendation or timeout MUST NOT authorize an action, grant permission or select a sandbox policy.

A structured reply has this form:

```json
{"answers":{"q1":{"picks":["o2"],"other":"Custom","note":"Local only","optionNotes":{"o2":"Keep this"}},"q2":{"text":"7"}}}
```

An empty answers object dismisses the batch.
Otherwise include every offered question ID exactly once and no others.
An empty question object skips that question.
Only an editor accepts `text`.
Only ordinary choices accept `other`.
Picks must be distinct offered IDs.
Only multi-select allows multiple picks or combining picks with Other.
A question accepts one `note` even when skipped and one `optionNotes` entry per picked ID.
Each text, Other or note field accepts up to 2000 characters.
Apply [Input text](input-text.md) newline conversion once to newly entered text and edit by extended grapheme cluster.
Never match typed text to labels.
Clients MUST confirm dismissal by Esc when the person typed text, including notes.
Without typing, Esc MAY dismiss immediately.
Navigation MUST NOT submit a draft.

## Results

An answered batch returns successful JSON text:

```json
{"outcome":"answered","answers":{"q1":{"selected":["Disk"],"optionNotes":[{"label":"Disk","note":"Local only"}]},"q2":{"status":"skipped","note":"Undecided"}}}
```

Return selected labels and option notes in offer order.
A boolean returns `verdict` as true or false instead of `selected`.
Preserve `text`, `other` and `note` separately.
Escape controls, line breaks and directional formatting in JSON strings.
Never echo question bodies or previews.
A skipped question has `status: "skipped"` and may include a note.
An all-skipped batch without notes uses the fixed text below.

On timeout, return successful JSON text with `defaults` only, never user answers or unfinished drafts.
Use only explicitly marked options or a nonempty editor `value` from the original offer.
Include every question. Each question without an explicit recommendation MUST return `status: "no answer"`, even when it has options.

```json
{"outcome":"timed_out","defaults":{"q1":{"selected":["Disk"]},"q2":{"status":"no answer"}}}
```

| Case | Text | Success |
|---|---|---|
| Every question skipped without notes | The user skipped the questions and has no preference. Choose for yourself and say which choice you made. | yes |
| Dismissed | The user dismissed the questions without answering. Continue with your best judgment, or stop and say what you need if you cannot continue. | yes |
| No client | declined: no client could answer this question | no |
| Interrupted | interrupted: the user interrupted the turn before answering | no |
| Host restarted | interrupted: the host restarted before the user answered | no |
| Other failure | declined: followed by the failure detail | no |

## Host path

Mask every question, option and editor string before publication.
Mask answer text and notes before model delivery.
Reject structured answers whose formatted result exceeds 64 KiB and invite the sender to shorten the answer.
If masking leaves more than 64 KiB, give the model a size notice instead of partial JSON.
Never spill an ask result to disk.
Publish once to each eligible subscriber and count each open batch in thread status.
Start the fixed five-minute timer at first publication.
Replay open batches oldest first to new subscribers with unchanged IDs and deadlines.
At or after the deadline, timeout wins even before the timer callback runs.
Before expiry the first valid answer, dismissal, interrupt or last subscriber loss wins.
No subscribers at publication, or every window refusing, ends the batch immediately with no client.
Count each refusing window once until departure.
Replacing a slow connection does not count as departure.

Validate the whole reply before claiming the waiter.
A malformed structured answer sends a correction only to its sender and leaves the batch open for all windows.
A field error sends only the sender a correction warning and preserves the waiter, ID, draft and deadline.
Keep the card until resolution and permit resubmission only after a matching warning.
Stop the timer on resolution and publish one `serverRequest/resolved` per subscriber.
Reject later answers as unknown requests and never publish a resolved offer again.
An interrupt applies no defaults.

Keep call identity and lifecycle events, but never journal question arguments, answers, notes, drafts or request IDs.
Generic tool disclosure MUST NOT expose private arguments or answers.
Release private questions and answers when the turn ends or the thread closes.
After restart, the model sees empty arguments and `Private question closed.` for a completed ask, never the original answer.
[Recovery](recovery.md) completes a started ask as interrupted without another offer.
