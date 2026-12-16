# Agent events

Each journal event MUST be one JSON object with a string `type`. The encoder MUST NOT append a newline. The decoder MUST reject malformed JSON, trailing data, invalid field types, unknown event types, and validation failures.

Identifiers MUST NOT be empty. Enumerated fields MUST use the values in this specification. Token counts, repair counts, effect indexes, delays, elapsed milliseconds, parts, failed parts, and blob sizes MUST NOT be negative. SHA-256 fields MUST contain 64 lowercase hexadecimal characters. The encoder MUST write strings as JSON strings and MUST replace invalid UTF-8 with U+FFFD.

## Payload references

An inline text or raw JSON payload MUST NOT exceed 64 KiB. A larger payload MUST use a typed blob reference in the sibling member `<field>_blob`:

```json
{"blob":"<64 lowercase hex>","bytes":123456}
```

The sibling members are `text_blob`, `reasoning_blob`, `args_blob`, `result_blob`, and `value_blob`. With a blob reference, the encoder MUST write a text field as the empty string and MUST omit a raw JSON field. The decoder MUST reject a field that has both an inline value and a blob reference. An image is the exception: its `image` member holds the blob reference itself. `prompt.base.content` and `memory.updated.content` MUST remain inline and MUST NOT use a blob reference. Their event rows state their size limits. `tool.completed.output` MUST use `spill` instead of a blob reference. Its spill object MUST contain `path`, `bytes`, and `sha256`. A new spill stores the complete masked output as the blob `blobs/<sha256>`, also for exec output that the runner keeps. Its `bytes` and `sha256` describe that masked blob served by paged output reads. With a spill, the output is a projection: at most 64 KiB of content plus the truncation notice, and in total at most 68 KiB.

## Event records

|Type|Required fields|Optional fields and constraints|
|---|---|---|
|`session.created`|`id`, `cwd`, `model`, `approval`, `sandbox`, `runner`|`parent`, `fork_of`, `effort`, `instructions_blob`, `advisor`, `created_at`, `operation_id`, `read_only`, `untrusted_workspace`, `disable_thread_search`, `profile`. Approval is `auto`, `yolo`, or `ask`. Sandbox is `read-only`, `workspace-write`, or `off`. `effort` is `auto`, `low`, `medium`, `high`, `xhigh`, or `max` and is the thread default for turns without their own effort. `advisor` names an advisor child thread and MUST come with `parent`. `created_at` is an RFC 3339 timestamp that the encoder writes in UTC. `operation_id` holds at most 128 bytes and names the receipt-covered mutation that created the thread. `read_only` is `true` for a thread that runs only calls of class `read`, and the encoder omits it otherwise. `untrusted_workspace` is `true` for a thread that skips repository instructions and skills, and the encoder omits it otherwise. `disable_thread_search` is `true` for a thread that omits the `thread_search` tool, and the encoder omits it otherwise. `profile` names the edit style of the `patch` tool of the thread. A thread start with an unknown edit style MUST fail|
|`runner.bound`|`runner`, `service`, `box_id`, `baseline`|None|
|`sandbox.chosen`|`request_id`, `choice`, `cause`|None. `choice` is `accept` or `dangerously_accept`. `cause` is non-empty and at most 1 KiB. The newest event sets the choice. The event MAY appear inside or outside a turn.|
|`sandbox.root_granted`|`request_id`, `root`|`reason`. `root` is a secret-masked canonical absolute directory path granted for `workspace-write` in the thread and restored at runner policy compilation. `reason` is secret-masked and holds at most 1 KiB. The event MAY appear inside or outside a turn.|
|`prompt.base`|`generation`, `content`|None. `generation` MUST be positive and MUST be one more than the `generation` of the previous `prompt.base`. `content` MUST be valid UTF-8, MUST NOT be empty, and MUST hold at most 1 MiB|
|`memory.updated`|`generation`, `content`|None. `generation` MUST be positive and MUST be one more than the `generation` of the previous `memory.updated`. `content` MUST be valid UTF-8, MUST hold at most 256 KiB, and MUST NOT start or end with white space. `content` MAY be empty|
|`prompt.bound`|`turn_id`, `base_generation`, `memory_generation`|None. The event MUST name the open turn. `base_generation` MUST be positive. `memory_generation` is `0` when the turn binds no memory. `base_generation` MUST name a recorded `prompt.base` generation, and a nonzero `memory_generation` MUST name a recorded `memory.updated` generation|
|`turn.started`|`turn_id`|`started_at`, `mail_hop`. `started_at` is an RFC 3339 UTC timestamp that the server stamps at append. `mail_hop` is the causal mail hop of the turn. It MUST be at most 8, and the encoder MUST omit a hop of 0|
|`turn.effort`|`turn_id`|`effort` is the resolved request effort. The encoder always writes it, including an empty string. The event MUST name the open turn. `model` identifies the selected provider and model. `auto` MUST be true for automatic picks. The resolved `effort` MUST NOT be `auto`. The optional `cache_warning` flag records the thread's prompt cache warning.|
|`guard.action`|`turn_id`, `kind`|`rule` and `reason` are UTF-8 strings limited to 128 bytes and 64 KiB respectively. `kind` is `loop_wrapup` or `stream_recovery`. The event names the open turn.|
|`mail.outgoing`|`id`, `from`, `to`, `pair_seq`, `text`, `hop`, `accepted_ms`|`reply_to`, `clock_ms`, `bucket_tokens`, `bucket_refill_ms`. `pair_seq` is positive. `text` holds at most 16 KiB. `hop` is at most 8.|
|`mail.received`|`id`, `from`, `to`, `pair_seq`, `text`, `hop`, `accepted_ms`|`reply_to`, `clock_ms`, `bucket_tokens`, `bucket_refill_ms`. The same message limits apply as for `mail.outgoing`.|
|`mail.consumed`|`ids`, `turn_id`, `hop`|None. `ids` contains at least one mail ID. `hop` ranges from 1 to 8.|
|`mail.settled`|`id`, `outcome`|`reason`, `recipient_turn_id`. `outcome` is `queued`, `delivered`, or `refused`. `delivered` requires `recipient_turn_id`.|
|`mail.run_set`|`enabled`|None. `enabled` is a boolean.|
|`mail.auto_started`|`turn_id`|None|
|`mail.human_reset`|`turn_id`|None|
|`mail.hop_advanced`|`turn_id`, `hop`|None. `hop` ranges from 1 to 8.|
|`mail.held`|`reason`|None. The reason identifies the four-turn limit in [Postbox mail events](#postbox-mail-events).|
|`turn.completed`|`turn_id`, `status`|`error`, `operation_id`. Status is `completed`, `interrupted`, or `failed`. `completed_at`, an RFC 3339 UTC timestamp that the server stamps at append. `operation_id` holds at most 128 bytes and names the first `turn/interrupt` mutation that the turn received|
|`turn.recovery`|`turn_id`, `attempt`|None. `attempt` is the boot number of the open turn. It MUST be positive. The host journals it before recovery starts.|
|`turn.judged`|`turn_id`, `by`, `verdict`, `paths`, `elapsed_ms`|`fallback`, `judges`, `scores`, `flags`, `spoken`, `feedback`, `skipped`, `truncated`, `error`. Verdict is `clean`, `uncertain`, `flagged`, or `error`. `error` MUST be present for an `error` verdict and absent otherwise. `paths` holds at most 64 masked paths. `scores` names `sound` and `incomplete`. `feedback` is true exactly when `spoken` is not empty. Each `skipped` path is in `paths`. `fallback` names the primary model and its masked failure when the fallback model answered. `fallback` holds at most 1 KiB. `judges` follows the rule of `tool.judged`. The turn review sends one request and writes no `judges`. An older event without `fallback` and `judges` MUST decode and fold unchanged.|
|`user.message`|`item_id`, `turn_id`, `text`, `kind`|`notices`, `mentions`, `images`, `effort`, `model`, `approval`, `sandbox`, `verbatim`, `operation_id`. Kind is `prompt`, `steer`, or `followup`. Each notice has `word` and `text`. Each mention has `path` and `text`, or only `model`, a catalog model ID with an optional `:<effort>` suffix. A message holds at most 10 images. Each image has `mime`, optional `path`, optional `name`, optional `alt_text`, and `image`, a blob reference. `mime` is `image/png`, `image/jpeg`, or `image/gif`. The image blob MUST hold from 1 byte to 5 MiB. `name` and `alt_text` MUST each hold at most 4096 bytes. Effort is `auto`, `low`, `medium`, `high`, `xhigh`, or `max` and overrides config for its turn. Approval and sandbox use the `session.created` values. A `verbatim` message MUST NOT have notices or mentions. `operation_id` holds at most 128 bytes and names the receipt-covered mutation that appended the message|
|`assistant.message`|`item_id`, `turn_id`, `text`, `reasoning`, `tool_calls`, `usage`, `stop_reason`|`model`, `context_seq`. `model` records the serving `<provider>/<model>` selector when a fallback model answered, and the encoder omits it when empty. Usage contains `input`, `output`, `cache_read`, and `cache_write`. Each tool call has `id`, `name`, `args`, `freeform`, and `resolved`. A freeform tool call MUST store its input text as a JSON string in `args`. Each tool call MAY have a `signature`, the provider thought-signature replayed to the next request. Each tool call MAY have `redacted_thinking`, opaque provider strings replayed unchanged. `context_seq` is the journal head when the request was built. `context_window` is the model context window in tokens, and it is omitted when unknown|
|`tool.started`|`call_id`, `turn_id`, `tool`, `args`, `class`, `repairs`|`files`. For a freeform tool, `args` MUST be a JSON string carrying the raw input text. Structured tool arguments MUST remain JSON values, not quoted JSON text. Class is `read`, `edit`, `exec`, `agent`, `script`, or `remote`. Each file has `path`, `pre_sha`, `post_sha`, and optional `pre_blob`. Each file MAY have `post_blob`, the masked post-image of the file. `started_at`, an RFC 3339 UTC timestamp that the server stamps at append. `command` and `cwd` MAY appear only with class `exec`. They hold the `command` and `cwd` arguments of the call. Each one holds at most 4 KiB of valid UTF-8, and [Event journal](journal.md#command-fields) defines the cut|
|`tool.process_bound`|`call_id`, `process_id`|None. `call_id` MUST name an in-flight call of class `exec`. `process_id` MUST be non-empty valid UTF-8 of at most 256 bytes and records the active runner process identifier for that call|
|`tool.completed`|`call_id`, `ok`, `output`, `recovered`|`spill`, `exit_code`, `failure`, `meta`. Recovered is `none`, `replayed`, `interrupted`, or `skipped`. `failure` is empty or `internal`, the kind of a captured failure record. `completed_at`, an RFC 3339 UTC timestamp that the server stamps at append|
|`tool.judged`|`call_id`, `turn_id`, `by`, `verdict`, `paths`, `elapsed_ms`|`fallback`, `judges`, `scores`, `flags`, `spoken`, `feedback`, `truncated`, `parts`, `failed_parts`, `error`. Verdict is `clean`, `uncertain`, `flagged`, or `error`. `error` MUST be present for an `error` verdict and absent otherwise. `paths` holds at most 64 masked paths. `parts` counts the requests of the unit, and `failed_parts` counts the requests that failed. `parts` MUST be at least 1. `failed_parts` MUST be from 0 to `parts`. `elapsed_ms` MUST NOT be negative. `parts` MUST be absent when the count is 1. `failed_parts` MUST be absent when no request failed. `feedback` is true exactly when `spoken` is not empty. `fallback` names the primary model and its masked failure when the fallback model answered. `fallback` holds at most 1 KiB. `judges` holds one entry for each part, in part order. `judges` MUST be absent when the unit has one part. Each entry has `part`, `by`, and optional `fallback`. `part` counts from zero. `by` names the model that answered the part. A part that fails without an answer names the requested judge. The `fallback` of an entry follows the rule of the event `fallback`. An older event without `fallback` and `judges` MUST decode and fold unchanged.|
|`model.retry`|`turn_id`, `attempt`, `verdict`, `status`, `delay_ms`|Attempt MUST be positive. Verdict is `retry` or `overflow`|
|`approval.requested`|`request_id`, `call_id`, `summary`|`class`. Class uses the `tool.started` values. An exec approval MAY carry `grant_prefix`, the argv prefix folded into a thread grant when `args` is spilled to a blob|
|`approval.resolved`|`request_id`, `decision`, `by`, `reason`|`scores`. Decision is `accept`, `accept_session`, `decline`, or `cancel`. Each score MUST be between zero and one|
|`compaction`|`first_kept_seq`, `summary`, `method`, `tokens_before`, `tokens_after`|`operation_id`. `first_kept_seq` MUST be positive. `summary` holds at most 64 KiB. A compaction whose summary is larger MUST fail with `compaction: the summary exceeds 64 KiB (<n> bytes)` and MUST NOT append a marker. Method is `auto`, `manual`, or `overflow`. `operation_id` holds at most 128 bytes and names the receipt-covered mutation that started a `manual` compaction|
|`context.pruned`|`turn_id`, `call_ids`|`call_ids` MUST contain at least one non-empty identifier|
|`child.spawned`|`call_id`, `child_id`, `runner`|`tools`, `mail_hop`. `mail_hop` follows the rule of `turn.started`|
|`branch`|`parent_seq`|`operation_id`. Zero selects the empty root path. `operation_id` holds at most 128 bytes and names the receipt-covered mutation that appended the branch|
|`script.started`|`run_id`, `source_blob`, `entry`, `args`, `seed`|None|
|`script.effect`|`run_id`, `n`, `op`, `args_sha`, and `result` or `error`|Effect indexes are assigned at submission, so they MAY arrive out of order. An index MUST NOT repeat. `error` records a failed effect, such as a declined script tool call, and excludes `result`. A denial MUST set `denied` to `true` alongside `error`, and the encoder MUST omit `denied` otherwise. `error` holds at most 64 KiB, as [Event journal](journal.md#script-errors) defines|
|`script.completed`|`run_id`, `ok`|`status`, `code`, `stage`. Success MUST contain `value` and no `error`. Failure MUST contain `error` and no `value`. `status`, `code`, and `stage` hold the outcome status, the error code, and the error stage that [Starlark](starlark.md) defines. The encoder MUST omit each one that is empty. `error` holds at most 64 KiB, as [Event journal](journal.md#script-errors) defines|
|`advisor.note`|`advisor`, `severity`, `note`, `review_seq`, `delivery`|Severity is `nit`, `concern`, or `blocker`. Delivery is `steer`, `aside`, or `continue`. `note` MUST be inline and at most 64 KiB|
|`thread.named`|`name`|`operation_id`. The name holds at most 1 KiB. The latest one names the thread. `operation_id` holds at most 128 bytes and names the receipt-covered mutation that appended the name|
|`thread.archived`|`archived`|`operation_id`. The latest one sets the archive flag. `operation_id` holds at most 128 bytes and names the receipt-covered mutation that appended the flag. A failed archive hook restores the flag under the identifier of its archive mutation|
|`thread.preset_set`|None|`preset`, `reset`, `operation_id`. `preset` holds at most 1 KiB. `reset` is `true` only when `preset` is empty, and restores global preset inheritance. `operation_id` holds at most 128 bytes|
|`thread.role_set`|`role`|`model`, `effort`, `reset`, `operation_id`. `role` is `default`, `slow`, `smol`, or `advisor`. `reset` clears the role override when `model` and `effort` are empty. Otherwise `model` or `effort` is non-empty. An omitted field MUST retain its prior override. Effort MAY be `auto`.|
|`hashline.invocation_started`|`call_id`, `turn_id`, `identity`, `fingerprint`, `style`, `contract_version`, `paths`|None. C16 of the [hashline common specification](hashline/hashline-common-v1.md) defines `identity` and `fingerprint`. `fingerprint` is a SHA-256 digest. `style` is `hashline-light` or `hashline-enhanced`. `contract_version` MUST be positive. `paths` holds the parsed requested paths. `paths` MUST contain at least one non-empty path. The paths MUST total at most 64 KiB. The host MUST mask each path before it journals the event. The event MUST NOT contain a credential|
|`hashline.invocation_settled`|`identity`, `ok`, `output`|`spill`, `meta`. `identity` is the `identity` of the `hashline.invocation_started` event that this event settles. `ok`, `output`, `spill`, and `meta` follow the rules of `tool.completed`. `meta` MUST remain inline and MUST NOT exceed 64 KiB. The event MUST NOT contain a credential|

A fork copies the events of the active path of the source with their `operation_id` members unchanged. A fork MUST NOT copy mail events. A fork MUST copy each `prompt.base` and each `memory.updated` that the source recorded before the last copied event. The fork takes these events from the complete journal and keeps them in journal order among the copied path events. In the copied prompt of each automatic mail turn, a fork MUST write the full text of each mail message. Its own `session.created` names only the `thread/fork` mutation and never the source `operation_id`.

Text and raw JSON fields named in this section MAY use the blob-reference form. Snapshot metadata in `tool.completed.meta` MUST remain inline and MUST NOT exceed 64 KiB. A `hashline` member holds the C15 object. It MUST NOT use a top-level `ref`, `path`, `blob`, or `captures` member.

An `exec` completion MAY carry a `sandbox_denial` object in `meta`.
It contains `kind` and `hint` strings and optional `blocked_dir` and `raw_path` strings.
Before journaling, the host MUST mask secrets in `hint`, `blocked_dir`, and `raw_path`.
Masking MUST preserve other metadata members, including unknown members inside `sandbox_denial`.
The host MUST reject malformed denial metadata rather than journal it unmasked.

### Image attachments

A `user.message` MUST carry at most 10 images in its `images` member.
Each image MUST name a blob of PNG, JPEG, or GIF data.
An image MUST NOT use an inline payload.
An image path MUST be masked before the event is journaled.
A `verbatim` message carries its images like any other message.
The 4096-byte limits on `name` and `alt_text` apply to each image, not to all images of a message. A native client reads image entries of more than 4096 bytes through a content reference. See [Native protocol](../../dalgona/spec/native-protocol.md#r05-bounded-history-and-atomic-subscription).

## Fold state

The fold MUST use one of these states: `idle`, `turn_running`, `awaiting_approval`, or `damaged`. An illegal transition MUST return an error and a damaged state. It MUST NOT mutate the input state.

After the state becomes `damaged`, every later fold MUST return an error.

The state MUST track:

- the thread and open turn.
- assistant calls without `tool.started`.
- started calls without `tool.completed`, including their class, arguments, and latest `tool.process_bound` identifier.
- unresolved approvals and declined calls.
- open script runs, their recorded effect indexes with `op` and `args_sha`, and the next effect index.
- spawned subagents.
- the latest `runner.bound` and `compaction`.
- the current todo list, thread grants, read snapshots, and completed-turn sequence numbers.
- delivered advisor notes, keyed by advisor, `review_seq`, and note text.
- thread-scoped preset and role overrides from `thread.preset_set` and `thread.role_set`, resolved on the active path.
- edit calls judged in the open turn.
- turn judged.
- recovery attempts of the open turn, from `turn.recovery`.
- the newest sandbox choice of the thread, from `sandbox.chosen`.
- thread-scoped writable directory grants, from `sandbox.root_granted`.
- each hashline invocation, keyed by `identity`: its call, its turn, its `fingerprint`, and the sequence numbers of its two records.
- the `identity` of the invocation of each in-flight call.

The fold MUST set `Preview` to the first 80 Unicode characters of the first user message of kind `prompt` with inline text. Until `Preview` is set, the fold sets `PreviewBlob` to the text blob of the first user message of kind `prompt` that has one.

`turn.started` MUST NOT overlap another turn. Turn-scoped events MUST name the open turn. `turn.completed` MUST NOT leave calls, approvals, or scripts unfinished. `tool.completed` MUST have a matching `tool.started`, except for an unsuccessful skipped call or an unsuccessful call declined by an approval. Those exceptions MUST clear the pending assistant call.
`tool.judged` MUST name the open turn. `tool.judged` MUST NOT name a call that is pending or in flight. `tool.judged` MUST NOT repeat for a call within a turn. `turn.judged` MUST name the open turn. `turn.judged` MUST NOT repeat for a turn id.
`turn.recovery` MUST name the open turn. Its `attempt` MUST be one more than the number of earlier `turn.recovery` events of that turn. `turn.completed` ends the count.

`turn.effort` records the final request effort after successful resolution and before the model stream starts. Empty effort means that the request has no effort. A rejected resolution MUST NOT append this event. The worker MUST resolve effort once per turn. Recovery MUST reuse the recorded value without another decider call or duplicate event. The journal MUST stay append-only. The event does not change the thread default.

A `prompt.bound` freezes the request context of its turn. A repeated `prompt.bound` with the same turn and generations MUST be accepted. A repeated `prompt.bound` with different generations MUST be rejected. The fold MUST keep the newest `prompt.base` and `memory.updated` contents. It MUST also keep every generation that a `prompt.bound` references. It MAY drop older contents that no binding references. `turn.completed` MUST remove the binding of its turn. The fold of a journal without these three records MUST stay the same.

`hashline.invocation_started` MUST name the open turn and a call that is in flight. That call MUST NOT have another invocation. An `identity` MUST NOT repeat anywhere in the journal. `hashline.invocation_settled` MUST name the `identity` of an earlier `hashline.invocation_started`. An `identity` MUST NOT settle twice. `hashline.invocation_settled` MUST NOT follow the `tool.completed` of its call. A `tool.completed` MAY end a call whose invocation has no `hashline.invocation_settled`. The fold MUST keep each invocation after its call completes and after its turn completes. The state does not copy `paths`, `output`, `spill`, or `meta`. The records at the stored sequence numbers hold them. The [recovery rules](recovery.md) cover a call that has `hashline.invocation_started` and no `tool.completed`. The fold of a journal without these two records MUST stay the same.

An approval resolution MUST have a matching unresolved request. The fold MUST create the thread grant for a user `accept_session` decision when the request carries `class`. A request without `class` MUST defer the thread grant to the `tool.started` of the call. For `exec` the thread grant is an argv prefix derived from one command. For an edit or remote tool the thread grant is that tool name. Agent, read, and script calls MUST NOT create thread grants. A later resolution with `by` set to `grant:<prefix>` MUST NOT create a thread grant.

`child.spawned` MUST name an in-flight agent call or a call of an open script. A branch MUST occur while idle. A nonzero `parent_seq` MUST precede the branch and identify a completed turn. A script effect index MUST NOT repeat. A repeated index with a different `op` or `args_sha` MUST report the mismatch.

A script call has `call_id = "<run_id>/<n>"` for an open run. Its `approval.requested`, `tool.started`, `tool.completed`, and `child.spawned` MUST be accepted without an assistant call. A call that Cursor ran in band MUST appear in `assistant.message` with `resolved = true`. Its approval, `tool.started`, and `tool.completed` follow the message in one batch.

`child.spawned.tools` records the sorted child tool ceiling.
A durable `child.spawned` consumes one start in the current root turn.
Reopening that child MUST NOT consume another start.
The host MUST check the start budget and append `child.spawned` in one actor operation.

`advisor.note` MAY occur inside or outside a turn. A second note with the same advisor, `review_seq`, and note text MUST be rejected.

Read metadata MUST restore direct snapshot objects and snapshot objects inside `captures`. A successful `todo` completion MUST replace the todo list from its started arguments.

## Active paths and turn trees

`ActivePath` MUST walk backward from the journal head. It MUST include ordinary events and exclude `branch` control events. At a branch, it MUST jump to `parent_seq` and continue backward. A zero parent MUST select the root. A missing or forward parent MUST stop the walk. The result MUST use journal order.

`Tree` MUST contain one node per `turn.started`. A new turn MUST name the then-current leaf as `ParentTurnID`. A branch MUST move the current leaf to its completed turn or to the root. `Preview` MUST contain at most the first 80 Unicode characters of the turn's first prompt. `Active` MUST match the turns on the final active path.

Model context and thread reads MUST use only the active path. Runner bindings, thread grants, snapshots, and recovery metadata MUST fold over the full journal.

## Model context

The agent MUST build each model request from the active path after the latest `compaction`: the compaction summary first, then the events with `seq >= first_kept_seq`.

- A `user.message` or `advisor.note` journaled after the `context_seq` of the next `assistant.message` MUST render after that assistant message. The request for that assistant message does not carry the input.
- A user message or a `steer` or `continue` note that arrives while tool results are outstanding MUST render after those results.
- A `followup` message MUST render after the first assistant message without tool calls that follows it, or at the turn end.
- An `aside` note MUST render inside the next rendered user message.
- An advisor note MUST render as `<advisory advisor="<name>" severity="<severity>">note</advisory>`, with `&`, `<`, `>`, `"`, and `'` HTML-escaped in every value.
- Tool results MUST render in call order. A pruned call MUST render the output `[output pruned to fit the context window]`.
- An image of a `user.message` MUST render in the same model message as the text of that message.
- A `tool.judged` with `feedback` true MUST render as one user message at its journal position, after the round's tool results, using the edit-review template. A `turn.judged` with `feedback` true MUST render as one user message at its journal position, using the turn-review template. Both templates are in [edit-review.md, Feedback](edit-review.md#feedback). An event without `feedback` MUST NOT render. Both templates use only journaled `spoken` ids and fields.

The model MUST be called again when the rendered context ends with user content.

### Tool batch execution and replay safety

- Consecutive stateless read-only (`ClassRead`, non-serial) or non-serial agent calls MAY run concurrently in one batch.
- Mutating, edit, and `Serial` calls MUST flush earlier batches and run in call order.
- A `user.message` of kind `steer` or turn cancel between calls MUST stop starting later calls and decline unexecuted calls.
- Each declined call MUST journal `approval.requested`, user `approval.resolved`, and `tool.completed` (`ok=false`, `recovered=none`) before the steer renders.
- Empty-reply retries MUST fail rather than replay once in-band tool calls commit, and overflow compaction MUST fail once streamed deltas or in-band calls commit.

## Postbox mail events

Without a bound mail turn, `post` MUST return an ordinary refusal.
A post interrupted before submission MUST NOT enter the delivery queue.
After admission, the router MUST finish delivery even if the sender stops waiting.
If `post` cannot read the bound thread's records, it MUST return the error without sending mail.
It MUST mark that failure `internal` unless the call was interrupted or its deadline expired.

Mail moves between threads in two durable stages. A sender post returns a queued receipt after stage 1. The later delivered acknowledgement is visible through durable status and client notifications. Transport delivery is at-least-once. Receiver ids suppress duplicate inbox entries and duplicate incorporation after restart. A rejected stage 1 delivery MUST settle `refused` on the sender with the rejection reason. A later identical retry MUST fail rather than re-entering delivery.
Deliveries to one recipient MUST run one at a time.
Terminal transitions and unregistration MUST wait for active delivery to finish.
Waiting deliveries MUST recheck recipient eligibility before sending.

Mail state folds over the complete journal, not the active branch. Ids, immutable payload fingerprints, pair counters, and terminal settlements survive for the thread lifetime. Compaction MUST NOT prune them. Forks start with empty mail state, run-on-mail off, and zero automatic-mail turns. A fork MUST set `mail_hop` to 0 in each copied `turn.started` and `child.spawned`. Revert and leaf changes MUST NOT rewind mail dedup.

The exact event names are `mail.outgoing`, `mail.received`, `mail.consumed`, `mail.settled`, `mail.run_set`, `mail.auto_started`, `mail.human_reset`, `mail.hop_advanced`, and `mail.held`. Journal address members are `session_id` and `agent_id`. Message members are `id`, `from`, `to`, `pair_seq`, `text`, `reply_to`, `hop`, and `accepted_ms`, with empty `reply_to` omitted. Consumption members are `ids`, `turn_id`, and `hop`. Settlement members are `id`, `outcome`, `reason`, and `recipient_turn_id`, with empty `reason` and `recipient_turn_id` omitted. Outcome is `queued`, `delivered`, or `refused`. Delivered requires a nonempty recipient turn id backed by recipient consumption. The member of `mail.run_set` is `enabled`. The member of `mail.auto_started` and of `mail.human_reset` is `turn_id`. The members of `mail.hop_advanced` are `turn_id` and `hop`. `hop` MUST be between 1 and 8. The member of `mail.held` is `reason`. `reason` MUST be `Mail held: 4 automatic mail turns reached; send a message to continue`.

Sender-assigned id is `mail-` followed by lowercase SHA-256 of compact JSON `[senderThreadID, originTurnID, operationID]`. Pair sequence starts at 1 and increases per canonical sender-recipient pair. Refused attempts may leave gaps. Accepted messages MUST NOT reorder within a pair. An identical retry returns its existing state. Changed payload under one id MUST fail with `post: message id conflict`. A mismatch of originating turn or operation MUST fail with `post: invalid originating operation`.

Masking runs before persistence in either journal. Both raw and masked text MUST fit 16384 UTF-8 bytes. Masking failure MUST return `post: masking failed` and record no raw text. Admission metadata persists in received and outgoing events as `clock_ms`, `bucket_tokens`, and `bucket_refill_ms`. Sender outgoing records need only `clock_ms`.

A person-originated turn starts at causal hop 0. Its first post has hop 1. A turn incorporating mail takes the maximum of its existing hop and every incorporated message hop. Every post from that turn uses that maximum plus 1, even without `reply_to`. Continuation and delegated child turns inherit the causal value. A continuation turn starts at the hop of the turn that it continues. `child.spawned` records the hop of the spawning turn. Each turn that the parent starts in the child starts at that hop or at a higher hop. `Hop` rides `TurnStarted` and `ChildSpawned` as `mail_hop` and `MailConsumed` as `hop`. `MailAdvanceHop` advances only monotonically in the bound active turn. A higher hop appends `mail.hop_advanced`. An equal or lower hop MUST NOT append an event. A different turn MUST fail with `post: recipient turn changed`. A hop above 8 MUST fail with `post: hop limit is 8`. A model request can render received mail that no turn consumed. Before each such request, the thread MUST advance the open turn to the highest hop of that mail. A new accepted person prompt resets the hop. Models MUST NOT supply or reset it. Posts above hop 8 MUST fail with `post: hop limit is 8`.

`reply_to` is correlation only. It MUST name a message already sent or received by the bound sender. Otherwise posting MUST fail with `post: unknown reply_to`. Whitespace-only input MUST fail with `post: text is empty`. Toggling run-on-mail, restarting, receiving lower-hop mail, and removing `reply_to` MUST NOT reset the causal chain or the automatic-turn guard. An idle thread with run-on-mail off holds automatic starts. At most 4 consecutive mail-only automatic turns run between accepted person prompts. The fifth stays held with `Mail held: 4 automatic mail turns reached; send a message to continue`. The thread journals `mail.held` one time for a held state. The next accepted person prompt journals `mail.human_reset`, which clears the held state and the automatic-turn count.

A user interrupt also holds automatic starts. The hold MUST stay until the next accepted person prompt, also after a restart. Mail that arrives during the hold MUST stay pending, and that prompt MUST consume it. Clients read and change run-on-mail with `dalgona/mail/status` and `dalgona/mail/set` in [protocol.md](protocol.md). `dalgona/mail/set` MUST journal `mail.run_set` only when the value changes. When it turns run-on-mail on, an idle thread with no hold MUST start an automatic turn for pending mail at once. The held reason of the status is the `mail.held` reason. With no `mail.held` reason and run-on-mail on, a user interrupt hold gives `Mail held: turn interrupted; send a message to continue`. In other states, it is empty.
