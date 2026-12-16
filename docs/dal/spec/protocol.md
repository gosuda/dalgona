# Protocol

The protocol is a subset of the Codex app-server v2 protocol with dalgona extensions. `dal` serves it in process over `net.Pipe`. `dalgona` serves it on its socket, on stdio, and on websocket.

## Framing

The transport MUST use one JSON object per line. The server MUST accept requests without a `jsonrpc` member. The server MUST emit `"jsonrpc":"2.0"`. The server MUST NOT accept a request line longer than 16 MiB.

Each request has `id`, `method`, and optional `params`. Each response has the same `id` and either `result` or `error`. The server MUST ignore unknown parameter members.

Error codes:

| Code | Use |
|---|---|
| `-32700` | Parse error. The line is not valid JSON text, including malformed UTF-8 or an unpaired surrogate escape. The `id` is `null` when it cannot be determined. |
| `-32600` | Invalid request. Valid JSON whose envelope is not a request, for example a non-string `method`, and thread state conflicts such as `thread <id> is running` or `turn <id> is not running`. |
| `-32601` | Unknown method. Message: `Method not found`. |
| `-32602` | Invalid or unknown parameters, for example a wrong parameter member type or `unknown thread <id>`, `turn <id> is not on the active path`, `unknown turn <id>`, `unsupported approvalPolicy <value>`, `unsupported keyPath <value>`. |
| `-32603` | Internal failure, and every handler error without a more specific code. The message is the cause. |
| `-32001` | `advisor runtime is not available`. |

A connection MUST run one writer. The writer queue MUST hold at most 4096 messages. Delta notifications MAY merge only while the queue holds 1024 or more messages. Delta notifications for `item/agentMessage/delta`, `item/reasoning/textDelta`, and `item/commandExecution/outputDelta` MAY merge into the newest queued delta for the same item. The merge MUST keep the order of the text of that item. A merged delta MAY reach the client before a message that was queued between the two deltas. Other messages MUST NOT be dropped or merged. Queued deltas and post-merge deltas MUST fit under the 16 MiB line limit. A streamed delta reaching or exceeding that limit MUST fail with `-32014` `limit_exceeded` before enqueueing. A merge that would reach or exceed that limit MUST queue a separate delta frame. A connection with 4096 queued messages, deltas included, MUST close and log `rpc: closing slow client <addr>`. Pushing onto a closed queue MUST return a closed-pipe error rather than triggering slow-client shutdown.

The wire supports concurrent requests in both directions. A server connection MUST bound concurrent handlers at 64, queueing up to 256 additional requests under backpressure. A dialed client connection MUST answer `-32016` `too many concurrent requests` beyond 64 open server requests. Response decoding MUST run in the caller without blocking the read loop on concurrent responses or notifications. Request identifiers MUST route responses to the waiting caller. A reply whose encoded line reaches or exceeds 16 MiB MUST return `-32014` `limit_exceeded` instead of closing. The transport MUST close when its stream closes. A waiting call with a buffered response MUST receive that response. Any other call waiting at that time MUST return a closed-pipe error. Cancellation of a caller context MUST remove the pending request.

A read that fails for another reason MUST log `rpc: read failure`. A transport that this side closed MUST NOT log a read failure, because a terminal client shows a log line on its screen.

## Schema

Every response and notification in the Codex subset MUST validate against the vendored schema in `internal/dal/rpc/testdata/codex-schema` (Codex commit `c9b4267c370a755da12ec1c8648c2451163212b7`). Extension methods and notifications under `dalgona/` MUST validate against `internal/dal/rpc/testdata/dalgona-schema`. The server encodes every message with `encoding/json/jsontext` or `encoding/json/v2`.

Clients can read available features and limits with `dalgona/capabilities/read`.
The [native protocol](../../dalgona/spec/native-protocol.md) specifies the `dalgona/` extensions for history, image reads, operation receipts, request details, MCP configuration, workspaces, and terminals.
It also covers remote runners, diagnostics, failure records, and reporting.

## Text inputs

[Input text](input-text.md) defines the shared input contract for GUI, TUI, web, and daemon callers.
The daemon applies the field checks of `internal/dal/textinput` before any effect of the request.
`turn/start` and `turn/steer` check every `text` item and the `path` of every `mention`, `skill`, and `localImage` item.
They finish these checks before they read an image or touch the thread.
Their field reads `input[<index>].<member>`, where `<index>` counts every input item from zero.
`review/start` checks `target.title` and `target.instructions`, `thread/name/set` checks `name`, and `dalgona/auth/submit` checks `response.value`.
`dalgona/keywords/match` checks `text` against its byte limit.
`Thread.Submit` repeats the check on its whole input for callers outside the protocol.

The daemon MUST reject malformed UTF-8 and unpaired JSON surrogate escapes before dispatching a message.
It MUST NOT enable replacement decoding for user input.
A leading byte-order mark outside the JSON value MUST fail parsing.
An encoded `U+FEFF` inside a string is string content and MUST follow the field policy.

The daemon MUST validate every known text parameter before performing an effect for its request.
This includes tool discovery, workspace trust, local-image reads, file writes, credential updates, and journal appends.
Valid JSON that violates shared encoding, size, line-break, control, or offset rules MUST fail with `-32602`.
The error MUST identify the field and the validation reason without echoing its submitted contents.
Its message MUST be `invalid text: <field>: <reason>`.
The ASCII reason MUST be `invalid_encoding`, `text_too_large`, `line_break_not_allowed`, `disallowed_control`, or `invalid_offset`, as applicable.
The field MUST identify the declared parameter location without including a submitted value.
Malformed JSON MUST use `-32700` instead.
Method-specific grammar and schema failures retain their declared errors, including invalid paths, unsupported enums, and rejected provider syntax.
They MUST NOT invent another shared text reason or misclassify a grammar failure as an encoding failure.
Unknown members retain the schema rule above, but their encoding MUST still be valid JSON text.

The daemon checks text parameters at dispatch, before the method handler and before a receipt reservation.
The table lists the checked locations. `[i]` is the zero-based index of an array element.
A string anywhere inside an object or array location reports the field of that location.

|Method|Checked locations|
|---|---|
|`thread/start`|`cwd`, `model`, `modelProvider`|
|`thread/name/set`|`name`|
|`turn/start`, `turn/steer`|`input[i].text` of a `text` item, `input[i].path` of a `mention`, `skill`, or `localImage` item, `input[i].url` of an `image` item, `model`|
|`review/start`|`target.title`, `target.instructions`|
|`config/value/write`|`value`|
|`config/batchWrite`|`edits[i].value`|
|`dalgona/auth/submit`|`response.value`|
|`dalgona/keywords/match`|`text`|
|`dalgona/script/run`|`entry`, `source`, `cwd`, `args`|
|`dalgona/daltoki/draft/edit`|`title`, `body`|
|`dalgona/preset/set`|`name`|
|`dalgona/role/set`|`model`|
|`dalgona/decider/set`|`spec`|
|`dalgona/decider/check`|`spec`|
|`dalgona/recipe/run`|`target`, `prompt`, `cwd`, `args`|
|`dalgona/symbol/search`|`cwd`, `query`|
|`dalgona/btw/ask`|`question`|
|`dalgona/thread/handoff`|`goal`|
|`dalgona/bug/bundle`|`note`|
|`dalgona/lsp/query`|`cwd`, `path`|
|`dalgona/plugin/run`|`name`, `args`|

Each location rejects NUL with `disallowed_control`.
`response.value` also rejects a line break with `line_break_not_allowed`.
The `dalgona/auth/submit` `response.value` limit is 16 KiB, and `apiKey` submissions cap at 4096 bytes.
The `dalgona/keywords/match` `text` limit is 64 KiB. Every other location uses the 16 MiB line limit.

Accepted free text MUST preserve its decoded Unicode scalar sequence.
The daemon MUST NOT trim, normalize, case-fold, or strip it as a general input cleanup step.
Interactive adapters apply the newline policy in [Input text](input-text.md) once, before submission.
The daemon MUST NOT repeat that conversion.
Existing secret masking and method-specific assembly remain authoritative.
`turn/start` and `turn/steer` join their text input items with one LF, in input order.
A `mention` or `skill` item contributes `@` followed by its path under the existing input conversion.
Preservation applies to each original text item before that explicit assembly.
JSON escape spelling MAY change during transport without changing decoded text.

Decoded UTF-8 byte limits and encoded JSON frame limits are separate checks.
The `dalgona/keywords/match` limit is 64 KiB of decoded UTF-8 bytes.
The answer limit in [Ask tool](ask.md) counts Unicode scalar values as an explicit exception.
A sender MUST check its complete encoded message against each transport budget before writing it.
Websocket frame capacity MUST NOT increase the daemon's 16 MiB line limit.

Paths, identifiers, enums, credentials, and command bytes retain their declared field grammars.
Unicode support MUST NOT turn a path normalization result into authority for a different file.
File data and PTY bytes retain their binary contracts.
This contract MUST NOT rewrite historical journal records or change their hash and checksum inputs.

Existing clients retain the same method names and result schemas.
The strict field checks are a compatibility tightening where an older caller relied on replacement, truncation, or text cleanup.
Implementations MUST expose those failures and preserve editable drafts for correction.
They MUST NOT silently repair a rejected value or retry an effect with modified text.

## Client guarantees

A client MAY validate every message against the schemas. A client MUST ignore an unknown member and an unknown notification method.

- Every response, notification, and server request in the Codex subset MUST validate against `internal/dal/rpc/testdata/codex-schema`.
- Every `dalgona/` message MUST validate against `internal/dal/rpc/testdata/dalgona-schema`.
- Every `thread/status/changed` MUST carry `seq`, an integer of at least 1.
- Per connection and thread, `seq` MUST strictly increase. This holds after a slow-subscriber catch-up.
- A client MUST drop a status whose `seq` is lower than the last status it applied for that thread.
- Notifications of one thread MUST arrive in journal order.
- `item/started` MUST precede the deltas and `item/completed` of the same item.
- `item/fileChange/patchUpdated` for an edit approval MUST precede its `item/fileChange/requestApproval`.
- `warning` MUST precede the sandbox choice request.
- `dalgona/sandbox/chosen` for `Accept` MUST follow the answer to the approval request of the same call.
- A server request MUST close with `serverRequest/resolved` when another client or the server settles it.
- Before the server sends `serverRequest/resolved`, it MUST withdraw that request and wait until no part of the request can reach a client.
- Text, diffs, and outputs MUST be masked before they leave the server. The exception is `command/exec` output.

## Startup

`initialize` MUST be answered without waiting for recovery or for any thread. The result is `{"userAgent":"<product>/<version>","codexHome":"<home>","platformFamily":"unix|windows","platformOs":"macos|linux|windows"}`. `codexHome` is the product home. The server ignores `codexHome` and `CODEX_HOME` from the client. The server accepts the `initialized` notification and does nothing.

`Serve` MUST NOT run host recovery. `dalgona` runs recovery once at daemon start. `dal` recovers a thread when the thread opens.

## Methods

| Method | Result |
|---|---|
| `thread/start {model?, modelProvider?, cwd?, approvalPolicy?, sandbox?, gate?, config?}` | `ThreadStartResponse`. The server also sends `thread/started`. A missing `model` takes the model from the current settings. A `model` without `/` is a Codex bare id: the server prefixes it with `modelProvider`, or else with the provider of the current settings model. A missing `approvalPolicy` or `sandbox` takes the current settings value. `config.model_reasoning_effort` sets the thread's default reasoning effort: every turn of the thread that sends no `effort` uses it, and a turn's own `effort` wins. It is journaled with the thread, so `thread/resume` and `thread/fork` keep it, and the response reports it as `reasoningEffort`. A non-empty value outside `auto`, `low`, `medium`, `high`, `xhigh`, `max` MUST give `-32602` `unsupported model_reasoning_effort <value>`. An explicit value outside the declared levels of the thread's model MUST give `-32602` `unsupported reasoning effort: <value>` before the server creates a thread. A model that declares no level MUST accept the value and send each request without one. An optional `gate` command runs on the server after each completed turn. |
| `thread/resume {threadId, excludeTurns?}` | `ThreadResumeResponse` with all turns of the active path. The snapshot MUST replay the full active path, including history before a compaction marker. When `excludeTurns` is `true`, `thread.turns` MUST be `[]`. The `tokenUsage` member MUST still hold the totals of the full active path. |
| `thread/unsubscribe {threadId}` | `{status}`. A nonempty `threadId` is required. Removing the calling connection's watch returns `unsubscribed`. Otherwise a known thread returns `notSubscribed` and an unknown thread returns `notLoaded`. |
| `thread/list {cursor?, limit?, archived?}` | Threads ordered by `updatedAt`, newest first. `archived` selects archived threads. `limit` defaults to 50. `nextCursor` is the offset of the next page. |
| `thread/read {threadId, includeTurns?}` | `{thread}`. Turns are present only with `includeTurns`. |
| `thread/turns/list {threadId, cursor?, limit?, sortDirection?, itemsView?}` | `{data, nextCursor?, backwardsCursor?}`. `data` holds one page of turns of the active path. [Paged turns](#paged-turns) gives the rules. |
| `thread/name/set {threadId, name}` | `{}`. Subscribers receive `thread/name/updated`. |
| `thread/archive`, `thread/unarchive {threadId}` | `{}` and `{thread}`. Subscribers receive `thread/archived` or `thread/unarchived`. |
| `thread/compact/start {threadId}` | `{}` after the compaction. |
| `thread/clear {threadId}` | `{}` after the server journals the reset. The server MUST keep the thread ID, settings, and visible history. It MUST exclude earlier conversation from future model requests without calling a model or generating a summary. |
| `thread/revert {threadId, beforeTurnId}` | `{thread}` with no turns. Subscribers receive `thread/reverted`. |
| `thread/fork {threadId, lastTurnId?}` | `ThreadForkResponse`. The server also sends `thread/started` for the fork. |
| `turn/start {threadId, input, effort?, model?, approvalPolicy?, sandboxPolicy?}` | `{turn}` with status `inProgress`. `effort` overrides the reasoning effort for this turn only. A non-empty `effort` outside `auto`, `low`, `medium`, `high`, `xhigh`, `max` MUST give `-32602` `unsupported model_reasoning_effort <value>`. An explicit `effort` outside the model's declared levels MUST give `-32602` `unsupported reasoning effort: <value>`. A model that declares no level MUST accept the `effort` and send the request without one. `model`, `approvalPolicy`, and `sandboxPolicy` override this turn and later turns on the active path. A missing value keeps the thread value. A turn `approvalPolicy` MUST NOT lower the thread mode. The server applies the stricter of the thread mode and the mapped turn mode. The order is `yolo` < `auto` < `ask`. A bare `model` id takes the provider of the thread model. The server MUST accept an `image` input item only with a `data:` URL. The server MUST accept a `localImage` input item only with an absolute path. The server MUST ignore the `detail` member of an image input item. The server MUST read a local image file that the daemon user can read. The server MUST return `-32602` for an image that is missing or has the wrong type. |
| `turn/steer {threadId, expectedTurnId?, input}` | `{turnId}`. When `expectedTurnId` is set, it MUST name the running turn. The server MUST check the target atomically with submission. A steer for a turn that is not running MUST fail and MUST NOT start a turn. The server MUST reject such a steer before it resolves tools or asks for workspace trust. The server MUST accept the same image input items as `turn/start`. |
| `turn/interrupt {threadId, turnId}` | `{}`. |
| `review/start {threadId, target, delivery?}` | `{reviewThreadId, turn}`, with `turn.status` `inProgress`. `target.type` MUST be `uncommittedChanges`, `baseBranch` with `branch`, `commit` with `sha` and an optional `title`, or `custom` with `instructions`. Another `target.type` MUST give `-32602` `unsupported review target <type>`. The review runs as an ordinary turn on `threadId` with a fixed review prompt. `delivery` MUST be absent, null, or `inline`. Another `delivery` value, including the empty string, MUST give `-32602` `unsupported delivery <d>`. A branch MUST match `^[A-Za-z0-9._/][A-Za-z0-9._/-]*$`, and a sha MUST be 4 to 64 hex digits. A rejected request MUST NOT start a turn. |
| `model/list` | Models of every configured provider. `id` is `<provider>/<model>`. Each model reports `contextWindow`, its `provider`, and `presets`: the roles `default`, `smol`, and `slow` whose preset names the model, in that order. Each model MUST report `inputModalities`. A model that accepts images MUST report `["text","image"]`. Every other model MUST report `["text"]`. |
| `config/read` | `{config: {model, model_provider, approval_policy, sandbox_mode, model_reasoning_effort}, origins: {}}` from the current settings. |
| `config/value/write {keyPath, value}` | Writes `settings.toml` through `Host.WriteSettings`, which applies the value to the running host at once. Codex keys `approval_policy`, `sandbox_mode`, and `model_reasoning_effort` map to `approval`, `sandbox.mode`, and `reasoning`. Direct keys `model`, `approval`, and `reasoning`, plus `sandbox.mode`, `sandbox.writable_roots`, `sandbox.network`, and `sandbox.on_unavailable`, pass through with the same checks. Legacy keys `sandbox` and `sandbox_writable_roots` MUST give `-32602` migration errors. A `model` value that is not `<provider>/<model>` MUST give `-32602` `model id must be <provider>/<model>`. A non-empty `model_reasoning_effort` or `reasoning` value outside `auto`, `low`, `medium`, `high`, `xhigh`, `max` MUST give `-32602` `unsupported model_reasoning_effort <value>`. An explicit `model_reasoning_effort` or `reasoning` value outside the current model's declared levels MUST give `-32602` `unsupported reasoning effort: <value>`. The interactive keys of `dalgona/settings/read` pass through the same checks. The server accepts the canonical keys `status_hide` and `edit_review.enabled`. `usage_reserve_pct` accepts integers from `0` to `100`. Other keys give `-32602`. `version` is the SHA-256 of the written file. |
| `config/batchWrite {edits: [{keyPath, value, mergeStrategy}], filePath?, expectedVersion?, reloadUserConfig?}` | Applies every edit through `Host.WriteSettings`, or none when one edit is invalid. The server MUST validate explicit reasoning levels against the resulting model before committing either write method. `auto` MUST bypass this check. When the batch sets no model, the server MUST use the current model. If the resulting model is missing from the catalog, the server MUST return `unavailable` without applying any edit. A value outside those levels MUST give `-32602` `unsupported reasoning effort: <value>`. `mergeStrategy` MUST be `replace` or `upsert`, and each edit sets its key. `filePath`, when set, MUST equal the settings path. `expectedVersion`, when set, MUST equal the SHA-256 of the current file, or the server answers `-32600`. The server MUST compare `expectedVersion` with the current file under the write lock. Unversioned writes MUST merge with the latest file under that lock. `reloadUserConfig` has no effect. Result `{filePath, status: "ok", version}`. |
| `dalgona/settings/read {}` | `{settings: [{key, value, defaultValue, options}], version}`. `version` is the SHA-256 of the settings file as 64 lowercase hexadecimal digits. A client sends it as `expectedVersion` of `config/batchWrite`. The server MUST return the digest of the settings layer applied to the displayed values. When the digest changes, the server MUST refresh live settings and reapply startup flags before returning settings or applying edits. `dalgona` MUST list 17 settings in this order: `approval`, `sandbox.mode`, `sandbox.writable_roots`, `sandbox.network`, `sandbox.on_unavailable`, `tool_mode`, `edit_style`, `shell_env`, `usage_reserve_pct`, `verbosity`, `theme`, `icons`, `statusHide`, `editReview`, `memory.enabled`, `lsp.enabled`, `notifications`. `dal` MUST list the remaining 14 settings in order, omitting `editReview`, `memory.enabled`, and `lsp.enabled`. On `dal`, single and batch writes of `lsp.enabled` MUST return `-32602` before persistence. Writes accept these wire names and canonical config keys with `config/value/write` and `config/batchWrite`. |
| `dalgona/auth/providers {threadId?}` | `{targets: [{target, displayName, signedIn, accountLabel?, keyHint?, flows, unavailableReason?, group?, order?, aliases?, slots?}]}`. Lists provider targets in canonical order, plus any product-supplied targets. `group` is `signedIn`, `providers`, or `runners`. `slots` summarizes multi-slot credentials with `index`, `label`, and optional `id`, `kind`, `source`, `status`, and `active`. Each descriptor advertises only the flows valid in this environment. Each decision vendor descriptor MUST include its sign-in hint in `keyHint`. Workers AI MUST use `Account ID, a colon, then the API token`. |
| `dalgona/auth/start {target, flow, callbackMode?, operationId}` | `AuthStatus` (`{transactionId, target, state, challenge?, error?, expiresAt}`). Starts an auth transaction for `apiKey`, `browserCallback`, `manualCode`, `deviceCode`, or `cursorDeepLink`. `operationId` MUST be a canonical UUIDv7. Stored operation receipts scrub `challenge`. |
| `dalgona/auth/submit {transactionId, response, operationId}` | `AuthStatus`. Submits an `apiKey` value or a `manualCode` `redirectUrl` or `authorizationCode`. Chat keys MUST pass the provider model list check. Runner keys MUST bypass this check. Decision-only keys MUST use the [sign-in rules](oauth.md) and the explicit decider check. A rejected key MUST return a failed state and leave stored credentials unchanged. Accepted keys MUST be stored verbatim. |
| `dalgona/auth/status {transactionId}` | `AuthStatus` for a transaction owned by this connection. |
| `dalgona/auth/cancel {transactionId}` | `{status: cancelled|completed|notFound}`. Cancels a live transaction owned by this connection. |
| `dalgona/auth/logout {target, operationId}` | `{signedIn}`. Removes stored credentials for `target`. `signedIn` is `true` when another credential slot remains and `false` when no slot remains. |
| `skills/list` | One entry with the host skills. `dal` returns `{"data":[]}`. |
| `mcpServerStatus/list {cursor?, limit?, serverName?, threadId?}` | `{data: [{name, authStatus, tools, resources, resourceTemplates, runtimeStatus, toolsError?}], nextCursor?}`. `limit` defaults to 100 and MUST be at most 1000. `threadId` selects the workspace of that thread. Tool names drop the `<server>__` prefix. |
| `command/exec {command, cwd?, env?, timeoutMs?, disableTimeout?, outputBytesCap?, disableOutputCap?, processId?, streamStdoutStderr?, sandboxPolicy?}` | `{exitCode, stdout, stderr}`, where `stderr` is empty and stdout and stderr arrive merged. A `command/exec` call has no thread. The server MUST run the command under the host's configured sandbox setting and MUST NOT ask for approval. `command[0]` MUST be non-empty. `command` elements and `sandboxPolicy.type` (when present) MUST be non-null strings. `command`, `cwd`, `processId`, and `env` keys and values MUST NOT contain NUL bytes (`-32602`). `env` names MUST NOT be empty or contain `=`. `processId` MUST NOT exceed 128 bytes. `cwd` MUST be absolute when set. `sandboxPolicy` MUST reject `externalSandbox` with `-32602` `unsupported sandboxPolicy externalSandbox`. An absent `sandboxPolicy.type` MUST give `-32602` `sandboxPolicy needs type`. All other sandbox policies MUST follow the host's configured sandbox setting. `timeoutMs` defaults to 600000, MUST NOT be negative, MUST NOT exceed 9223372036854, and a timeout gives exit code 124. `outputBytesCap` defaults to 1 MiB and outside 1 to 67108864 MUST give `-32602` `outputBytesCap must be from 1 to 67108864`. At most 16 commands MAY run on one connection (`-32602` `too many running commands`). Anonymous server-generated execution IDs MUST stay isolated from `command/exec/terminate` `processId` lookups. With `streamStdoutStderr`, `processId` MUST be set. Each `command/exec/outputDelta` notification MUST hold at most 1 MiB before the final reply. Without `streamStdoutStderr`, a buffered response at or above the 16 MiB line limit MUST fail with `-32014` `limit_exceeded`. That limit error MUST keep the connection open. Request cancellation via `$/cancelRequest` MUST stop the command and give `-32019` `cancelled`. Connection shutdown MUST cancel and drain running commands before returning. `tty`, `streamStdin` and `size` are not supported. |
| `command/exec/terminate {processId}` | `{}`. `processId` MUST be a non-empty string without NUL bytes (`processId is required` or `processId must not contain NUL`). The server MUST send a termination signal to the running named process with that `processId`, and it MUST NOT wait for the process to end. An unknown process gives `-32602` `unknown process <id>`. |
| `dalgona/keywords/list` | `[{word, hue:[a,b]}]` for enabled keywords. |
| `dalgona/thread/tree {threadId}` | `{turns:[{turnId, parentTurnId, preview, active}]}`. `parentTurnId` is `null` for a first turn. |
| `dalgona/thread/leaf/set {threadId, turnId}` | `{}`. |
| `dalgona/thread/search {query, limit?, cursor?, archived?, cwd?}` | `{data:[{threadId, name, preview, cwd, updatedAt, seq, kind, snippet, matches}], nextCursor?}`. The server searches what was said in threads. `limit` defaults to 20. A `limit` above 100 means 100. `cursor` is the offset as a decimal string. A missing or empty `query` MUST give `-32602` `query is required`. A term shorter than 3 characters MUST give `-32602` `query must hold at least 3 characters`. A mirror error MUST give `-32603` with the cause. See Thread search. |
| `dalgona/advisor/status {threadId}` | `[{name, model, status: idle|reviewing|halted|disabled, notes, usage:{inputTokens, outputTokens}}]`. |
| `dalgona/advisor/set {threadId, enabled}`, `dalgona/advisor/reset {threadId}` | `{}`. |
| `dalgona/mail/status {threadId}` | `{runOnMail, pending, autoTurns, heldReason}`. `pending` counts the received mail that no turn consumed. `heldReason` is empty when no hold applies. See Postbox mail events in `events.md`. |
| `dalgona/mail/set {threadId, runOnMail}` | The status after the change, with the members of `dalgona/mail/status`. Only `dalgona` serves the two mail methods. A missing `threadId` MUST give `-32602` `threadId is required`, and a missing `runOnMail` MUST give `-32602` `runOnMail is required`. A thread with no mailbox MUST give `-32020` `post: no mailbox for thread "<id>"`. When the postbox does not run, the methods MUST give `-32010` `mail is unavailable: the postbox is not running`. |
| `dalgona/item/output/read {threadId, itemId, offset?}` | `{text, offset, next, total}`. `next` equals `total` at the end of the output. A call without a spill MUST give `-32602` `call <id> has no spilled output`. |
| `dalgona/keywords/match {threadId?, text, kind?}` | `{matches:[{word, byteRange:{start, end}, hue, effort?, summary}]}`, sorted by start. `kind` is `prompt` (the default) or `steer`. Text over 64 KiB MUST give `-32602` `invalid text: text: text_too_large`. |
| `fuzzyFileSearch {query, roots, cancellationToken?}` | `{files: [{root, path, file_name, match_type, score, indices}]}`, at most 50 results. The server MUST rank base names first and relative paths second with the shared completion ranker before limiting results. See Fuzzy file search in `search.md`. |
| `dalgona/retry/wait {threadId, turnId, remainingMs}` | Notification, not a method. Sent once a second during an attended rate-limit wait, and once with `remainingMs` 0 when the wait ends. Not journaled. |
| `dalgona/daemon/identity` | `{build, pid, version, startedAt}`. The daemon answers it before `initialize`. `build` is the first 16 hex digits of the SHA-256 of the daemon executable. |
| `dalgona/daemon/retire` | `{}`. The daemon cancels its run context and stops as on `SIGTERM`. The client counts the reply and the end of the stream as success. |
| `dalgona/preset/list {threadId?}` | `{active, presets:[{name, default, slow, smol, advisor?, active, builtin, roles?}], scope?, globalActive?, threadPreset?, presetInherited?, advisor?, roles?}`. Lists built-in and custom presets for authenticated providers across the four canonical roles (`default`, `slow`, `smol`, `advisor`). |
| `dalgona/preset/set {threadId?, name?, scope?, reset?}` | Updated `PresetListResult`. `scope` is `global` or `thread`. Global updates persist to `settings.toml`. Thread updates record an append-only thread override, and `reset` restores inheritance. An empty or unknown name without `reset` MUST give `-32602`. |
| `dalgona/role/set {threadId?, scope?, role, model?, effort?, reset?}` | `{scope, threadId?, role, model?, effort?, inherited, active?, roles?}`. Sets or resets a `default`, `slow`, `smol`, or `advisor` role override in `global` or `thread` scope. `reset` clears the override and sets `inherited` to `true`. Invalid role, effort, or combined `reset` with `model` or `effort` MUST give `-32602`. |
| `dalgona/decider/list {}` | `{selected, resolved, candidates:[{spec, label, provider, authenticated}]}`. `selected` MUST be empty for automatic selection. `resolved` MUST name the next primary. The server MUST list native defaults in [vendor order](decide.md), then usable smol models in tier order, then `llm:smol`. When a Smol role resolves, the `llm:smol` candidate MUST use the judge's lowercase provider ID for both `provider` and credential lookup. When no Smol role resolves, the server MUST list `llm:smol` with an empty provider and `authenticated: true`. |
| `dalgona/decider/set {spec}` | Returns the updated decider list. The server MUST validate the spec and save `approval_decider.decider` through the host. Empty text MUST restore automatic selection. An invalid spec MUST give `-32602` without altering the selection. Generic config writes MUST reject this key. |
| `dalgona/decider/check {spec}` | `{ok, model, elapsedMs, error}`. Empty text MUST check the resolved selection. The server MUST ask one fixed yes or no question within eight seconds without fallback. `error` MUST be null on success or `{kind, message}` on failure. `kind` MUST be `signin`, `rate`, `network`, `answer` or `timeout`. Without a configured smol role or active preset, the `llm:smol` check MUST try the tier in order within the same eight-second deadline. A host MUST run at most one decider probe at a time. Further checks MUST return `timeout` while that probe remains active. A timeout MUST include the resolved model when available. |
| `dalgona/usage/read {threadId?, refresh?}` | `{reservePct, totalCostUsd, threadCostUsd, models, quotas}`. Aggregates journal spend and cached provider quotas without blocking turns. Each quota entry carries typed `kind` (`windows`, `balance`, `localOnly`, or `unavailable`) with optional `plan`, `windows`, and `balance` fields. |
| `dalgona/flow/query {threadId, symbol?, path?}` | `{symbols, updated, untouched}`. Finds updated and untouched callers across the thread workspace using `internal/dal/syntax`. |
| `dalgona/symbol/search {cwd?, query, limit?}` | `{symbols:[{name, kind, path, line, endLine}]}`. Searches workspace symbols via `internal/dal/syntax`. A negative `limit` MUST give `-32602`. |
| `dalgona/btw/ask {threadId, question}` | `{answer, model?}`. Answers a side question using thread context without appending to the journal or calling tools. |
| `dalgona/thread/undoFiles {threadId, dryRun?}` | `{turnId, files:[{path, restoredSha}]}`. Restores files edited in the last completed turn atomically, or previews changes when `dryRun` is `true`. Refusals return `-32600`. |
| `dalgona/thread/handoff {threadId, goal?}` | `{newThreadId, brief}`. Creates a fresh thread seeded with a masked handoff brief from the source thread. |
| `dalgona/topology/read {threadId}` | `{recipe?, activeCount, doneCount, failedCount, d2Source, nodes, edges}`. Returns thread topology merged with active daemon orchestration when present. |
| `dalgona/recipe/run {threadId?, target, prompt?, args?, cwd?, operationId?}` | `{runId, threadId, target, status}`. Starts an asynchronous built-in recipe (`boost`, `teamwork`, `swarm`) or workspace-confined `.star` file without blocking the request. `status` is `started`, `running`, `completed`, or `failed`. |
| `dalgona/thread/export {threadId, format?}` | `{content, filename}`. Exports the active path as `markdown` (default) or `json`, or the model context as `context`. The `context` format returns the masked system text and model messages at the named journal head. It includes recorded project memory only when enabled. It MUST NOT refresh memory or resume an unloaded thread. Freeform arguments are masked strings. Structured arguments retain their JSON types. It excludes pending input and any later compaction. It MUST NOT append a journal event, start a turn or call a model provider. Another `format` MUST give `-32602`. |
| `dalgona/bug/bundle {threadId?, submit?, note?, bundlePath?, digest?}` | `{bundlePath, issueUrl?, redactedCount, digest?}`. Writes a secret-redacted and PII-redacted local bundle. When `submit` is `false`, the server MUST make no network call. When `bundlePath` and `digest` are set on submit, the server verifies the digest before submission. |
| `dalgona/lsp/query {cwd?, op, path, line?, col?}` | `{available, hover?, locations?, diagnostics?}`. Runs read-only `hover`, `definition`, `references`, or `diagnostics`. Returns `{available:false}` when disabled or unavailable. |
| `dalgona/mcp/health {threadId?, name?, probe?}` | `{version, servers}`. Reports MCP server configuration, auth status, health, tool count, and optional live probe latency. |
| `dalgona/mcp/toggle {threadId?, name, enabled}` | `{name, enabled, version, runtimeStatus, restartRequired}`. Enables or disables a user-configured MCP server in settings. |
| `dalgona/mcp/reconnect {threadId?, name?}` | `{version, reconnected, restartRequired, servers}`. Reconnects one or all configured MCP servers and reports refreshed health rows. |
| `dalgona/plugin/commands {}` | `{commands}`. Lists registered Starlark plugin commands with their names and descriptions. |
| `dalgona/plugin/run {threadId, name, args?}` | `{status, prints, value?, error?}`. Runs a named Starlark plugin command against a thread and returns its output. |

`thread/clear`, `thread/revert`, `thread/fork`, `turn/start`, and `dalgona/thread/leaf/set` require an idle thread. A running thread MUST give `-32600` `thread <id> is running`.

A client MUST handle `dalgona/auth/completed` (`{transactionId, target, provider, state, success, error?}`) as follows. On `success` true, it MUST close the login panel, show `Signed in to <provider>`, and request `model/list` again. On `state` `failed`, it MUST keep the panel open and show `error` beside the active flow. A client MUST NOT promise that a turn resumes after a login.

A product MAY add methods. Built-in methods take precedence over added methods. A product MAY run an archive hook on an idle thread. The hook MUST run after `Host.Archive` journals `thread.archived`. If the hook fails, the server MUST unarchive the thread. The server MUST return error `-32603` with the message `archive hook: <cause>`.

### Paged turns

`thread/turns/list` pages the turns of the active path. The server builds a page from the events of the turns on that page only.

`limit` defaults to 20. A `limit` above 100 means 100. A negative `limit` MUST give `-32602` `invalid limit <n>`.

`sortDirection` defaults to `desc`, which lists the newest turn first. `asc` lists the oldest turn first. Another value MUST give `-32602` `unsupported sortDirection <value>`.

`itemsView` `full`, `summary`, and an absent value send every item of each turn. The server treats `summary` as `full`. `notLoaded` sends `items` as `[]` and loads no blob. Another value MUST give `-32602` `unsupported itemsView <value>`.

A cursor is `a` or `b` followed by `<seq>`. `<seq>` is the decimal journal sequence of a `turn.started` record on the active path. `a<seq>` starts after that turn in the sort direction. `b<seq>` starts at that turn.

`nextCursor` is `a<seq>` of the last turn of the page. The server omits it when no turn follows. `backwardsCursor` is `b<seq>` of the first turn of the page. The server omits it when the page is empty. A client passes `backwardsCursor` with the opposite `sortDirection` to read that turn again and the turns after it.

A malformed cursor MUST give `-32602` `invalid cursor <cursor>`. A cursor whose sequence names no `turn.started` record on the active path MUST give `-32602` `cursor <cursor> is not on the active path`.

An unknown thread MUST give `-32602` `unknown thread <id>`. A running thread MAY be listed. Its running turn has status `inProgress`. A thread with no turn gives `data` as `[]` and no cursor.

The server still reads the whole journal of the thread for each call. A page limits only the transfer. With `excludeTurns`, the server loads no blob for a turn that has ended.

### Thread search

The server matches every term of the masked query, so the terms join with AND. It returns one row per thread, ranked by the best matching row. The server drops hits whose archived state differs from `archived`, and hits whose `cwd` differs when `cwd` is set.

The server MUST NOT return a thread whose `session.created` event sets `ephemeral` to `true`. The journal search omits that thread before the server applies its page limit.

The index holds the inline `text` of `user.message` and `assistant.message` events and the `name` of `thread.named` events. `kind` is `user`, `assistant` or `title`. `matches` is the number of query terms in the hit row. Text stored in a blob is never indexed.

The server masks the query before it queries the index, and it masks each snippet again before it answers. A snippet holds at most 160 runes around the first term. Newlines become spaces, and a cut end gets `…`. The 160 runes do not include the `…` marks, so before masking, a snippet cut at both ends holds at most 162 runes.

### Input images

The server MUST accept at most 10 images in one request.
The server MUST accept an image of at most 5242880 bytes.
The server MUST accept at most 10485760 bytes of image data in one request.
The server MUST accept only PNG, JPEG and GIF image data.
The server MUST detect the image type from the first bytes of the data.

## MCP authentication status

`authStatus` is `unsupported` for stdio servers and HTTP servers without authentication.
It is `bearerToken` when the configured environment variable has a value.
It is `oAuth` when a resource-bound OAuth credential exists.
It is `notLoggedIn` when the environment variable is empty or the OAuth credential is absent or invalid.
The server MUST NOT emit `unknown`.
OAuth without a credential MUST make no connection request.
It reports `runtimeStatus` as `authenticationRequired` with empty tools.
Its `toolsError` is `login required: run dalgona mcp login <name>`.

## Policy mapping

`approvalPolicy`: `never` maps to `yolo`. `on-request` and `on-failure` map to `auto`. `untrusted` and any `granular` object map to `ask`. Another object MUST give `-32602`. `sandbox`: `danger-full-access` maps to `off`, `workspace-write` maps to `workspace-write`, and `read-only` maps to `read-only`. `sandboxPolicy.type`: `dangerFullAccess` maps to `off`, `workspaceWrite` maps to `workspace-write`, and `readOnly` maps to `read-only`. `externalSandbox` MUST give `-32602` `unsupported sandboxPolicy externalSandbox`. Responses report `yolo` as `never`, `auto` as `on-request`, and `ask` as `untrusted`. Responses report `off` as `dangerFullAccess`, `read-only` as `readOnly`, and `workspace-write` as `workspaceWrite`. The `model` of every thread object MUST be the effective model of the active path. `thread/start`, `thread/resume`, and `thread/fork` MUST also report the effective approval and sandbox. They MUST NOT report the `session.created` values. The effective sandbox is `off` when the configured policy is not `off` and the runner reports no harness sandbox. The server gets this value from the agent layer.

`thread/start`, `thread/resume`, and `thread/fork` MUST carry `tokenUsage` once the thread has recorded usage. `tokenUsage.modelContextWindow` MUST be present when the context window of the model is known.

`tokenUsage.estimatedContextTokens` MUST carry the context token estimate that the newest journal compaction recorded. The server MUST omit it when no compaction has run, and after the next assistant message reports provider usage. A known estimate of `0` MUST be sent as `0`. Absence means no estimate, not an empty context. The estimate comes from the journal. It is not a provider count, and it MUST NOT change `last`, `total`, or the cost members. These rules apply to `thread/tokenUsage/updated` and to the `tokenUsage` of `thread/start`, `thread/resume`, and `thread/fork`.

`thread/resume` MUST include `turnEffort` only when the active turn has a resolved request effort. Its value MUST match the newest `turn.effort` of that turn. A resolved empty string MUST be present as `""`. An idle thread or an unresolved active turn MUST omit `turnEffort`. Replay MUST rebuild this state without sending a live effort notification. The `reasoningEffort` member remains the thread default.

`dalgona/role/set` MUST accept `effort: "auto"` for all roles and both scopes.
The `default` role in thread scope sets the current thread's reasoning mode.
`model/list` MUST offer `auto` first when a model supports any level from `low` through `xhigh`.
`thread/resume` MUST set `turnEffortAuto` to `true` for an active automatic pick and omit it otherwise.
`dalgona/history/open` MUST report the same reasoning fields at its history cut.
Clients MUST show the resolved level beside `auto`, for example `auto · high`, without changing the configured mode.

`tokenUsage.costUsdMicros` MUST be an integer that counts millionths of a US dollar. The server MUST omit it until one assistant message has a price. `tokenUsage.costPartial` MUST be `true` when a priced message and a message on a model with no price both exist. The server MUST omit `costPartial` otherwise. These rules apply to `thread/tokenUsage/updated` and to the `tokenUsage` of `thread/start`, `thread/resume`, and `thread/fork`. The price rules are in [providers.md](providers.md#cost). `costUsdMicros` and the `last` and `total` counts come from provider usage reports. A compaction MUST NOT change them.

## Server requests

The server sends approval requests in three cases only. A thread in approval mode `ask` gets them. A thread whose sandbox choice is `Accept` gets one for each exec call that the choice covers, in any approval mode. An untrusted workspace gets one workspace trust prompt. An exec call uses `item/commandExecution/requestApproval`. An escalated exec call MUST set the extension member `escalated` to `true`, and a sandboxed exec call MUST omit it. An edit call uses `item/fileChange/requestApproval`. A workspace trust prompt reuses `item/commandExecution/requestApproval`. It sets `cwd` to the workspace path. It sets `command` to the server commands and env, joined by newlines. It sets `reason` to the full workspace prompt. The request `id` is the approval request id of the journal. `itemId` is the tool call id, empty for workspace trust.

The server MUST send `item/fileChange/patchUpdated` for the item before an edit approval request. Its `changes` carry the unified diff and the line counts of each file that the call would change. A file over the diff limit has `diffOmitted` set and no counts. Supported languages also include an optional `astSummary` object with symbol deltas (`added`, `removed`, `signature`), imports, calls, and `collapseBody`.

Decisions `accept`, `acceptForSession`, `decline`, and `cancel` map to the host replies. The decision `approved` maps to accept, `approved_for_session` maps to acceptForSession, and `abort` maps to cancel. An object decision MUST count as `accept`. Other values MUST count as `decline`. When the approval resolves, every subscriber receives `serverRequest/resolved {threadId, requestId, resolution}` and the server cancels its pending request. A resolved approval MUST report `answered` for an accept and `declined` for a decline. A cancel by the user MUST report `cancelled`, and a cancel that an interrupt caused MUST report `interrupted`. Any other close MUST report `declined`. When a client fails to answer and it is the last subscriber, the server MUST decline. A client MUST handle each server request on its own task. An open prompt MUST NOT block notification delivery. A client MUST cancel that task when the matching `serverRequest/resolved` arrives.

The server sends `item/tool/requestUserInput` for an `ask` call. The request `id` is a question request id that the host generates, and the host does not journal it. `itemId` is the call id. Question ids are `q1` to `q4` by position. Each question MAY carry the extensions `multiSelect` and `preview`. A client that ignores them still works. The server MUST replay an open question to a window that subscribes later, under the same request id. The server MUST count a resubscribed window as refused when that window refused the question before the host closed it as slow.

A client requests structured asks with `initialize.capabilities.structuredAsk: true`, independently of native delivery.
Each successful `initialize` replaces this choice. Omitting the capability disables structured asks.
For model asks on that connection, use the [structured offer and reply](ask.md#offer-and-reply).
The server MUST NOT send unsupported questions to basic clients. It counts those clients as unable to answer.

For basic requests, a client MUST answer with `answers` that maps each question id to an object containing an `answers` list of strings.
For example, `{"answers":{"q1":{"answers":["chosen value"]}}}` answers the first question.
An answer equal to an exact offered option label is that option. Any other string is typed text.

An otherwise structurally valid answer result MUST satisfy [Ask tool](ask.md) and [Input text](input-text.md) before resolving the host question.
The transport MUST validate a typed answer response before removing its pending response waiter.
A structurally valid response with invalid answer text MUST leave that waiter and the host question pending.
The original request id, deadline, and subscriber set MUST remain unchanged.
The server MUST NOT send a JSON-RPC error response to an answer response.
A basic request retains the unreadable-answer failure for a wrong answer shape.
For a malformed structured answer, the server MUST warn only the sender and keep the waiter open.
Client error responses retain their existing handling.

For an answer correction, the server MUST send `warning` with `threadId`, `message`, `requestId`, `reason`, and `field` only to the answering connection.
The last three members are optional extensions for other warning uses.
All five members are strings. The `requestId` MUST name the same pending `item/tool/requestUserInput` request.
The field MUST identify the invalid answer without exposing its text.
For basic requests the field has the form `answers.<questionId>.answers[<index>]`, such as `answers.q1.answers[0]`. The index counts from zero.
An exact offered option label skips text validation only on a basic request.
A structured correction uses the invalid field path, such as `answers.q1.text`, `answers.q1.optionNotes.o2` or `answers`.
For text errors, the `reason` MUST follow the input-text contract above and the `message` MUST be `invalid text: <field>: <reason>`.
For invalid structured answer combinations, use `reason: "invalid_answer"` with a correction message instead of the text error format.
This warning MUST NOT carry `serverRequest/resolved` or create a journal event.

First-party clients MUST retain the draft and question card until `serverRequest/resolved`, including after sending an answer.
That notification reports an outcome without identifying the winning client or acknowledging a particular submitted value.
Clients MUST NOT infer that their response won from a matching resolution, local enqueue completion, or transport write completion.
If a client displays its submitted values, it MUST label them as local submissions and keep them distinct from authoritative recorded results.
A later resolution MUST NOT promote those local values to an accepted answer or add a question journal event.
On a correction warning, they MUST show the field error and permit a corrected response with the same request id.
Their typed question lifecycle MUST retain the response sender after the first send and support later corrections while the question remains pending.
The current one-response request callback path MUST migrate to that lifecycle for user-input questions.
Each later response MUST follow a matching correction warning and use the original request id.
The client MUST stop accepting corrections when `serverRequest/resolved` closes that lifecycle.
A warning for an already resolved request MUST NOT reopen its card.
Concurrent valid answers and the original timeout retain their existing first-winner rules.
An older client MAY lack a correction interface if it discarded its draft or response sender after replying.
Its text-validation failure MUST NOT resolve the host question.
The existing last-subscriber, interruption, and timeout rules remain unchanged.
Reconnecting or reopening MUST NOT be promised as recovery, because losing the last subscriber can resolve the question.
The server MUST NOT accept invalid answer text to preserve that older behavior.

The transport validates a typed response before its response dispatcher consumes the waiter.
`rpc.Conn.CallIDChecked` keeps the waiter, the request id, and the original deadline after a rejected answer.
`rpc.Conn.CallIDChecked` runs that validation before it removes the waiter. It adds no request method or question id scheme.
The warning reaches only the connection whose response failed the check.
`rpc.ClientResponder` gives a client request handler that retained sender.
A handler that answers through it returns `rpc.ErrResponded`, and the connection then sends nothing more for that request.
The handler's context ends when `serverRequest/resolved` names its request.
A client that dials with `rpc.WithOrderedRequests` gets its messages in arrival order. Its dispatch loop waits until the request handler calls `rpc.Delivered` or returns, and then it dispatches the next message. A handler on such a client MUST call `rpc.Delivered` before it waits for a person.
When the server closes the connection, a pending call with a buffered response receives that response. Every other pending call of the client fails at once. The client delivers each message that it read before `Done` closes.

A client MUST answer `{"answers": {}}` to dismiss the questions. Any other error response MUST mean that the window cannot answer.

The server MUST decline a question with the no-client result when every attached window cannot answer. The first valid answer to an open question before its deadline MUST decide it. Every subscriber receives `serverRequest/resolved` with a `resolution` of `answered`, `cancelled`, `interrupted`, `timedOut` or `declined`. A question still open at the five-minute deadline MUST report `timedOut`, even if the timer callback has not run.

On timeout, only the model's `ask` tool MAY use the original offer's [explicit recommendations](ask.md#results).
An unmarked choice or boolean question yields no answer. Neither the first option nor Yes is an implicit default.
A timeout MUST NOT approve an action, grant permission or select a sandbox policy.
The server MUST NOT include private questions, answers, notes or defaults in `serverRequest/resolved`, tool disclosure or the journal.

The sandbox choice uses `item/tool/requestUserInput` with the header `Sandbox`, the options `Accept` and `Dangerously accept`, and no Other row. The server sends a `warning` notification before the question. A cancelled question MUST decline the command, and the next command MUST ask again. After a choice is journaled, the server MUST send `dalgona/sandbox/chosen` with `threadId`, `cause`, and `choice`. `choice` is `accept` or `dangerouslyAccept`. For `Accept`, the notification MUST follow the answer to the approval request of the same call. For `Dangerously accept`, the notification MUST follow the answer to the sandbox question.

## Notifications and items

`waitingOnUserInput` is an active flag that the server sets while a question is open. It carries no journal event.

Each connection subscribes to every thread that it starts, resumes, or changes. The server translates journal events and stream deltas:

`thread/status/changed` carries the extension member `seq`: the journal sequence number of the event that changed the status. A status without a journal event MUST carry the larger of the latest applied journal `seq` and the last sent `seq` plus one. The client rule is defined in [Client guarantees](#client-guarantees).

Turn objects carry `startedAt` and `completedAt` as Unix seconds, and `durationMs` in milliseconds on `turn/completed`. A `commandExecution`, `mcpToolCall`, or `dynamicToolCall` item MUST carry `durationMs` when the journal holds both of its times. The server computes each duration from the journal times `started_at` and `completed_at`, so a replay shows the same values as the live stream.

| Source | Notification |
|---|---|
| `turn.started` | `turn/started`, `thread/status/changed` active |
| `turn.completed` | `error` when the turn failed, `turn/completed`, `thread/status/changed` idle |
| `turn.judged` | `dalgona/turn/judged {threadId, turnId, verdict, summary, paths, by, fallback?, judges?}`, live only. `by` names the answering model. `fallback` names the primary model and its failure. |
| `turn.effort` | `dalgona/turn/effort {threadId, turnId, effort, auto?}`, live only. `threadId`, `turnId` and `effort` MUST be present. `auto` MUST be true for automatic picks and absent otherwise. Empty `effort` is authoritative. |
| `user.message` | `item/started` and `item/completed` with a `userMessage`. The server MUST echo each image of a user message as an `image` input item. The echoed image item MUST NOT carry image bytes. The echoed image item MUST name the blob with the `dalgona-blob:` prefix. A native item header carries image entries of more than 4096 bytes as a `content` reference. See [Native protocol](../../dalgona/spec/native-protocol.md#r05-bounded-history-and-atomic-subscription). |
| text delta | `item/started` once, then `item/agentMessage/delta` |
| reasoning delta | `item/started` once, then `item/reasoning/textDelta` for item `<item>-reasoning` |
| `assistant.message` | `item/completed` for the `agentMessage` and the `reasoning` item, `thread/tokenUsage/updated` |
| `approval.requested` | `item/started` for the call when it is not started and the journal knows its tool name, `thread/status/changed` with `waitingOnApproval`. A nested call whose tool name is not journaled yet MUST get no item here. |
| `approval.resolved` | `serverRequest/resolved` |
| `tool.started` | `item/started` once per call. This opens a nested call whose name was unknown at approval time. |
| `tool.completed` | `item/completed`. For the `todo` tool, also `turn/plan/updated` |
| `tool.judged` | `dalgona/tool/judged {threadId, turnId, itemId, verdict, summary, paths, by, fallback?, judges?}`, live only. `by` names the answering model. `fallback` names the primary model and its failure. `judges` holds `{part, by, fallback?}` for each part of a split unit. |
| `compaction` with method `clear` | `thread/tokenUsage/updated` with `estimatedContextTokens: 0`. The server MUST NOT emit a `contextCompaction` item. |
| Other `compaction` events | `contextCompaction` item, and `thread/tokenUsage/updated` with `estimatedContextTokens` |
| `model.retry` | `error` with `willRetry: true` |
| `thread.named` | `thread/name/updated` |
| `thread.archived` | `thread/archived` or `thread/unarchived` |
| `branch` | `thread/reverted` |
| `child.spawned` | `dalgona/thread/childSpawned {threadId, childId, cwd}` |
| `advisor.note` | a completed `dynamicToolCall` item with tool `advisor`, and `dalgona/advisor/note {threadId, advisor, severity, note, delivery}` |
| topology change | `dalgona/topology/updated {threadId, recipe?, activeCount, doneCount, failedCount, d2Source, nodes, edges}`, flat payload only. |

The effort notification MUST follow successful request resolution, not `turn/started`. The server MUST ignore an effort event for a different turn. The first resolution MUST notify, including an empty effort. Unchanged resolutions in later rounds MUST NOT notify again. Turn start and completion MUST clear the resolved effort.

An approval request MUST NOT start the execution clock or admit command output.
Command deltas MUST contain complete UTF-8 scalars and belong to a running call.
A prepared call MUST replace its proposed arguments, including any deferred reference.
Replay MUST include a declined nested call exactly once even when no start was sent.
Each call ID MUST produce one completion per turn. A later turn MAY reuse that ID.
A private question MUST NOT expose arguments, answers or spill references through tool details.

The tool class sets the item kind. Class `exec` gives `commandExecution`. Class `edit` gives `fileChange` with one change per file. Class `remote` gives `mcpToolCall` with the tool name `<server>__<tool>` after the MCP name rule. Any other tool gives `dynamicToolCall`. A call that completes without a start, with a `decline` or `cancel` decision, has status `declined` for `commandExecution` and `fileChange`. For other kinds, that call has status `failed`. Its output is the decline reason.

A declined `fileChange` MUST report empty `changes` and the decision reason in `aggregatedOutput`. When the call identifies targets, `arguments.paths` MUST list only their masked paths in proposal order. The item MUST NOT include patch contents.

The server MUST mask file change paths in replies, notifications, approval reasons, diff headers, undo results and errors.

A tool spec carries a `Serial` flag. A call to a tool with `Serial` set MUST run alone, never in a batch with another call. The tools `todo`, `ask`, and `yield` set `Serial`. A tool that leaves `Serial` unset MAY run in a batch with adjacent read-class calls.

A file change carries a unified diff of its journaled pre-image and post-image, with three lines of context. `additions` and `deletions` count the added and removed lines. A file without a pre-image is `add`. A file without a post-image is `delete`.

A file change MUST set `diffOmitted` to `true` when either image is over 1 MiB. It MUST also do so when an image has a digest but no blob, or when its blob cannot be loaded. An update record written before post blobs existed has a post digest and no post blob. Such a change MUST have an empty `diff` and no counts.

`commandExecution`, `mcpToolCall`, and `dynamicToolCall` items MUST carry `outputSpill` when their output is spilled. `outputSpill` MUST hold `path`, `bytes`, and `sha256`, and the client MUST read the rest of the output with `dalgona/item/output/read`. A page MUST hold at most 1 MiB of source bytes, and it MUST end at a line break when one lies in its window. Without a line break, a page MUST end at a UTF-8 rune start, or at the byte limit if none exists.

When a subscription closes because the subscriber was slow, the server MUST subscribe again and replay the missed events from the journal in sequence order. An event with a sequence number at or below the last delivered one MUST NOT be sent twice. A native connection is the exception. When its subscription closes because the subscriber was slow, the server MUST close the connection and MUST NOT subscribe again. The client recovers when it connects again and opens history again. See [Native protocol](../../dalgona/spec/native-protocol.md#r04-one-ordered-delivery-stream).

A `userMessage` item MUST carry `keywords` when its prompt fired notices. Each entry MUST hold the match that `dalgona/keywords/match` returns for that prompt, with its `byteRange` into the item text. The server MUST match keywords without checking required tools until the thread has resolved its tools.

## Clients

`dal` and `dalgona` share one command line (`internal/dal/app` `RunCLI`):

- `-p <prompt>` runs one turn and exits.
  Without `--json`, it prints the agent messages of the turn.
  With `--json`, it writes completed items and a final result as JSONL to stdout.
  Each line carries `schemaVersion:1`, `type`, and `thread`.
  Item lines also carry `turn` and the original masked `item` object.
  Result lines also carry `status` and `stop_reason`.
  `stop_reason` is `stop` for a completed turn.
  It is the turn error for a failed turn.
  It is `interrupted` for an interrupted turn.
  The exit code is 0 only for a completed turn.
  An output failure stops further output and submission.
- On SIGINT or SIGTERM, `dal` MUST interrupt the running turn and close the thread journal before exiting.
  Interactive `dal` MUST restore the terminal and exit with status 0 on successful shutdown.
  `dal -p` MUST exit with status 1 for an interrupted turn.
- Headless runs read non-terminal stdin to EOF before submission.
  Stdin has no read deadline and accepts at most 1048576 bytes.
  Use `</dev/null` or `ssh -n` to avoid unintended stdin input.
  The client MUST reject malformed UTF-8 before submission, replacing the previous U+FFFD repair behavior.
  It MUST also reject NUL before submission.
  Either refusal prints `invalid text: stdin: <reason>; pipe UTF-8 text without NUL`, exits 1, and dials no daemon.
  This is an explicit compatibility tightening under [Input text](input-text.md).
  The existing headless adapter removes trailing CR and LF characters as a documented CLI convenience.
  That transformation MUST NOT apply to GUI, TUI, web, or direct daemon text inputs.
  Internal line endings and other accepted scalar values MUST remain unchanged.
  Nonempty stdin precedes a nonempty prompt with two newlines between them.
  Empty stdin leaves the prompt unchanged.
  Stdin alone supplies an empty prompt.
- `--resume <id>` and `-c` select a thread.
  With no prompt or stdin, headless mode waits for recovery without starting another turn.
  Without either selector, `-p` requires a prompt or piped input.
- `-m`, `--preset <name>`, `--approval auto|ask|yolo`, and `--sandbox read-only|workspace-write|off` apply to a new thread. `-C <dir>` changes the working directory first.
- `--gate <command>` forwards a post-turn verification command on `thread/start` and exits non-zero when it fails.
- `--worktree` starts the turn in a detached git worktree under `.outline/worktree`.
- In `-p` mode the client declines every approval request and refuses every question, so the model receives `declined: no client could answer this question`.
- `login [provider] [--device-auth]`, `logout <provider>`, `models`, and `export [--format markdown|json|context] <thread-id>` complete without the TUI. The `context` format needs the daemon. `login` without a provider lists the providers.

`app.TUIOptions.OnStatus` MUST receive `app.Status` values that `cmd/internal/tuiwire` converts from `tui.Status`. `internal/dal/app` MUST NOT import `internal/dal/tui`, so command entry points set `CLIEnv.TUI`.
