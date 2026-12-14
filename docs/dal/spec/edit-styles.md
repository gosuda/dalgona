# Edit styles

## Scope

The `patch` tool MUST support `anchor`, `replace`, `hashline`, `hashline-light`, `hashline-enhanced`, `apply_patch`, and `magic`. The aliases MUST be `balanced` for `anchor`, `simple` for `replace`, and `strict` for `hashline`. `anchor` MUST be the default.

`apply_patch` MUST use tool name `apply_patch` and freeform input. Other styles MUST use tool name `patch`. Other styles MUST accept an `input` string, except `replace`, which MUST accept a `changes` array.

Symbol locators and symbol search are outside this contract. Parsers MUST reject `N*`, `Node`, `Symbol`, and `DefTag` operations.

## Common representation

Every parser MUST lower its input into the shared edit representation. The representation MUST support text, quoted span, line range, gap, and whole-file locators. It MUST support replacement, insertion before, and insertion after. It MUST support create, delete, and rename operations.

A parser MUST NOT read or write a target file. One resolver MUST validate guards and calculate byte ranges. The `magic` style replaces the resolver with the apply loop in [Magic apply loop](#magic-apply-loop). One writer MUST apply every staged file.

Each file MUST be valid UTF-8 text of at most 16 MiB. The resolver MUST reject NUL bytes. It MUST preserve a BOM, mixed line endings, and an unterminated final line. Inserted text MUST use CRLF only when CRLF is dominant in the source file.

Paths MUST remain below the thread workspace. Absolute paths, NUL bytes, and parent traversal outside the workspace MUST fail. Rooted paths and paths with a volume name MUST fail the same way as absolute paths. A rename destination MUST NOT contain parent traversal.

## Grammars

### Replace

A `changes` entry MUST contain `path` and exactly one action:

- `old` with `new`, with optional `line` and `all`.
- `tag` with `new` for whole-file replacement.
- `new` without `old` for observed whole-file replacement.
- `create` containing complete file content.
- `delete` set to `true`.
- `rename` containing the destination path.

Unknown fields MUST fail. An empty `old` MUST fail. Non-`all` text MUST match exactly once, unless `line` selects a match. `all` MUST have whole-file proof.

### Anchor

`*** File: path` opens a file. An optional `#TAG` supplies whole-file proof. `*** Find` accepts exact text, `@N`, `N-M`, or `all`. `*** Replace`, `*** Insert Before`, and `*** Insert After` define the action. `*** Replace File` replaces the whole file. `*** New File`, `*** Delete File`, and `*** Move: old -> new` define lifecycle operations.

Every edit MUST address the original payload image. Edits on one file MUST NOT overlap.

### Hashline

`[PATH#TAG]` opens an existing file. The tag MUST contain four uppercase hexadecimal characters. `[PATH#NEW]` opens a new file. `PUT N:`, `PUT N-M:`, and `PUT N.=M:` replace source lines. `PUT <N:`, `PUT >N:`, and `PUT >$:` insert at source gaps. `CUT` removes lines. `REM` deletes a file. `MV DEST` renames after content edits.

Every `PUT` body MUST have at least one `+` row. The parser MUST remove exactly one leading `+`. Empty `PUT` bodies MUST fail. New files MUST have exactly one `PUT >$` operation. `REM` MUST NOT share a section with another operation. A legacy `REM` or `MV` section MUST match the tag of the current file.

### Hashline Light and Enhanced

Existing files MUST use `[PATH@ReadRef]`. New files MUST use `[PATH#NEW]`. Legacy tags, tagless headers, `latest`, and inferred references MUST fail. Quoted paths and quoted `MV` destinations MUST use one JSON string decoder.

A read reference MUST be `r<32 lowercase hex>.<nonzero base-36>`. It MUST identify an immutable snapshot and its path. A new store MUST reject an unknown reference. A store rebuilt from result metadata MUST restore the same reference, snapshot, path, and shown ranges.

Light permits an effective edit over unseen rows. Enhanced MUST require every affected source row in the shown ranges. Explicit `REM` is exempt from row coverage. Pure gap insertion is exempt unless it changes an unterminated final row. A valid no-op MUST NOT require new row coverage.

The grammar for `PUT`, `CUT`, `REM`, and `MV` follows hashline. For NEW, body rows MUST join with LF without a framing-derived final LF. One blank `+` creates zero bytes. A trailing blank row creates a final LF.

### Apply patch

Input MUST begin with `*** Begin Patch` and end with `*** End Patch`. File operations MUST be `*** Add File`, `*** Delete File`, or `*** Update File`. An update MAY include `*** Move to: <path>`. Hunks MUST start with `@@`. Hunk rows MUST start with space, `+`, or `-`. Added files MUST have at least one `+` row. `*** End of File` restricts the match to EOF.

Update chunks MUST resolve in payload order. Pure additions append at EOF. Other chunks replace quoted text after the previous chunk.

### Magic

The `input` string holds one section per file. A section opens with a `# path` line. The text up to the next header describes the change in words. A `# ` line inside a code fence is change text, not a header. Sections that name the same path MUST merge in payload order, joined by a blank line. Text before the first header MUST fail. A section with no change text MUST fail. Input with no header MUST fail.

The section parser MUST NOT read the filesystem. Each section lowers to one edit, so the 64-edit limit applies to sections. A path MUST pass the same workspace checks as every other style. A missing path creates a new file.

## Magic apply loop

The `magic` style follows the magic edit mode of oh-my-pi, in `packages/coding-agent/src/edit/magic.ts` and its sibling `magic-*.ts` files. An apply model turns each described change into exact replacements on an in-memory draft. The draft never touches the disk during `Plan`.

The host MUST give the editor a `MagicCompleter`. A `magic` call without one MUST fail before any model request. The completer MUST resolve the `smol` role against the thread model. When the role resolves to no other model, the completer MUST use the thread model. An unknown provider MUST fail the call with an error that names the model and the provider.

Each file runs its own loop of at most 12 model turns. All turns of one call MUST finish within 120 seconds. The apply model sees three tools on the draft. `read` returns at most 160 numbered lines and 8000 characters. `search` returns at most 20 numbered matches. `replace` takes `old_string`, `new_string`, and an optional `replace_all`. A `replace` MUST match exactly once unless `replace_all` is set. A new or empty file accepts one `replace` with an empty `old_string`. A replacement MUST NOT grow the draft over 16 MiB.

The first turn shows the file as `N│text` lines. A file shorter than 200 lines appears whole. A longer file first appears as an excerpt of the named lines, their blocks, and the head and tail. The excerpt MUST leave out at least half the file. A view MUST fit in half the context window of the apply model, at three characters per token. A file that fits in no view appears as a head and tail preview.

The model replies `DONE` when the draft is complete. A reply of `CANNOT: <reason>` MUST fail the file without a write. A refusal on an excerpt before any `read`, `search`, or `replace` MUST restart once with the whole file. Tool calls written as fenced JSON or as Python keyword calls MUST run as native calls. Positional arguments, expressions, and unknown tool names MUST NOT run. A failed `replace` reports a copied gutter, differing whitespace, or an already present `new_string` when one applies. A repeated `replace` reports its earlier outcome and MUST NOT run again.

When the original file parsed without syntax errors, `DONE` MUST parse the draft with the syntax package. A draft with new syntax errors MUST NOT be staged. The model MUST receive the replacement that first broke the parse and the current lines near it. The same feedback twice in a row MUST fail the file. A file of an unknown language skips the check.

The final draft lowers to one staged file per path. Staging MUST keep the BOM and the dominant line ending of the source. Model input MUST carry masked secrets, and the staged bytes MUST carry the unmasked values. The batch MUST pass the omission check and the writer like every other style. A file that changed between `Plan` and `Apply` MUST fail without a write.

## References and lineage

A snapshot MUST contain complete source bytes, a SHA-256 digest, and complete shown line intervals. Read and search output and metadata MUST come from the same snapshot. Truncated rows MUST NOT receive shown coverage.

Snapshot metadata MUST be the object `{"ref","path","blob","shown","revision","epoch"}`, where `shown` is a list of `[first,last]` line pairs. A `read` result carries one such object. A `search` result carries `{"captures":[...]}` with at most 64 KiB of metadata. The `search` output MUST print `[PATH#TAG]`, `[PATH#VERSION]`, and `[PATH@ReadRef]` only for each capture in the `captures` array. Restore MUST reject metadata with unknown, duplicate, or missing keys. Restore MUST reject trailing data. Restore MUST reject a blob that does not match the bytes. Restore MUST reject shown lines outside the bytes. Restore MUST reject a zero revision or epoch. Restore MUST NOT move a path head to an older revision or epoch. The next issued reference MUST be greater than every restored one.

The store MUST issue monotonic references. It MUST NOT reuse a reference after eviction or counter exhaustion. Equal captures MUST have distinct references. Unchanged captures MAY share a revision.

The store MUST record exact splices for sound line edits. A span insertion at its start MUST shift the span without expanding it. An insertion at its end MUST leave the span unchanged. An insertion inside a span MUST conflict. A replacement overlapping any target cell MUST conflict.

A gap MUST survive only while both original neighbors remain adjacent. An insertion at the same gap MUST conflict. A changed neighbor MUST conflict. A later undo or edit that restores adjacency MUST NOT revive a conflict. Missing history, an external digest change, or an unsound splice MUST end the usable lineage.

## Omission placeholders

A write MUST NOT stand in for omitted code with a comment that holds an ellipsis.
An ellipsis is three periods or the character U+2026.
A comment is a placeholder when it holds an ellipsis and its other text is only dots, brackets, or a listed phrase.
A comment is also a placeholder when its text starts with a listed phrase. A space or the end of the text MUST follow the phrase.
The phrases are `rest of`, `existing code`, `existing implementation`, `existing methods`, `remaining code`, `remaining implementation`, `remaining methods`, `unchanged`, and `previous code`.
The phrases are also `same as before`, `code omitted`, `implementation omitted`, `omitted`, `other methods`, `keep existing`, `keep the rest`, and `etc`.
The comment prefixes MUST be `//`, `#`, `--`, `;`, `/*`, `(*`, or `<!--`.
A placeholder MUST be refused only when the old file holds fewer copies of the same line after trimming leading and trailing whitespace.
Files with the extensions `.md`, `.markdown`, `.mdx`, `.rst`, `.txt`, and `.adoc` MUST NOT be checked.
A refused call MUST name the file and the line, and MUST write nothing.

## Generated files

A Go file is generated when its leading comment block holds a line that matches `^// Code generated .* DO NOT EDIT\.$`.
The leading comment block ends at the first line that is neither blank nor a `//` comment.
An effective edit or deletion of an existing generated file MUST be refused before any write.
The check MUST read the pre-image, so a new file with the declaration is accepted.
An unchanged generated file in a batch MUST NOT cause a refusal.
A refused call MUST name the file, the line, and the declaration, and MUST write nothing.
The refusal MUST point to the generator input or the user, and MUST NOT suggest a command.
The rewrite tool MUST apply the same refusal.

## Planning and recovery

`Plan` MUST calculate every pre-image and post-image before any write. It MUST set `PreSHA` and `PostSHA` to SHA-256 hex. An absent file MUST have an empty pre-image. A deleted file MUST have an empty post-image. `Pre` MUST contain exact pre-image bytes.

All parse, binding, coverage, shape, overlap, and path checks MUST finish before the first write. Valid no-ops MUST return `no_change`. Mixed batches MUST apply only effective edits. A plan that fails after preparation MUST release its pinned directory handles. A second release MUST succeed.

A plan that will not be applied, such as a declined approval, MUST be released through `Discard`.

A call MUST contain at least one edit. A call MUST NOT contain more than 64 edits. A call MUST NOT contain more than 8 MiB of input.

`Plan` MUST unmask secret placeholders after parsing and before resolution. It MUST unmask only locator text, apply_patch context, and new content. It MUST NOT unmask paths, rename destinations, tags, or references. A placeholder with no known value MUST fail the call. The error MUST name the placeholder.

## Writer

The writer MUST recheck every source digest and every required absence before publication. It MUST stage complete post-images and pre-image backups in sibling temporary files. Publication MUST use a temporary file and atomic rename for replacement. Creation and rename destinations MUST use no-replace publication where the runner supports it. Other runners MUST return an error whose text contains `no_replace_unavailable` for those operations.

A call MUST NOT stage more than 64 MiB of file content.

A mid-commit failure MUST attempt reverse-order restoration of every completed effect. The error MUST name every affected source and destination path. A rollback failure MUST name each failed restoration and every retained backup. A profile call MUST also retain and name every backup when a path state is `unknown`. On a Unix host, the writer MUST read a target leaf without blocking. On a Unix host, the writer MUST accept only a regular file as target content. On a Unix host, a profile call MUST report the path state `unknown` when a target holds a FIFO, a device, or a directory. The writer MUST NOT report `nothing was written` after a completed write and successful restore.

A profile call MUST sync each pinned directory after its last operation. A directory sync failure MUST NOT restore any file. On Windows the directory sync MUST be a no-op.

Cancellation before the first target mutation MUST leave every target unchanged. Cancellation after the first mutation MUST NOT interrupt commit or rollback between effect boundaries.

A successful apply MUST print `[PATH#DELETED]` for each deleted file.

Existing file modes MUST survive updates. Renames MUST carry the source mode. New files MUST use mode `0644`, subject to the process umask.

For the local runner, every platform MUST write through a directory handle held from planning.
Unix MUST use `openat`-family calls. Other platforms MUST use `os.Root`, so no write resolves outside the workspace.
A symbolic link MUST be refused when the pin is taken.
On Windows, a read-only target MUST stay read-only after replacement.
On Windows, a replacement that fails with a sharing violation or access denied MUST wait and retry for up to one second. A retry MUST NOT start after that second. When the last retry fails, the replacement MUST fail.

## Errors

Every parse error MUST end with this exact suffix, with the selected style substituted:

```text
Current edit_style is "<style>" for this model: past calls in history may use another dialect. Do not imitate them.
```

A stale tag or reference MUST fail without a write. An Enhanced refusal MUST NOT downgrade to Light.
