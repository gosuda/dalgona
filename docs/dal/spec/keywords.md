# Magic keywords

## Keyword table

A `Keyword` MUST contain a word, a hue range, an optional required-tool list, an effort, a notice, and an enabled state.

`Builtins("dal")` MUST return `ultrathink`, `decide`, and `simplify`. `Builtins("dalgona")` MUST return every built-in in table order.

| Word | Hue | Required tools | Effort |
| --- | --- | --- | --- |
| `ultrathink` | `[0, 330]` | none | `max` |
| `jevify` | `[300, 420]` | `eval` | `default` |
| `workflowz` | `[30, 150]` | `eval`, `task` | `default` |
| `orchestrate` | `[150, 280]` | `task` | `default` |
| `ratchet` | `[20, 70]` | `ratchet`, `exec`, `task` | `default` |
| `decide` | `[200, 250]` | none | `default` |
| `simplify` | `[90, 140]` | none | `default` |

The package MUST embed every notice from `notices/*.md`. Every built-in MUST start enabled for its supported product. Each built-in MUST read `notices/<word>.md`. A missing or empty notice MUST stop the program during table construction. Every file in `notices/` MUST belong to a built-in.

## Custom keywords

`Merge` MUST apply custom entries in input order. A custom entry with the same word as an existing entry MUST replace that entry. An omitted notice, hue, effort, or required-tool list MUST inherit the existing value. An explicit empty required-tool list MUST replace the inherited list. A new custom entry MUST follow the existing entries.

A disabled entry MUST NOT appear in the merged table. This rule MUST allow `[keywords.ultrathink] enabled = false` to disable a built-in.

## Prose matching

`Match` MUST inspect only the supplied user prompt. Generated secret placeholders MUST NOT activate keywords. It MUST NOT inspect synthetic messages or tool output. Matching MUST be case-sensitive. A keyword MUST appear in lowercase in both the table and the prompt.

The prompt MUST satisfy [Input text](input-text.md) before matching.
The matcher MUST NOT apply Unicode normalization, case folding, confusable substitution, or format-character removal to create a match.
Keywords MUST match in lowercase only.
Search indexes MAY derive normalized keys under their own contract, but those keys MUST NOT activate a keyword.

The matcher MUST hide non-prose regions without changing rune positions. It MUST preserve newlines. It MUST support these regions:

- Fenced code blocks with at least three backticks or tildes. A fence MAY have up to three leading spaces. A closing fence MUST use the same marker and at least the opening length. An unclosed fence MUST hide the rest of the prompt.
- An opening backtick fence MUST NOT have a backtick in its info string.
- A closing fence MUST contain only whitespace after its marker.
- Inline code spans delimited by equal-length backtick runs. An unmatched run MUST remain literal text.
- XML and HTML comments, tags, and balanced element sections. Tag names MUST match without case sensitivity. Quoted `>` characters MUST NOT close a tag. An unclosed element MUST hide only its opening tag. An unclosed comment MUST hide the rest of the prompt.
- If another `<` appears before the tag ends, the first `<` MUST stay plain text.
- Attachment and shell chips delimited by `[Paste #<n>...]`, `[Shell #<n>...]`, `[!<cmd>]`, and `[!!<cmd>]` on one line. An unclosed chip MUST remain plain text.
- Shell command lines that start with `!` or `!!` after optional leading spaces or tabs. A `!` later on a line MUST remain plain text.

`Match` MUST NOT return a keyword when a required tool is absent. `Match` MUST return each matching keyword at most once. Results MUST follow table order.

`Usable` MUST return the keywords that are enabled, lowercase, and whose required tools are all present.
`Previewable` MUST return the keywords that are enabled and lowercase, without checking required tools. A thread that has not resolved its tools MUST use `Previewable`.
`Spans` MUST return every non-overlapping prose occurrence of each keyword it receives, sorted by start.
Each span MUST give UTF-8 byte offsets, with the end offset exclusive.

Offsets MUST refer to the exact original prompt passed to `Spans`, before prose masking.
Masking MUST retain a mapping back to that source even when a replacement space uses fewer UTF-8 bytes.
Consumers MUST NOT apply a result from one text revision to another revision.

For a span `[start, end)`, both endpoints MUST be Unicode scalar boundaries within that source.
The range MUST satisfy `0 <= start < end <= len(sourceUTF8)`.
A consumer MUST reject an invalid range and show the text without that highlight.
It MUST NOT clamp, guess, or reinterpret byte offsets as UTF-16 units, runes, graphemes, or terminal cells.

The boundary rules in the next section define semantic activation.
A match MAY end inside an extended grapheme cluster, such as a keyword followed by a combining mark.
A renderer MUST expand only its paint range to include the complete cluster.
It MUST preserve the original semantic byte range and text.
Copy, selection, deletion, and replacement MUST follow the editing contract in [Input text](input-text.md).

## Boundaries

The rune before a match MUST NOT be a Unicode letter, a Unicode digit, `_`, `.`, `/`, `\`, or `-`. The two runes before a match MUST NOT be `::`.

The rune after a match MUST NOT be a Unicode letter, a Unicode digit, `_`, `/`, `\`, `-`, or `(`. A following `.` MUST NOT precede a Unicode letter, a Unicode digit, `_`, or `-`. Other punctuation MAY surround a match. Start and end of input MUST follow the same rules through an empty boundary rune.

## Notices

Notice text MUST use dalgona names: `eval`, `task`, `ctx.spawn`, `ctx.scope`, `ctx.wait`, `ctx.judge_batch`, and `yield` where relevant. Notice text MUST NOT use donor-only helper names or template directives.

Each sentence MUST use plain verbs and carry one instruction or fact. The notices MUST state these contracts:

- `ultrathink`: reason step by step before answering.
- `jevify`: freeze the rubric before reading data, pre-filter, judge the batch, read flagged or uncertain items, and report counts and confirmed items. Settled judgments MUST replay from the journal.
- `workflowz`: write durable `eval` phases, fan out, join subagents, contain item failures, and resume recorded effects without dispatching them again.
- `orchestrate`: decompose into `task` calls, require `yield`, verify each phase, and continue until no work remains.
- `ratchet`: build the eval through the `ratchet` actions in order, and get each approval from the user. Run the runner with `exec`, and give the analyzer only the train view through `tools.task(...)` in an `eval` cell. Follow each gate decision, and stop at `done`.
- `decide`: name the options, recommend one with the deciding reason, and state what would change the recommendation.
- `simplify`: delete first, and keep validation, error paths, and evidence.
