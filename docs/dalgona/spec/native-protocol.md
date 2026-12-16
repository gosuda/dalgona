# Native client protocol

This document specifies required extensions for the Gio client. Naming an extension here does not establish its implementation.
The source baseline is `2c036c60b379e7718255a23ebd2c5079d76ec50c`.

The existing [core protocol](../../dal/spec/protocol.md) remains authoritative for unchanged methods.
Native extensions use that JSON-RPC connection and its bidirectional requests.
There is no separate HTTP API or desktop SDK.

Read [architecture](native-architecture.md), [components](native-components.md), [documents](native-documents.md), and [platform behavior](native-platform.md) alongside this contract.
All required capability families are release gates.

## R01. Existing method mapping

The methods below exist at the baseline unless explicitly marked as new.
The native client MUST preserve their semantics rather than infer behavior from a similar method name.

| User operation | Existing method | Material constraint |
| --- | --- | --- |
| Initialize | `initialize` | A negotiated reply adds the `dalgonaNative` member from R03. |
| New thread | `thread/start` | Model, working directory, approval, and sandbox retain core validation. |
| Resume thread | `thread/resume` | Native callers send `excludeTurns:true` before opening paged history. |
| Read thread | `thread/read` | Native callers send `includeTurns:false` and obtain content through R05. |
| List threads | `thread/list` | Decimal offset cursors can overlap after concurrent updates. |
| Page turns | `thread/turns/list` | `summary` equals `full`. Transfer pagination does not prove bounded journal reads. |
| Rename | `thread/name/set` | Uses the thread identifier. |
| Archive or restore | `thread/archive`, `thread/unarchive` | Archive can invoke destructive runner cleanup. |
| Compact | `thread/compact/start` | Runs the existing compaction operation. |
| Clear context | `thread/clear` (new) | Requires an idle thread. Resets model context without changing the thread ID, settings, or visible history. |
| Revert or fork | `thread/revert`, `thread/fork` | Requires an idle thread. |
| Inspect or select branch | `dalgona/thread/tree`, `dalgona/thread/leaf/set` | Leaf changes require an idle thread. |
| Send prompt | `turn/start` | Requires an idle thread. |
| Steer running work | `turn/steer` | Send `expectedTurnId`. The server checks it atomically. |
| Interrupt | `turn/interrupt` | Targets the exact thread and turn. |
| Review | `review/start` | Supports existing target variants and inline delivery only. |
| Models | `model/list` | Qualified identifiers and `inputModalities` control selection and attachments. |
| Settings | `config/read`, `dalgona/settings/read` | These expose defined settings, not arbitrary configuration files. |
| Write settings | `config/value/write`, `config/batchWrite` | Batch writes are atomic and support `expectedVersion`. |
| Authentication | `dalgona/auth/providers`, `dalgona/auth/start`, `dalgona/auth/submit`, `dalgona/auth/status`, `dalgona/auth/cancel`, `dalgona/auth/logout` | Built-in auth transaction family specified in R09. Provider completions also emit `dalgona/auth/completed`. |
| Skills | `skills/list` | Reads backend skills. |
| MCP state | `mcpServerStatus/list` | `threadId` selects workspace state. Unstarted servers are absent. |
| Execute command | `command/exec` | No thread or PTY. Output is merged and unmasked. |
| Stop command | `command/exec/terminate` | Signals an existing connection-owned process. |
| Keywords | `dalgona/keywords/list`, `dalgona/keywords/match` | Match input is limited to 64 KiB. |
| Search threads | `dalgona/thread/search` | Uses the repairable journal mirror. |
| Advisors | `dalgona/advisor/status`, `dalgona/advisor/set`, `dalgona/advisor/reset` | Retains backend review and enablement rules. |
| Mail | `dalgona/mail/status`, `dalgona/mail/set` | Reads and sets run-on-mail through the postbox. `set` returns the new status. |
| Legacy spilled output | `dalgona/item/output/read` | Reads the journal and resolves by item ID without a turn-scoped snapshot. Native readers use R05. |
| Host file search | `fuzzyFileSearch` | Does not become runner-aware through a GUI label. |
| Daemon identity | `dalgona/daemon/identity` | Exists before initialization. Current identity lacks a native instance identifier. |
| Explicit retirement | `dalgona/daemon/retire` | Stops the shared daemon. |
| Thread box pull | `dalgona/remote/pull` | Product extension returns `{exitCode, output}`. |
| Runner cleanup | `dalgona/remote/gc` | Product extension returns `{exitCode, output}`. |

Core registration lives in [server.go](../../../internal/dal/rpcserver/server.go).
Product remote methods are registered in [internal/dalgona/daemon/remote_native.go](../../../internal/dalgona/daemon/remote_native.go).
They are existing product extensions even though the core method table omits them.

The native file panel MUST use the new workspace methods.
The terminal MUST use the new terminal methods.
Neither panel may fall back to host `command/exec` for a remote thread.

## R02. Common types and limits

All members use camelCase. Required members cannot be null.
An omitted optional member differs from an empty value where the field contract says so.
Unknown response members remain ignorable under the core compatibility policy.
The authenticated connection supplies endpoint scope. `EndpointID` MUST NOT become a redundant wire routing member.
Client indexes for wire identifiers and content references MUST include their owning `EndpointID`.

Every text field MUST follow [Input text](../../dal/spec/input-text.md), including exact preservation and validation before effects.
Byte offsets MUST identify their original source and revision. They MUST NOT be interpreted as runes, UTF-16 units, or grapheme counts.
Field-specific path and credential grammars remain authoritative.
Shared text-policy failures use the core text error contract before mutation reservation or external work.
Method-specific grammars retain their declared parameter errors.

| Type | Wire contract |
| --- | --- |
| `Id` | Opaque nonempty UTF-8 string, at most 128 bytes. |
| `Handle` | At least 128 random bits encoded as unpadded base64url, at most 128 bytes. |
| `Revision` | Opaque nonempty string, at most 128 bytes. Equality is its only client operation. A file revision MUST change when the file content changes, whatever the file size and the time stamps. |
| `Offset` | Decimal string representing an unsigned 64-bit byte offset. |
| `Ordinal` | Decimal string representing an unsigned 64-bit event position. |
| `OperationId` | UUIDv7 with its creation timestamp. |
| `Timestamp` | UTC RFC3339 with millisecond precision. |
| `Digest` | Lowercase SHA-256 encoded as 64 hexadecimal characters. |
| `RelativePath` | UTF-8 path relative to a granted root, at most 4096 bytes. |
| `ErrorData` | `{kind, operationId?, stage?, currentRevision?, retryAfterMs?}`. |
| `Mutation` | An operation requiring a durable reservation before its external effect. |

Offsets and ordinals use strings to avoid JavaScript integer precision loss in the shared protocol.
Relative paths use `/` separators on every platform.
They reject absolute forms, drive prefixes, NUL, empty interior components, `.` components, and `..` components.
The empty path denotes the granted root only for read operations.

| Budget | Required value |
| --- | --- |
| Existing JSONL frame | At most 16 MiB, including the terminating newline. |
| Ordinary native result | At most 2 MiB encoded JSON, unless explicitly specified. |
| Native event envelope | At most 256 KiB encoded JSON. |
| Native item header | At most 64 KiB encoded JSON. |
| Inline text delta | At most 64 KiB UTF-8, also within the event envelope limit. |
| Live content metadata | At most 4096 references and 4 MiB per connection. |
| Pending client mutations | 64 per endpoint. |
| Native thread subscriptions | 8 per connection. |
| Snapshot handles | 8 per connection and 64 per daemon. |
| Workspace handles | 8 per connection. |
| Workspace watches | 32 per connection. |
| PTY sessions | 4 per connection and 16 per daemon. |
| Authentication transactions | 4 per connection, with one transaction per credential target. |
| Diagnostic output | 1000 rows and 1 MiB encoded JSON. |

Byte limits apply after decoding unless a row explicitly says encoded JSON.
Base64 transfer budgets MUST account for expansion and envelope overhead.
The existing 16 MiB raw filesystem allowance is not a safe 16 MiB JSONL payload.

Every collection MUST have a count and byte bound.
Oversized required state returns `limit_exceeded` without a partially successful mutation.
The daemon MUST NOT silently discard security decisions, transcript content, or final process status.

## R03. Native capability negotiation

The GUI sends this addition inside `initialize.params.capabilities`:

```json
{"dalgonaNative":{"version":1,"delivery":"ordered-v1"}}
```

The GUI MUST also request `structuredAsk: true` in that same capabilities object for structured model questions.

Successful negotiation adds `dalgonaNative` to the initialization result.
It contains `{version:1, delivery:"ordered-v1", daemonInstanceId, streamId}`.
Both identifiers are fresh after daemon restart. The stream identifier is fresh for every connection.

The new `dalgona/capabilities/read {}` method returns:

```json
{
  "version": 1,
  "daemonInstanceId": "opaque-instance",
  "backendBuild": "0123456789abcdef",
  "platform": {"os":"linux","arch":"amd64","pathStyle":"posix"},
  "features": {
    "orderedEvents":1,
    "requestCancellation":1,
    "history":1,
    "mutationReceipts":1,
    "imageRead":1,
    "threadUnsubscribe":1,
    "auth":1,
    "mcpConfig":1,
    "workspace":1,
    "terminal":1,
    "runnerManagement":1,
    "diagnostics":1,
    "failureRecords":1,
    "reporting":1
  },
  "receiptMethods": [],
  "terminalCheckpointVersion":1,
  "limits": {
    "frameBytes":16777216,
    "resultBytes":2097152,
    "subscriptions":8,
    "snapshotHandles":8,
    "workspaceHandles":8,
    "terminalSessions":4
  }
}
```

`receiptMethods` MUST list every mutation covered by R07. The empty array above shows shape only.
`backendBuild` is the same build identity that `dalgona/daemon/identity` reports: the first 16 hexadecimal characters of the SHA-256 of the daemon executable.
`requestCancellation:1` enables standard `$/cancelRequest` notifications for cancelable requests.
`mcpConfig:1` includes the inventory-version and runtime-source extension in R10.
`workspace:1` includes explicit workspace release. `terminal:1` includes resize replay, final-output retention, and attachment detach.
All listed feature versions are required for the complete native release.
A missing feature or unsupported checkpoint version makes that endpoint incompatible.
The GUI MUST mark only that endpoint incompatible and offer its backend update. Other endpoint sessions MUST stay unchanged.

Negotiation applies to one connection only.
Clients that omit the native capability retain existing notifications, response schemas, and basic-question behavior.
Structured question delivery is independent of native event envelopes.
The implementation MUST add native decoding to the shared wire owner.
It MUST NOT require a second parallel connection for new features.

## R04. One ordered delivery stream

Each endpoint connection generation owns one ordered delivery stream.
Streams on different endpoints MUST have independent stream identifiers and ordinal sequences.
Equal ordinals on different endpoints MUST NOT identify the same event.
The client MUST demultiplex streams by `EndpointID` before applying connection generation and stream identity.

An opted-in connection receives thread notifications only through `dalgona/event`.
It MUST NOT also receive their legacy unwrapped copies.
Non-thread lifecycle responses remain ordinary JSON-RPC responses.

The `dalgona/turn/effort` notification carries `{threadId, turnId, effort, auto?}`.
An omitted `auto` means false and an empty `effort` means no level.
Only a report for the active turn of the matching endpoint and thread MAY change its displayed effort.
Starting a different turn MUST clear the previous pick.

The event parameters are:

```json
{
  "streamId":"opaque-stream",
  "firstOrdinal":"41",
  "lastOrdinal":"41",
  "threadId":"thread-id",
  "method":"item/agentMessage/delta",
  "params":{"threadId":"thread-id","turnId":"turn-id","itemId":"item-id","delta":"text"}
}
```

The daemon assigns increasing ordinals through one connection dispatcher.
Ordinals cover all subscribed thread notifications and thread-scoped server requests.
No ordinal is reused within a stream.
Client responses do not allocate server ordinals.

Native server requests use the negotiated JSON-RPC method `dalgona/request` with the original JSON-RPC identifier.
Parameters are `{method, details, dalgonaEvent:{streamId, ordinal, threadId}}`.
`method` names the original approval, question, or workspace-permission request.
`details` is `{requestId, total, digest}` for the immutable original parameter JSON.
This header is at most 4096 bytes.
The session worker processes request headers in the same ordinal order as notifications.
It fetches the original parameters through R06 before enabling user decisions.
Its response still answers the original identifier with the original response schema.
Legacy clients retain the unwrapped original server request.

Native item-bearing events use the same `ItemHeader` type as history pages.
This includes `item/started`, `item/completed`, catch-up, and replay delivery.
An item header contains `{id, type, itemRevision, metadata, contents}`.
Bulk text, reasoning, arguments, patches, and output use the content references defined in R05.
Completion atomically replaces the provisional item version with its authoritative header and content references.
It MUST NOT append completed text to the already received deltas.

Native projection MUST preserve journal blob and spill descriptors before legacy text or argument hydration occurs.
Wrapping a fully materialized legacy `Item` after loading its blob is insufficient.
The native path MUST NOT construct or serialize the complete referenced body to emit its header.
Legacy clients retain their existing item representation.

Every native event obeys the encoded envelope limit, including non-item events.
An otherwise oversized parameter object uses `paramsContent` instead of `params`.
`paramsContent` is one R05 content reference with `field:"params"` and `encoding:"json"`.
The two members are mutually exclusive.
The referenced parameter object is immutable at that event ordinal.
It uses bounded metadata and nested content references wherever its normal projection contains bulk item fields.
The referenced body is `{metadata, contents}`.
`metadata` holds each parameter member that stays inside the R05 metadata limits.
`contents` holds one live content reference for each bulk member, named by that member.
The reader materializes bounded headers and pages document fields instead of reconstructing an unbounded event in the mailbox.

The projection splits oversized incoming text deltas before assigning native ordinals.
Splits preserve UTF-8 character boundaries and exact text order.
They MAY split an extended grapheme cluster between deltas.
The client MUST retain source text and resegment the affected tail before layout or editing.
Delta boundaries MUST NOT create artificial caret stops, replacement characters, or duplicate content.
Each resulting event receives its own ordinal.
Only consecutive text deltas for the same item and field may share one envelope.
Its ordinal range MUST cover exactly the merged consecutive messages.
Unlike legacy coalescing, native coalescing MUST NOT cross an intervening decision or unrelated event.
Coalescing stops before either the delta byte limit or encoded envelope limit would be exceeded.
Opening or replacing a history snapshot inserts a coalescing barrier in the same dispatcher.
The dispatcher finishes its pending envelope before selecting that snapshot's cut.
No queued or emitted envelope may satisfy `firstOrdinal <= cutOrdinal < lastOrdinal` for that cut.
This is an internal ordering boundary, not another wire event or journal record.
The client applies the concatenated text once and advances to `lastOrdinal`.

A gap, overlap, wrong stream identifier, or impossible range invalidates the live projection.
The GUI MUST reconnect only that endpoint and obtain a new snapshot without guessing missing text or continuing from `thread/status/changed.seq`. Other endpoint streams MUST continue without interruption.

The native stream uses a fresh connection ordinal, not a durable journal cursor. `thread/status/changed.seq` retains its existing status-only meaning. Reconnect always establishes a new stream and authoritative snapshot without requesting replay by an old ordinal.
A full queue closes the connection.
The session worker MUST treat this closure as recoverable state loss with uncertain dispatched mutations.

## R05. Bounded history and atomic subscription

Native `thread/resume` MUST send `excludeTurns:true`.
Native `thread/read` MUST send `includeTurns:false`.
After `history:1` negotiation, start and fork responses and `thread/started` notifications MUST contain `turns:[]`.
They retain effective settings, usage, sandbox fallback, and all required thread metadata.
This bounded native bootstrap MUST avoid replaying or serializing the complete conversation before opening history.
Paged history is the native path for existing conversation content.
Legacy clients retain their existing response and notification behavior.

The following methods are new:

| Method | Parameters | Result |
| --- | --- | --- |
| `dalgona/history/open` | `{threadId, replaceHistoryId?}` | `HistorySnapshot`. |
| `dalgona/history/page` | `{historyId, cursor?, direction?, limit?}` | `{turns, nextCursor?, previousCursor?, pathRevision}`. |
| `dalgona/history/content/read` | `{source, contentId, offset?, limit?}` | `{dataBase64, offset, next, total, digest}`. |
| `dalgona/history/close` | `{historyId}` | `{closed:true}`. |

`HistorySnapshot` contains `{historyId, thread, pathRevision, streamId, cutOrdinal, activeTurnId?, reasoningEffort?, turnEffort?, turnEffortAuto?, pendingRequests, newestCursor, oldestCursor, expiresAt}`.
In `thread/start`, `thread/resume`, and `HistorySnapshot`, `reasoningEffort` is the configured value, including `auto`.
The client MUST seed the running turn's display from `turnEffort` and `turnEffortAuto` without saving the pick as configuration.
The snapshot's effort fields MUST describe the same cut as `activeTurnId` and supersede earlier bootstrap values.
A history snapshot MUST NOT overwrite a successful thread role write made after its cut, even if the write restores the previous value.
`thread` uses the existing thread metadata without the unbounded `turns` member.
`pendingRequests` contains at most 64 unresolved decision headers, bounded to 256 KiB total.
Each header contains `{requestId, method, details:{total, digest}}`.
Full commands, diffs, permission scopes, and question text remain in authorized immutable detail references.
The snapshot MUST NOT truncate an approval diff or omit a valid decision to meet its header budget.

Opening a snapshot MUST atomically register the subscription and capture its projection cut.
The snapshot contains all durable state and accumulated active-item content at that cut.
For a new subscription, the server captures the journal head and the active item prefixes at the same barrier.
Subsequent delivery contains all changes after the cut.
The server MUST NOT reconstruct this cut from status sequence numbers.

The connection dispatcher MUST apply all earlier source events to the projection and finish pending coalescing before freezing the snapshot.
Its `cutOrdinal` is the last ordinal assigned before the barrier, or `"0"` when none exists.
The immutable snapshot MUST be captured before later events can update that projection.
This rule applies to both initial history opens and replacement snapshots.

The session worker buffers events while the open response is pending.
It MUST preserve received envelope boundaries until the pending snapshot cut is known.
Client-side coalescing MUST NOT merge envelopes across a pending or established snapshot cut.
The worker validates connection-wide ordinal continuity before applying each thread's cut filter.
After applying the snapshot, it discards this thread's envelopes whose `lastOrdinal <= cutOrdinal`.
It applies envelopes whose `firstOrdinal > cutOrdinal` in stream order.
A straddling envelope violates R04 and requires a new connection and snapshot without applying any guessed text suffix.
Other thread projections retain their own cuts while sharing the connection ordinal sequence.
For pending requests, discarding duplicate presentation MUST preserve the original transport responder.
The request identifier attaches that responder to the decision already represented by the snapshot.

Opening history on an already subscribed thread replaces that thread's projection cut without adding another subscription.
Existing start and resume methods continue subscribing under their core semantics.
The native client still opens history before presenting a reconciled transcript.

Each snapshot freezes the active path revision and visible item versions.
Later appends, edits, forks, and compactions do not change its pages.
Live events update the current projection separately.
The client MUST show unseen appended items without inserting them into an older frozen page.
Changing branches opens a new snapshot and releases the previous handle.

`replaceHistoryId` requests an atomic replacement within the old snapshot's existing slot.
The server validates that the old handle belongs to this connection and thread.
It captures and validates the replacement before publishing the new handle and retiring the old handle.
Failure leaves the old snapshot and subscription intact.
If the old handle is expired, the replacement fails with `expired`.
The client MUST then open a new snapshot without `replaceHistoryId`.
Successful replacement changes no subscription count and requires no ninth snapshot slot when eight slots are occupied.
Both preparation and publication remain within the snapshot storage budgets.

The application holds a local snapshot lease for the complete duration of copy, Find, or export.
It MUST NOT request replacement of a handle held by such a consumer.
Active server reads also prevent retiring their handle until the reads finish or cancel.
Closing the handle prevents new reads immediately. Admitted reads keep their storage and capacity until they finish or cancel.
When the old snapshot is leased, a fresh snapshot requires a separate free slot.
If no slot exists, the server returns `limit_exceeded` without invalidating the old snapshot or evicting another thread.
The application shows that capacity failure and preserves the current view.
The application waits for the existing consumer or obtains an explicit cancellation decision before retrying.

`direction` is `older` or `newer`, with `older` as default.
`limit` counts turns, defaults to 20, and cannot exceed 100.
A page cannot exceed 1 MiB encoded JSON.
It MAY contain fewer turns to meet the byte budget.
A page continuation MUST preserve progress when one turn contains many items.

Each returned turn page includes `{turnId, turnRevision, firstItemIndex, nextItemIndex, itemsComplete, items}` alongside its turn metadata.
Indices are zero-based and `nextItemIndex` is exclusive.
`itemsComplete:true` means the final item of that frozen turn is included.
The first page of a turn has `firstItemIndex:0`.
Later pages MUST begin at the preceding `nextItemIndex` and retain the same turn revision.
The client appends by item position and identity instead of replacing an earlier partial turn.
It rejects gaps, conflicting repeated items, and revision changes within one snapshot.

Each turn includes its existing metadata and bounded item headers.
`ItemHeader` contains `{id, type, itemRevision, metadata, contents}`, identically in history pages and native live events.
`metadata` retains scalar identifiers, status, timestamps, and small typed fields from the core item schema.
Bulk text, reasoning, command arguments, patches, and outputs move into content references.
Each reference is `{source, contentId, field, encoding, total, digest}`.
`field` is the original item field name. `encoding` is `utf8`, `json`, or `binary`.
Images retain their indexed image metadata and use R08 for bytes.
A user message carries its text as the `text` reference.
The header keeps image entries of at most 4096 bytes of encoded JSON in its `content` metadata.
The header carries image entries of more than 4096 bytes as the `content` reference with `json` encoding.
A client MUST read that reference through the content-read method, as it reads other content references.
Large image entries MUST NOT close the native stream.

`source` is the discriminated union `ContentSource`:

```json
{"kind":"snapshot","historyId":"snapshot-handle"}
{"kind":"live","streamId":"connection-stream"}
```

Snapshot references bind the frozen snapshot and item revision.
Live references bind the connection stream, subscribed thread, originating ordinal, source revision, byte length, and digest.
An item reference also binds its turn, item, and field.
Both source kinds identify immutable bytes.
A live reference MUST NOT follow later appends or silently resolve to the item's newer revision.
Only the single content-read method serves both kinds.

Output content references MUST include the complete masked logical output, including stored spill bytes beyond an inline preview.
Each reference binds endpoint, thread, turn, item, source revision, byte length, and immutable content digest.
The backend MUST resolve the exact spill through its journal index.
For a legacy runner spill, the backend MUST first capture bounded pages from the recorded path.
It MUST mask the capture and verify its full masked length and digest before admitting it as an immutable journal blob.
Once the blob exists, the backend MUST reuse it and read only the requested range.
A spilled output replaces the `outputSpill` descriptor with an `outputSpill` content reference to the complete output.
A journal blob reference carries the blob byte length as `total` and the blob name as `digest`.
Equal item identifiers in different turns MUST remain distinct.
Neither branch changes nor later output appends may redirect an existing reference to another spill or version.
A spilled-output read resolves only through the `Path`, `Bytes`, and `SHA-256` recorded in its own reference.
It MUST NOT resolve the latest spill by item or call identifier.
A size or digest mismatch fails the read instead of serving replaced bytes.
Ranges address the recorded bytes, and a range starting at the recorded length reads empty.

The native reader MUST NOT use legacy `dalgona/item/output/read` or expose a raw spill path.
Legacy clients retain that method's existing behavior.

An individual metadata string cannot exceed 4096 bytes.
An item header cannot exceed 64 KiB encoded JSON.
Larger variable content MUST become a content reference, not a truncated header.
The page cursor also encodes the continuation within a turn's item list.

Content reads default to 64 KiB and permit at most 256 KiB.
Offsets address the immutable referenced bytes, including UTF-8 bytes.
The decoder MUST tolerate UTF-8 sequences split between pages.
Zero-length content has `offset`, `next`, and `total` equal to `"0"`.

Cursors bind the snapshot, connection, thread, endpoint, and path revision.
Content identifiers also obey their selected source's ownership and lifetime.
They MUST NOT reveal an arbitrary file or blob address.
Foreign, malformed, or expired cursors fail before storage access.
Handles expire after five minutes without a successful history request.
Closing or disconnecting releases their resources immediately.
An actively displayed view refreshes its snapshot lease through a bounded page read before that deadline.

Live references expire after five idle minutes, unsubscribe, or connection closure.
A successful live content read renews that reference's idle lease.
Their metadata obeys the reference count and byte limits in R02.
Capacity pressure may expire the least recently used live reference when no read currently pins it.
When a read pins every live reference, a new live reference fails with `limit_exceeded`.
It MUST NOT discard the underlying journal content or invalidate a snapshot reference to that content.
An expired live reference returns `expired` without closing the healthy connection.
The client obtains a fresh snapshot containing the item and retries through its frozen source.
It MUST NOT reconnect repeatedly to refetch an oversized live event.

The server MUST use the existing immutable index or bounded reference metadata.
It MUST NOT add an unbounded registry of live items or retain one copied body per notification.
Live spill data shares the storage budgets below and remains pinned while an admitted read needs it.
The server discards transient spill data after its last reference and admitted read end.
An export that includes live items first obtains a frozen snapshot covering its selected scope.

The implementation MUST use a journal index and immutable content references for older turns.
Repeated pagination MUST NOT reread or refold the complete journal.
An active item uses a bounded accumulator with spill storage before a snapshot is exposed.
Its in-memory portion is at most 256 KiB per active item.
Snapshot-specific spill storage is capped at 256 MiB per thread and 1 GiB per daemon.
Capacity refusal leaves existing snapshots valid and returns `limit_exceeded`.

The daemon builds the turn index once for each snapshot.
Each active item keeps a bounded accumulator with spill storage.
The snapshot contains the accumulated partial text of each active item at its cut.
The implementation MUST keep these contracts while it advertises `history:1`.

Cancelling a history request releases its temporary scan and allocation work.
It does not interrupt the thread or invalidate a previously issued snapshot.

Find, selection, copy, and export MUST traverse the complete selected snapshot scope through these source references.
They MUST NOT silently restrict results to mounted UI pages.
The client streams content with bounded buffers and preserves matches across content-chunk boundaries.
An export writes a temporary destination and publishes it only after the complete requested scope is read.
Snapshot expiry during a read fails visibly and offers a fresh snapshot with explicit scope confirmation.
It MUST NOT combine bytes from different path revisions into one exported document.

## R06. Detachment and decisions

Implement the existing upstream method `thread/unsubscribe {threadId}`.
Its result is `{status:"unsubscribed"|"notSubscribed"|"notLoaded"}`.
The enums come from the vendored Codex [unsubscribe response](../../../internal/dal/rpc/testdata/codex-schema/v2/ThreadUnsubscribeResponse.json).
The daemon registers the handler.

Unsubscribe removes only this connection's thread subscription and history handles.
It does not archive the thread, destroy a runner, stop a terminal, or interrupt a turn.
Repeated unsubscribe is harmless and returns the appropriate status.
Unsubscribe withdraws the decision requests that this connection holds for that thread, on native and legacy connections.
A later answer from this connection to a withdrawn request has no effect.
The GUI MUST discard queued answers and correction results from a withdrawn subscription.
A new delivery on the same connection MAY reuse the request ID, but MUST NOT inherit the previous card's input.

Approvals retain the core server request schemas and first-answer-wins behavior.
Questions retain those schemas and the first-valid-answer rule in [Ask tool](../../dal/spec/ask.md).

Structured model questions require `structuredAsk: true` on the same connection, independently of native delivery.
Basic windows receive only ordinary choices and free text under [Ask tool](../../dal/spec/ask.md).
Unsupported windows MUST count as unable to answer rather than receiving unsupported structured questions.
Legacy host prompts retain their untimed basic reply format.

A structured countdown MUST use the offer's `expiresAt - serverTime` at receipt, less monotonic local elapsed time.
Each replay MUST restart from the remaining time supplied by that delivery's host-clock samples.
Only the host MUST decide expiry.
At local zero, the GUI MUST disable actions, retain the draft, and wait for the host instead of sending defaults or dismissing.
A response dispatched before local expiry MUST remain pending rather than being recalled or replaced by defaults.
A host timeout MAY use only explicit default picks or nonempty default text from the original offer.

Basic questions MUST answer with `answers` mapping question IDs to objects containing `answers` lists of exact labels and typed text.
Structured answers MUST use the option IDs, text, Other, per-question notes, and option notes defined by the original offer.
Basic label order MUST follow the offer and precede typed text.
Structured picks MUST be distinct and follow offer order.
A per-question skip MUST use an empty answer object and MAY include its separate note.
An empty answers object MUST dismiss the whole batch.
A structured answer batch MUST NOT bypass Review before Submit.
Dirty dismissal MUST request confirmation before sending that empty object.

The GUI MUST distinguish approval decisions from freeform user questions.
It MUST NOT answer a stale request after `serverRequest/resolved`.
The shared connection owner MUST cancel the matching request context when the resolved notification appears inside a native envelope.

Question text validation and correction warnings MUST follow the [core protocol](../../dal/spec/protocol.md#server-requests).
The typed question lifecycle MUST keep its response sender and draft after the first send until resolution.
A matching correction warning MUST permit another response under the same request ID and original deadline.
It MUST NOT create another question, consume the pending waiter, or add a journal event.
The shared connection owner MUST retain the response sender and private draft through this lifecycle.
Resolution of a structured question MUST report its outcome without identifying a winning client or local answer content.
Local submission MUST NOT become an authoritative result merely because resolution follows it.
Native envelope ordering MUST preserve each warning and resolution without reopening an already resolved card.

Reconciliation preserves pending request identifiers at the snapshot cut.
A request already represented by the snapshot MUST NOT create a second modal when its earlier delivery finishes.
Resolution removes the request by identity across every window.

If other subscribers remain, their decision requests remain active.
The last subscriber leaving can decline an approval or finish a question with no client.
The GUI MUST NOT promise that an unanswered question survives its sole connection closing.
The existing five-minute question timeout remains unchanged.

The new `dalgona/request/details/read {requestId, offset?, limit?}` reads the original server request parameters.
Its result is `{offset, next, total, digest, dataBase64}`.
The default limit is 64 KiB. The maximum is 256 KiB.
The request identifier is scoped to this authenticated connection and pending request.
Foreign identifiers fail before detail lookup.
Resolution or cancellation expires the reference and cancels unfinished reads.

Original parameters may occupy up to 16 MiB.
The backend stores immutable references or bounded spill data instead of embedding them in snapshots or dispatch mailboxes.
The GUI verifies total size, digest, original schema, and pending identity before enabling a response.
It renders large diff details through the virtualized document model.
It MUST NOT derive decision authority from a truncated preview.
Workspace permission requests use this same mechanism and appear in pending snapshots.

## R07. Mutation outcomes and exact errors

New externally effectful methods MUST use `operationId` unless a section specifies `dalgonaOperationId` or a stronger sequence. For example, `inputSeq` orders terminal writes within a writer lease.
Idempotent connection-owned cleanup is excluded.
That exclusion covers history close, unsubscribe, auth cancel, workspace unwatch, and upload abort.
It also covers workspace close and terminal attachment detach under R11 and R12.
Those calls release existing resources and never create a replacement effect.
Negotiated existing mutations accept `dalgonaOperationId`.
This member is legal only after `mutationReceipts:1` and exact method membership in `receiptMethods`.

Covered existing methods are `thread/start`, `thread/name/set`, `thread/archive`, `thread/unarchive`, `thread/compact/start`, `thread/revert`, and `thread/fork`.
They also include `turn/start`, `turn/steer`, `turn/interrupt`, `review/start`, `dalgona/thread/leaf/set`, the advisor mutations, and `dalgona/mail/set`.
Both config write methods and both remote management mutations are covered.
The new `thread/clear` method uses `dalgonaOperationId` under the same negotiation rules.
Native clients MUST NOT assume older backends honor an ignored operation identifier.

The server reserves an operation identifier and canonical parameter digest durably before dispatching its external effect.
The server receipt key remains scoped to the authenticated product home.
The client MUST mint each operation identifier as a new UUIDv7.
A client receipt and unknown-outcome index MAY use the operation identifier alone.
Each entry in that index MUST keep the `EndpointID` that sent the operation.
Receipt inspection MUST use the connection owned by the same `EndpointID`.
The method and parameter digest of a reservation cannot change.
Reuse with another digest returns `operation_conflict`.

The new `dalgona/operation/read {operationId}` returns `{state, method, result?, error?, expiresAt}`.
`state` is `reserved`, `running`, `succeeded`, `failed`, or `unknown`.
Final `result` and `error` reproduce the original bounded outcome.
Authentication receipts exclude submitted secrets and token-bearing responses.

Completed operations return the recorded result on exact repetition.
An in-progress duplicate returns `busy` with its operation identifier.
A crash after reservation can leave `unknown`.
The daemon MUST NOT dispatch an unknown operation again automatically.

Receipts remain for 25 hours.
New identifiers more than 24 hours old or five minutes in the future are rejected as invalid parameters.
The store permits 10000 receipts and 32 MiB.
Admission charges both the reservation and space for its bounded final outcome.
Capacity exhaustion refuses new mutations before effects occur.
It never evicts an unexpired reservation to admit new work.

Thread-related outcomes use journal-correlated durable records.
Other outcomes use an atomically published private receipt store.
Each covered thread mutation records its operation identifier on the journal event that carries its effect.

| Method | Effect event | Result rebuilt from the journal |
| --- | --- | --- |
| `thread/start` | `session.created` of the new thread | The `ThreadStartResponse` for the new thread. |
| `thread/fork` | `session.created` of the fork | The `ThreadStartResponse` for the new thread. |
| `thread/name/set` | `thread.named` | `{}` |
| `thread/archive` | `thread.archived` with `archived:true` | `{}` |
| `thread/unarchive` | `thread.archived` with `archived:false` | The current thread object. |
| `thread/revert` | `branch` | The current thread object. |
| `dalgona/thread/leaf/set` | `branch` | `{}` |
| `thread/compact/start` | `compaction` with method `manual` | `{}` |
| `thread/clear` | `compaction` with method `clear` | `{}` |
| `turn/start` | `user.message` | The message turn with status `inProgress`. |
| `turn/steer` | `user.message` | The message turn identifier. |
| `turn/interrupt` | `turn.completed` of the interrupted turn | `{}` |
| `review/start` | `user.message` | The review thread and the message turn with status `inProgress`. |

When the daemon loads a reserved or running receipt for one of these methods, it reads the journal.
For `thread/start` and `thread/fork`, it searches the home threads created no earlier than five minutes before the operation timestamp.
For the other methods, it reads the thread that the receipt names and takes the last event with the operation identifier.
An effect event of the method settles the receipt as `succeeded` with the rebuilt result.
A missing event or another event settles the receipt as `failed` with `cancelled`.
A failed archive hook restores the thread with `thread.archived` under the same identifier, so its receipt settles as `failed`.
The archive hook journals nothing, so a receipt settles from `thread.archived` even when a crash stopped the hook.
`dalgona/remote/gc` reclaims a box that such a stopped hook kept.
Only the first interrupt of a running turn records its identifier, and a later duplicate settles as `failed` after a crash.
A crash before the interrupted turn journals `turn.completed` settles the receipt as `failed`, and recovery resumes the turn.
`dalgona/advisor/set` and `dalgona/advisor/reset` change only the in-process advisor runtime and journal no event.
A daemon restart rebuilds that runtime from configuration, so the journal cannot show whether either change ran.
Their reserved or running receipts become `unknown`.
The client reads `dalgona/advisor/status` and sends a new operation identifier when the advisor state differs from its intent.
`dalgona/mail/set` journals `mail.run_set` only when the value changes, so the journal cannot show whether a repeated value ran.
Its reserved or running receipts become `unknown`.
The client reads `dalgona/mail/status` and sends a new operation identifier when run-on-mail differs from its intent.
Every other reserved or running receipt becomes `unknown`.
Receipt failures MUST fail the operation before dispatch or preserve unknown outcome after dispatch.
No exactly-once claim extends beyond a known committed outcome.

The client marks a mutation `unknown` when transport ends after dispatch without a conclusive response.
Its Go error is typed `UnknownOutcomeError` with method, `EndpointID`, operation identifier, and dispatch generation.
Cancellation after dispatch has the same uncertainty unless the server confirms otherwise.
Read-only calls may be retried after reconnect within their deadlines.
Unknown mutations require receipt inspection and reconciliation on the same endpoint before any explicit retry.
An equal `operationId` on another endpoint MUST NOT resolve the unknown outcome.

| Code | Exact `kind` | Required meaning |
| --- | --- | --- |
| `-32602` | `invalid_params` | Reject malformed input before effects. |
| `-32010` | `unavailable` | The target or required service cannot currently be reached. |
| `-32011` | `incompatible` | Protocol, backend, or checkpoint version cannot satisfy the request. |
| `-32012` | `stale_revision` | An expected file, config, or binding revision changed. |
| `-32013` | `permission_denied` | Required authority was absent, declined, or revoked. |
| `-32014` | `limit_exceeded` | A documented byte, count, or resource budget would be exceeded. |
| `-32015` | `expired` | A handle, lease, or transaction is no longer valid. |
| `-32016` | `busy` | An operation or exclusive resource is already active. |
| `-32017` | `unknown_outcome` | Dispatch occurred without a provable final outcome. |
| `-32018` | `replay_gap` | Required stream bytes are outside retained output. |
| `-32019` | `cancelled` | Cancellation completed before any unreported effect. |
| `-32020` | `not_found` | The authorized lookup found no such object. |
| `-32021` | `operation_conflict` | One operation identifier was reused with different input. |

Shared encoding, size, line-break, control, and offset failures are an explicit exception to the table's generic parameter and resource errors.
They MUST use `-32602` with `invalid text: <field>: <reason>` under the core protocol.
If structured error data is present, its `kind` is `invalid_params`.
This precedence includes a decoded text field exceeding its byte or scalar quota.
Collection counts, aggregate transfer budgets, and nontext resource limits retain `limit_exceeded`.
Method-specific grammar and schema failures retain their declared errors. A path traversal or unsupported enum is not an encoding failure.
Malformed JSON, UTF-8, or surrogate escapes retain the core `-32700` parse error before dispatch.

For other new errors, `message` equals the exact `kind` string.
The optional structured fields provide bounded detail without secret-bearing raw causes.
Existing methods retain existing errors for legacy clients.
An error's name alone never permits mutation retry.

## R08. Referenced image retrieval

The core method `dalgona/item/image/read {threadId, turnId, itemId, imageIndex, offset?, limit?}` reads the bytes of one stored image.
Its result is `{mimeType, digest, total, offset, next, dataBase64}`.
`offset`, `next`, and `total` are `Offset` strings. `digest` is the SHA-256 of the complete stored image.
The image index is zero-based within the item's image list.
The default limit is 256 KiB. The maximum is 1 MiB.
A missing image index, a limit below 1 or above 1 MiB, or an offset after the end returns `invalid_params`.
An unknown thread, or a turn, item, and index that do not name an image of that thread, returns `not_found`.
The read has the 30-second page deadline.

The server resolves an image only through the authorized thread, turn, and item tuple.
An item identifier may repeat in different turns.
The image cache key includes endpoint, thread, turn, item, image index, and page offset.
Each page reports the digest of the complete image.
The client MUST reject the image when its assembled bytes do not match the digest of the last page.
The method MUST NOT accept a raw blob hash, path, or arbitrary URL.
A valid `dalgona-blob:` reference does not itself grant access.
The client verifies the final digest and MIME signature before rendering.

Input attachment limits remain ten images, 5 MiB each, and 10 MiB combined.
Only the existing PNG, JPEG, and GIF input formats are accepted.
The GUI MUST enforce those limits before base64 encoding.
Remote attachment upload uses inline bytes when the selected file exists only on the GUI host.

Image entries MAY carry optional `name` and `altText`.
`name` holds the attachment file name and is omitted when empty.
`altText` holds author-provided alternative text and is omitted when empty.
Each value is at most 4096 bytes.
Turn `image` and `localImage` inputs accept optional `name` plus `altText`, with `alt` as a legacy alias.
Those strings are validated as text and masked at the trust boundary.
The journal persists masked values as `name` and `alt_text`.
The wire projects them as `name` and `altText`.
Empty values keep the existing Path-basename then `Image N` fallback.
The decoder rejects dimensions beyond 16384 pixels per side or 32000000 pixels total.
Decoding runs in the bounded worker and cannot exceed 128 MiB of decoded allocation.
Animated images also obey the document decoder budget.
The GUI keeps outgoing JSON messages within 15 MiB, below the transport framing ceiling.

Decoder failure produces a visible attachment error without affecting the transcript.
Image bytes and thumbnails MUST NOT enter diagnostic logs.

## R09. Provider, MCP, and reporter authentication

The authentication methods use these types:

| Type | Fields |
| --- | --- |
| `AuthTarget` | Provider: `{kind:"provider", id}`. MCP: `{kind:"mcp", name, threadId?}`. Reporter: `{kind:"reporter", id:"failure-reporting"}`. |
| `AuthFlow` | `apiKey`, `browserCallback`, `manualCode`, `deviceCode`, or `cursorDeepLink`. |
| `AuthDescriptor` | `{target, displayName, signedIn, accountLabel?, flows, unavailableReason?}`. |
| `AuthChallenge` | `{kind, authorizationUrl?, verificationUrl?, userCode?, prompt?, expiresAt}`. |
| `AuthStatus` | `{transactionId, target, state, challenge?, error?, expiresAt}`. |

`state` is `awaitingInput`, `waiting`, `exchanging`, `succeeded`, `failed`, `cancelled`, or `expired`.
The descriptor lists only flows implemented for that target.
Its identifiers come from backend provider definitions, never UI hardcoding.

| Method | Parameters | Result |
| --- | --- | --- |
| `dalgona/auth/providers` | `{threadId?}` | `{targets:[AuthDescriptor]}`. |
| `dalgona/auth/start` | `{target, flow, callbackMode?, operationId}` | `AuthStatus`. |
| `dalgona/auth/submit` | `{transactionId, response, operationId}` | `AuthStatus`. |
| `dalgona/auth/status` | `{transactionId}` | `AuthStatus`. |
| `dalgona/auth/cancel` | `{transactionId}` | `{status:"cancelled"|"completed"|"notFound"}`. |
| `dalgona/auth/logout` | `{target, operationId}` | `{signedIn:false}`. |

`flow` selects the request variant. The following callback rules are exhaustive.

| Flow | `callbackMode` | Input and completion |
| --- | --- | --- |
| `apiKey` | Omitted. | Start returns `awaitingInput`. Submit the exact key with `response.kind:"apiKey"`. |
| `browserCallback` | Required as `backendLoopback`. | The backend listener receives and validates the redirect. |
| `manualCode` | Required as `manualPaste`. | Submit the advertised redirect URL or authorization code. |
| `deviceCode` | Required as `device`. | The backend polls the advertised device challenge. |
| `cursorDeepLink` | Omitted. | The existing native handoff and donor polling complete the flow. |

An omitted callback mode is mandatory for the two callback-free variants, not an implicit default for other flows.
An explicit null, unsupported mode, missing required mode, or mode on a callback-free variant returns `invalid_params` before starting authentication.
The selected flow MUST be offered by the target and fit the actual browser-to-backend topology.
An API-key start MUST NOT create a callback listener, open a browser, or begin OAuth polling.
Its subsequent submit binds the same transaction and target. It accepts no redirect or authorization-code response.
API-key input expires after two minutes. Failure preserves the protected field for an explicit fresh start.
Remote backends MUST NOT advertise their loopback listener as reachable from the GUI machine.
When a browser callback cannot reach the backend, the GUI selects an offered device or manual variant for that callback-based flow.
Offered callback-free flows remain valid on remote endpoints without an OAuth fallback.
Unsupported combinations return `invalid_params` before opening a browser.
A daemon in a remote box has `DALGONA_BOX_TOKEN` in its environment. It does not offer `browserCallback`.
Other daemons offer `browserCallback` when the provider has a loopback redirect.
A loopback redirect also offers `manualCode`. A device endpoint offers `deviceCode`. A poll endpoint offers `cursorDeepLink`.
An API-key provider or a runner service offers `apiKey`.
A start for a target that has a live transaction returns `busy`.
A fifth live transaction on one connection returns `limit_exceeded`.
A pasted redirect must have the advertised scheme, host, and path, an authorization code, and the advertised state.
Otherwise the submit returns `invalid_params` and the transaction keeps waiting.

`response` is `{kind:"apiKey"|"redirectUrl"|"authorizationCode", value}`.
API keys are single-line strings of at most 4096 bytes.
Pasted redirects and authorization codes are limited to 16384 bytes.
These limits count decoded UTF-8 bytes. Single-line validation uses the shared line-break policy.
Accepted credential values MUST NOT be trimmed, normalized, or silently truncated.
An invalid candidate MUST leave the credential unchanged and remain correctable in its protected field.
The backend validates state, issuer, resource, redirect, and provider-specific exchange rules.
Secrets MUST NOT appear in logs, operation receipts, restore state, or completed status responses.
The daemon keeps each challenge only in its live connection-owned transaction.
An operation receipt keeps the authentication status without the challenge.

The backend owns PKCE verifiers, callback listeners, device polling, token exchange, and credential persistence.
The GUI only opens the system browser, displays challenges, and sends explicit input.
The implementation MUST share existing OAuth provider definitions and token storage.
It MUST NOT create a second refresh implementation.

All existing provider flows are required, including ChatGPT, Anthropic, Antigravity, Devin, Cursor, and Copilot.
Configured API-key providers and runner-service credentials remain supported.
API-key validation retains existing provider checks and runner-service exceptions.
Success triggers a fresh model list, without automatically resuming a failed turn.

PKCE, callback state checking, manual-code exceptions, and token exchange limits follow [oauth.md](../../dal/spec/oauth.md).
Authorization-code waiting ends after two minutes.
Device login ends after fifteen minutes and respects provider polling intervals.
Cursor keeps its donor polling and challenge behavior.
Client polling of `auth/status` never causes a second upstream poll or exchange.

Transactions belong to one connection and credential target.
Cancellation or connection closure stops their workers and callback listeners.
A browser callback login MUST NOT report success before the callback listener has sent its response and closed.
A token commit that already completed remains successful and is discoverable through the provider descriptor.
The client MUST NOT interpret a lost success response as proof that credentials were not saved.

MCP authentication binds registration and credentials to the canonical resource and issuer.
It retains the existing `mcp-<name>` key, lock, private mode, and atomic write rules.
Changing the resource or configured client identifier invalidates the previous usable binding.
The native login transaction becomes an additional authorized writer of the existing registration format.

Reporter App authorization uses its separate restricted identity.
It requires valid reporting consent and the configured method before authorization begins.
It cannot reuse provider, Daltoki, or ordinary GitHub credentials.

The RPC server registers these methods as built-in core methods in [auth.go](../../../internal/dal/rpcserver/auth.go), while [auth_native.go](../../../internal/dalgona/daemon/auth_native.go) adds the MCP and failure-reporting target catalog for the dalgona daemon.
A provider login termination sends `dalgona/auth/completed` (`{transactionId, target, provider, state, success, error?}`) on the owning connection after credential commit.

## R10. MCP configuration and runtime status

`dalgona/mcp/config/read {threadId?}` returns `{version, servers, trustedWorkspace}`.
Each server contains `{name, source, editable, config, effective, status?}`.
`source` is `user`, `project`, or `discovered`.
`user` identifies native product-home configuration after its config/settings merge.
`project` identifies a workspace-local entry. `discovered` identifies an imported home or plugin entry.
The loader MUST retain each entry's origin through merging and runtime registration.
It MUST preserve the first-name-wins order in [Discovery](discovery.md), including native precedence and home-before-workspace order within each source.
At most one row is effective for each exact server name. Shadowed rows MUST NOT inherit the effective row's runtime state.
The opaque `version` covers the selected workspace's complete inventory, effective entries, source classification, and precedence.
It and the runtime extension's `configVersion` use the R02 `Revision` type.
`config` is the typed native projection of the MCP configuration in [config.md](../../dal/spec/config.md).
Its stdio variant is `{kind:"stdio", command, args, env}`.
Its HTTP variant is `{kind:"http", url, bearerTokenEnv?, oauth, oauthScopes?, oauthClientId?, oauthCallbackPort?}`.
The backend maps these camelCase fields onto the existing stored configuration keys.
The transport variants are exclusive.

Values derived from secret environment variables MUST NOT be returned.
Secret-bearing literal values return `{redacted:true}` at that value's position.
Unchanged redacted values use an explicit `preserve` operation during editing.
The client cannot write the display placeholder as a secret.
An editable environment entry is `{value:string}` or `{preserve:true}`, never both.
The preserve marker is legal only for an existing redacted entry with the matching expected version.

`dalgona/mcp/config/write` accepts `{expectedVersion, edits, operationId}`.
Each edit is `{name, action:"put"|"remove", config?}`.
`put` supplies the complete typed user-level server entry, with explicit preservation markers where required.
The maximum is 32 edits and 256 KiB encoded parameters.
The server validates every entry before an atomic user-settings write.
The server uses the settings revision and preserved values from the snapshot that it checks against `expectedVersion`.
If the settings change before the write, the server returns `stale_revision`.
Its result is `{version, restartRequiredServers}`.
The write stops each changed or removed user server before its replacement starts, and stops a workspace server that a new user entry shadows.
`restartRequiredServers` names workspace servers that become effective but do not run until their workspace servers restart.
The next turn in an open thread uses the replacement tools without a model change.
`remove` applies only to an entry in `settings.toml`. An entry in `config.toml` returns `invalid_params`.
The read result redacts every stdio environment value.
An unknown or changed `expectedVersion` returns `stale_revision`.

Project and discovered source entries are read-only in this panel.
Editing their files requires the workspace editor and its separate authority.
Configuration changes MUST NOT start an untrusted workspace command.
Existing workspace trust requests retain command, arguments, environment-key disclosure, and approval semantics.

Runtime status uses existing `mcpServerStatus/list` with the selected thread and a negotiated source extension.
The required `mcpConfig:1` capability includes this extension and the configuration methods.
On that connection, requests MUST include `configVersion` from the inventory being displayed.
Responses MUST include the same `configVersion`, and every `data` row MUST include its registered `source`.
Existing name, tools, authentication, runtime status, and error fields retain their meanings.
Unnegotiated clients retain the existing request and response shape.
The vendored [status parameters](../../../internal/dal/rpc/testdata/codex-schema/v2/ListMcpServerStatusParams.json) permit additional members.
The [response schema](../../../internal/dal/rpc/testdata/codex-schema/v2/ListMcpServerStatusResponse.json) also permits them on its envelope and each status row.
The native decoder MUST validate these negotiated fields alongside the unchanged base schema.

Status pages and cursors MUST bind the same thread and inventory version.
A changed version, or runtime registration inconsistent with that inventory, returns `stale_revision` before returning rows.
The client MUST reload inventory and discard every status page from the previous version.
A daemon advertising `mcpConfig:1` but omitting required provenance is incompatible.
The client MUST NOT guess a source from the server name, transport URL, or row order.

The panel matches a runtime row only to the effective inventory row with the same exact name and source in that version.
It MUST NOT attach runtime state to a shadowed or replacement configuration.
An absent runtime row means not started, not healthy.
Changing an active server configuration stops its old transport before the replacement starts.
In-flight calls receive a typed cancelled or unknown outcome according to their dispatch state.

The [status writer](../../../internal/dal/rpcserver/mcp.go) emits `source` and `configVersion` only when the connection negotiated `dalgonaNative` and the daemon advertises `mcpConfig:1`.
A runtime row whose name, source, or configuration does not match its effective inventory row returns `stale_revision`.
A runtime row without a source returns `incompatible`.
The dalgona daemon registers the configuration methods in [mcp_native.go](../../../internal/dalgona/daemon/mcp_native.go).

The daemon also exposes `dalgona/mcp/health`, `dalgona/mcp/toggle`, and `dalgona/mcp/reconnect` under the `mcpManage:1` capability.
`dalgona/mcp/health {threadId?, name?, probe?}` returns `{version, servers}` combining runtime status, disabled user servers, and optional bounded live probes.
`dalgona/mcp/toggle {threadId?, name, enabled}` persists disabled user specifications in `<home>/mcp-disabled.json` with mode `0600`, reloads user servers, and returns actual post-reload `runtimeStatus`.
Concurrent `settings.toml` changes return `stale_revision`.
Disabled-store cleanup failures roll back `settings.toml` and return `unavailable`.
`dalgona/mcp/reconnect {threadId?, name?}` reconnects user servers in memory without modifying `settings.toml` and returns `{version, reconnected, restartRequired, servers}`.

## R11. Runner-aware workspace authority

Workspace operations use the thread's bound runner, including local runners.
The daemon remains the authorization owner.
The native process never obtains a direct runner object.

The daemon implements `dalgona/workspace/open`. It accepts `{threadId, root:"cwd", rights, operationId}`.
`rights` is a nonempty subset of `read`, `write`, and `terminal`.
The result is `{workspaceId, threadId, runnerId, bindingRevision, root, pathStyle, rights, expiresAt}`.
`root` is the backend's canonical display path, not a client-provided alternate root.

Opening requires an explicit client action naming the thread, runner, root, and requested rights.
The daemon validates the caller's trusted endpoint and requests any missing workspace permission through its decision channel.
The request displays raw-content access and command execution where requested.
The default decision is decline.
An agent tool approval does not silently authorize this handle.

The daemon sends the server request `dalgona/workspace/requestPermission`.
Its original parameters are `{threadId, runnerId, bindingRevision, root, rights, reason}`.
Native delivery adds the R04 request envelope and its ordinal metadata.
Its response is `{decision:"allowOnce"|"decline"}`.
`allowOnce` authorizes only the pending workspace handle and its stated rights.
The request expires after five minutes or connection cancellation.

The handle binds its owner connection, endpoint, thread, runner, root, rights, and binding revision.
It expires after fifteen minutes without a successful workspace or attached terminal operation.
Changing runner identity revokes it immediately.
Every operation rechecks the binding and required rights before accessing a path.
Each attached terminal operation rechecks its workspace binding before it reads output or dispatches input.
The binding revision is the SHA-256 digest of the thread runner name and its recorded `runner.bound` fields.
A runner without root-confined workspace operations makes `open` fail with `incompatible` and stage `runner`.
An unknown thread fails with `not_found`. An unknown, foreign, closed, or expired handle fails with `expired`. A missing right fails with `permission_denied`.

The daemon implements `dalgona/workspace/close {workspaceId}`. It explicitly releases an unused handle.
It returns `{status:"closed"|"notFound"}` and requires no operation identifier.
The owner connection alone may close its handle. An absent or foreign identifier returns `notFound` without changing another grant.
Repeating close is harmless and returns `notFound` after the first successful release.

Close MUST return `busy` without effects while that handle owns a terminal attachment or a dispatched workspace mutation or one-shot command.
The dispatch and close checks MUST share one ownership boundary so a new effect cannot race past successful closure.
The client MUST reconcile each dispatched operation and explicitly detach terminal attachments before releasing their workspace handle.
A pending operation with an uncertain outcome MUST retain its authority reference until reconciliation establishes that closing is safe.

Successful close cancels pending reads and searches, removes watches and cursors, aborts uncommitted uploads, and frees the workspace-handle slot before replying.
It MUST NOT delete workspace files, stop a terminal, archive a thread, or release another handle's resources.
Later operations on that handle return `expired`. Close itself retains its idempotent `notFound` result.
An already dispatched upload commit follows the busy rule and MUST NOT be mistaken for an uncommitted upload.

The shared client owner MUST count local interests from windows, file views, completion, commands, and terminal attachments.
Closing one view releases only its interest. The final interest closes the handle after its dependent operations and attachments finish.
Thread unsubscribe MUST NOT implicitly close a workspace still used by another view or terminal.
Connection loss expires its workspace handles without bypassing the separate terminal reconnect lease in R12.

| Method | Parameters | Result |
| --- | --- | --- |
| `dalgona/workspace/close` | `{workspaceId}` | `{status:"closed"|"notFound"}`. |
| `dalgona/workspace/list` | `{workspaceId, path, cursor?, limit?}` | `{entries, nextCursor?, directoryRevision}`. |
| `dalgona/workspace/search` | `{workspaceId, query, cursor?, limit?}` | `{entries, nextCursor?, incomplete}`. |
| `dalgona/workspace/stat` | `{workspaceId, path}` | `FileMetadata`. |
| `dalgona/workspace/read` | `{workspaceId, path, expectedRevision?, offset?, limit?}` | `{revision, total, offset, next, dataBase64}`. |
| `dalgona/workspace/write` | `WriteRequest` | `WriteResult`. |
| `dalgona/workspace/mkdir` | `{workspaceId, path, recursive, operationId}` | `{metadata}`. |
| `dalgona/workspace/rename` | `{workspaceId, from, to, expectedRevision, replace, operationId}` | `{metadata}`. |
| `dalgona/workspace/remove` | `{workspaceId, path, expectedRevision, recursive, operationId}` | `{removed:true}`. |
| `dalgona/workspace/watch` | `{workspaceId, path, recursive:false}` | `{watchId, directoryRevision}`. |
| `dalgona/workspace/unwatch` | `{watchId}` | `{removed:true}`. |

`FileMetadata` is `{name, kind, size, modifiedAt, revision, readable, writable}`.
`kind` is `file`, `directory`, `symlink`, or `other`.
`size` is an `Offset`. File `revision` covers content and identity, not modification time alone.
Directory revisions identify one enumerated directory state.

List limits default to 100 and cannot exceed 500 entries.
Each page is at most 1 MiB encoded JSON.
Enumeration cursors freeze one directory revision and expire after two minutes.
A changed directory produces `stale_revision` for subsequent pages instead of silently skipping entries.

Search finds paths under the same authorized runner root for file navigation and `@` completion.
`query` is at most 1024 UTF-8 bytes and contains no NUL.
Results contain `{path, score, matches}`, where matches are UTF-8 byte ranges within the returned path.
The default and maximum result count is 50.
One search visits at most 10000 eligible paths or spends five seconds, whichever arrives first.
It follows the existing file-search exclusion rules and never follows a symlink outside the root.
Search MUST rank base names and relative paths with the shared completion ranker before pagination.
Results MUST sort by descending score, then earlier field, then ascending path.
An exhausted scan budget sets `incomplete:true` without claiming a complete workspace search.
Search cursors bind the workspace revision and expire after two minutes.
The server refuses a directory listing cursor on a search request. It returns `stale_revision` if the search revision changes.
Each search cursor records the last directory and the revision of the completed part of the scan.
The server checks only that part for later pages. If the check times out, the cursor remains valid.
The implementation MUST provide runner-side search rather than silently call host `fuzzyFileSearch`.

Read limits default to 64 KiB and cannot exceed 1 MiB.
Reads require regular files and return exact raw bytes.
The first read's revision MUST be sent as `expectedRevision` on every later chunk.
A change returns `stale_revision` before returning bytes from another version.

`WriteRequest` is a discriminated union:

```json
{"stage":"begin","workspaceId":"w","path":"a.txt","expectedRevision":"rev-or-absent","total":"12","digest":"sha256","operationId":"uuidv7"}
{"stage":"chunk","uploadId":"u","offset":"0","dataBase64":"..."}
{"stage":"commit","uploadId":"u","operationId":"uuidv7"}
{"stage":"abort","uploadId":"u"}
```

`expectedRevision` uses the literal `absent` only for create-if-missing.
Begin returns `{uploadId, offset:"0", expiresAt}`.
Chunk returns `{next}`. Commit returns `{metadata}`. Abort returns `{aborted:true}`.
Chunk size is at most 1 MiB. A transfer is at most 64 MiB.
There are at most four uploads and 128 MiB staged bytes per connection.

Chunks MUST arrive at the expected offset.
An exact repeated chunk is acknowledged without another append.
A different chunk at an accepted offset returns `operation_conflict`.
Commit verifies size, digest, binding, authority, and target revision before atomic replacement.
It preserves an existing regular file's mode and uses the runner's safe creation mode for a new file.
Failure before publication leaves the destination unchanged.
Uploads expire after five idle minutes and are removed on disconnect.

Rename defaults do not exist. The caller MUST send `replace` explicitly.
Remove defaults do not exist. The caller MUST send `recursive` explicitly.
Recursive deletion requires a fresh decision naming the root and destructive scope.
Neither operation accepts the workspace root itself.

All operations reject symlink traversal outside the granted root.
Mutation checks use directory handles or the runner's equivalent race-resistant primitive.
Checking a path and later opening it by an unchecked string is insufficient.
The runner extension MUST preserve this rule across remote exec transport.

Watch notifications use `dalgona/workspace/changed {watchId, directoryRevision, paths, rescanRequired}`.
They are invalidations, not an authoritative mutation log.
At most 1000 paths or 64 KiB may appear in one notification.
Overflow sends `rescanRequired:true` and an empty path list.
The client relists before claiming the visible directory is current.

Workspace operations use the runner `Workspace` method in [runner.md](../../dal/spec/runner.md#workspace-operations).
Local runners open the thread working directory as a Go `os.Root`. Remote runners send the same request through the exec-server method `workspace/call`.
Box runners map the thread working directory to `/workspace` and report `pathStyle:"posix"`.
Existing host filesystem handlers MUST NOT serve as a hidden fallback.

An entry revision is the SHA-256 digest of the mode, size, modification time, and entry identity.
For a regular file the identity is the content digest on every system.
On Linux and macOS, the runner MAY keep the content digest of a regular file. It MAY use that digest again without a new read.
The runner MUST read the file again when its device, inode, mode, size, modification time, or change time is different.
The runner MUST NOT keep a digest of a file whose change time is less than 2 s old.
On other systems, the runner MUST read the file for each revision.
For any other entry the identity is the device, inode, and change time on Linux and macOS, and empty on other systems.
Stat, list, read, rename, and remove compare entry revisions the same way, so a rewritten file has a new revision on every system.
A replaced directory has a new revision on Linux and macOS.
On other systems, a replaced directory with the same mode, size, and modification time keeps its revision. There, a recursive remove at the old revision is not refused.
A directory revision is the digest of the sorted entry names and entry revisions.
A listing holds at most 10000 entries. A larger directory returns `limit_exceeded`. Names that are not valid UTF-8 are not listed.
Search walks the runner root through the same list operation. It applies `.git/info/exclude` and every `.gitignore`, skips `.git` and symbolic links, and keeps the best 500 matches for its cursor.
Watches poll the runner every 250 ms. A directory that cannot be listed sends `rescanRequired:true` with directory revision `absent`.
Each poll MUST check the handle expiry first. When the handle is expired, the daemon MUST release it and MUST stop its watches. An expired handle sends no more `dalgona/workspace/changed` notifications.
Upload chunks stay in daemon memory until commit. Commit stages the bytes in `.dalgona-upload-*` beside the target and publishes them inside the root. One rename replaces an existing target. A target expected `absent` is created by a hard link, which fails if the name exists, and the staging name is then removed.
The runner MUST do the revision check and the change of each publish, rename, and remove as one step. When two writers send the same expected revision, one writer succeeds and the other gets `stale_revision`.
Runner errors map to `not_found`, `permission_denied` for an escaping path, `stale_revision` for a changed or existing target, `limit_exceeded`, and `invalid_params`. Other transport failures return `unknown_outcome` for a mutation and `unavailable` for a read.

### Runner-scoped one-shot shell commands

The native `!` composer uses the `dalgona/workspace/exec {workspaceId, text, operationId}` method.
The daemon runs `text` through `sh -c` on remote runners and POSIX hosts, and through the Windows shell on a Windows local runner.
A start failure returns `unavailable`. A command that started without a confirmed exit returns `unknown_outcome`. `signal` is not reported.
`text` is nonempty UTF-8 shell text of at most 64 KiB.
The handle requires the `terminal` right, which authorizes explicit user command execution.
The backend selects the actual runner's shell, working directory, and configured sandbox policy.
It MUST NOT send a thread-runner path to host `command/exec`.

The synchronous result is `{exitCode, signal?, durationMs, outputBase64, outputTruncated, termination}`.
`exitCode` is an integer or null when no exit code exists.
`termination` is `exited`, `timedOut`, or `cancelled`.
The command has a 120-second execution deadline and retains at most 64 KiB of merged raw output.
Additional output is drained and sets `outputTruncated:true`.
The native request deadline is 125 seconds to allow bounded termination and final receipt persistence.

There are at most four concurrent one-shot commands per connection.
Their output is unmasked, user-requested data and never enters the transcript journal automatically.
The UI labels truncated output and cannot export it as complete output.
The command is not a PTY and accepts no interactive stdin.
Interactive commands belong in the actual terminal component.

An explicit Stop sends negotiated request cancellation while retaining the original response waiter.
Cancellation or connection closure terminates the owned process group under the runner's bounded stop policy.
The daemon persists the final outcome or records uncertainty before releasing the operation reservation.
The client never restarts an uncertain command automatically.

## R12. Real terminal sessions

The terminal uses a Unix PTY or Windows ConPTY on the actual execution target.
Remote exec transport requires explicit PTY, stdin, resize, close, and checkpoint support.
Existing `command/exec` and runner process polling do not provide these capabilities.

Terminal types are:

| Type | Fields |
| --- | --- |
| `TerminalIdentity` | `{terminalId, daemonInstanceId, threadId, runnerId, bindingRevision, root}`. |
| `TerminalAttachment` | `{attachmentId, workspaceId, writerLease?, acceptedInputSeq, acceptedResizeSeq, leaseExpiresAt}`. |
| `TerminalCheckpoint` | `{checkpointId, version, engineVersion, nextOffset, resizeOrdinal, columns, rows, total, digest, expiresAt}`. |
| `TerminalResize` | `{ordinal, offset, columns, rows}`. Ordinals increase across the terminal's lifetime, including writer replacement. |
| `TerminalLaunch` | `{shell, sandbox:"read-only"|"workspace-write"|"off"}`. The shell and the sandbox mode that the execution target applied. |
| `TerminalStatus` | `{state:"running"|"exited"|"closed", inputState:"ready"|"uncertain"|"closed", exitCode?, signal?, finalOffset?, finalResizeOrdinal?, outputTruncated?, outputExpiresAt?}`. |

| Method | Parameters | Result |
| --- | --- | --- |
| `dalgona/terminal/open` | `{workspaceId, columns, rows, operationId}` | `{identity, attachment, checkpoint, status, launch}`. |
| `dalgona/terminal/list` | `{workspaceId}` | `{terminals:[{identity, status, writerPresent, leaseExpiresAt}]}`. |
| `dalgona/terminal/attach` | `{workspaceId, terminalId, access:"read"|"write", resumeLease?}` | `{identity, attachment, checkpoint, status, launch}`. |
| `dalgona/terminal/checkpoint/open` | `{terminalId, attachmentId}` | `{checkpoint, status}`. |
| `dalgona/terminal/checkpoint/read` | `{terminalId, attachmentId, checkpointId, offset?, limit?}` | `{offset, next, total, digest, dataBase64}`. |
| `dalgona/terminal/read` | `{terminalId, attachmentId, offset, afterResizeOrdinal, limit?, waitMs?}` | `{offset, next, dataBase64, resizes, resizeOrdinal, status, leaseExpiresAt}`. |
| `dalgona/terminal/write` | `{terminalId, writerLease, inputSeq, dataBase64}` | `{acceptedSeq}`. |
| `dalgona/terminal/resize` | `{terminalId, writerLease, resizeSeq, columns, rows}` | `{acceptedSeq, ordinal, offset, columns, rows}`. |
| `dalgona/terminal/close` | `{terminalId, operationId}` | `{status}`. |
| `dalgona/terminal/detach` | `{terminalId, attachmentId}` | `{status:"detached"|"notFound"}`. |

Open requires the workspace's `terminal` right and an explicit launch action.
The backend selects the configured interactive shell for the execution target.
It starts in the granted workspace root under the effective sandbox of the thread.
That sandbox is the same policy that the agent's exec uses, with the same writable roots and denied sockets.
Yolo approval, or a host that cannot sandbox, gives mode `off`, as it does for exec.
The GUI MUST show the target shell and sandbox state before the launch action.
Open and attach report the applied shell and the applied sandbox mode in `launch`.
The daemon takes these values from the execution target, not from the requested policy.
Shell input is user-authored raw input, not an agent tool request.

One terminal permits at most four attachments, with at most one writer lease among them.
A competing writer receives `busy`. Takeover requires the existing writer's explicit release or lease expiry.
List exposes only terminals matching the authorized thread, runner, root, and binding revision.
Its maximum is sixteen records and it never returns another attachment's lease secret.
Closing a terminal terminates its process group or ConPTY job and revokes writer authority.
Existing attachments remain valid for reading final output under the fixed retention deadline below.
It does not interrupt an unrelated agent turn.
Close allows two seconds for graceful termination, then forces termination and drains output for at most three additional seconds.
Unconfirmed termination returns `unknown_outcome` without claiming that the process ended.
Natural process exit uses the same three-second output-drain limit.
Finalization records `finalOffset`, `finalResizeOrdinal`, `outputTruncated`, and `outputExpiresAt` after draining reaches EOF or its deadline.
`outputTruncated` is true when the drain deadline expires before EOF, and the UI MUST identify that loss.
These final fields remain absent while draining continues. An exited status alone MUST NOT make the client stop reading.

Columns are 20 through 240. Rows are 5 through 120.
The output ring retains the latest 8 MiB of raw PTY bytes.
`read` limits default to 16 KiB and range from one byte through 64 KiB.
`waitMs` is 0 through 1000 and defaults to zero.
Offsets count bytes, including control sequences and incomplete UTF-8 sequences.
The resize ring retains at most 1024 records and 256 KiB of encoded JSON.
Each read returns at most 64 resize records and 16 KiB of encoded resize metadata.

The terminal owner serializes output processing and committed resizes into one order.
A resize's `offset` is the next output byte at its commit point.
The record applies after bytes before that offset and before bytes starting at that offset.
`ordinal` is an `Ordinal`, starting at `"1"`. Zero means no resize has been applied.
Multiple resizes at the same offset MUST remain distinct and ordered. They MUST NOT be coalesced.

`afterResizeOrdinal` identifies the last resize already applied by the reader.
The `resizes` array MUST contain consecutive records after that ordinal, in ordinal order.
Each returned resize offset MUST lie between the requested byte offset and returned `next`, inclusive.
The returned `resizeOrdinal` identifies the last delivered resize, or retains that request value when `resizes` is empty.
The client MUST process returned bytes and resize records by offset, ordering records at the same offset by ordinal.
It MUST then resume with both returned cursors, `next` and `resizeOrdinal`.
A read MUST NOT return bytes at or beyond an undelivered resize's offset.
Reaching the resize-record bound MAY therefore return zero bytes while advancing the resize cursor.
An empty byte payload MUST NOT imply EOF or absence of state changes.
A read MUST advance at least one cursor when retained bytes or resize records are available at its cursor pair.

Every attachment, including read-only attachments, receives this same ordered resize history through reads.
The resize reply confirms its operation but MUST NOT independently change a client's emulator dimensions.
The client applies that resize only at its ordered read position, or through a later checkpoint containing it.
Local viewport geometry MAY change immediately, but it MUST NOT change the replicated terminal grid before that point.

A requested offset before the retained byte ring or a required evicted resize record returns `replay_gap`.
An attached reader obtains a new checkpoint through `checkpoint/open` instead of skipping bytes or allocating another attachment.
Initial attachment still obtains its first checkpoint through `attach`.
Both paths capture terminal state, `nextOffset`, and `resizeOrdinal` atomically with output and resize processing.
Its state reflects all processed bytes before that offset and every resize through that ordinal.
The client starts reads with exactly those two cursors.
The daemon MUST reject inconsistent cursor pairs with `invalid_params` before returning data.
The last applied resize cannot lie after the byte cursor, and an unapplied resize cannot lie before it.
Cursors beyond the terminal's current byte or resize position are invalid.
The ring retains the boundary metadata needed to validate its oldest available cursor pair.

Checkpoint reads default to 64 KiB and permit at most 256 KiB.
The client reassembles at most 8 MiB and verifies the final digest before importing state.
It MUST NOT import a partially downloaded checkpoint.
Checkpoints expire after sixty seconds and belong to their terminal attachment.
Each attachment owns one published checkpoint. The daemon holds at most 128 MiB of checkpoint bytes, including unpublished replacements.
Capacity refusal returns `limit_exceeded` before replacing a usable checkpoint or attachment.
All checkpoint read results remain within the ordinary encoded result budget.

`checkpoint/open` refreshes the calling connection's existing attachment without changing its identity, workspace binding, or access role.
It requires no additional attachment slot and remains available for retained finalized terminals before their fixed output expiry.
A replacement is built within the existing eight MiB checkpoint-body limit and shared checkpoint budget.
The daemon reserves the maximum body size before encoding. It releases unused space after encoding.
The server publishes the replacement atomically, then retires that attachment's previous checkpoint.
An active checkpoint read prevents replacement and returns `busy` without changing the old attachment or checkpoint.
The client MUST finish or cancel its checkpoint reads before refreshing.
Allocation, validation, or budget refusal MUST preserve the previous usable checkpoint and attachment.
Expired attachments retain their normal expiry result. Refresh MUST NOT recreate released state or extend finalized output retention.

The checkpoint body is versioned structured VT state.
It is not executable terminal output.
It contains both grids, scrollback, cursor, saved cursors, modes, margins, tabs, current attributes, links, and parser continuation.
The state also contains pending UTF-8 bytes, incomplete escape sequence bytes, and the pending grapheme cluster.
The digest covers the complete canonical UTF-8 JSON body.
The body is limited to 8 MiB of encoded JSON.
Scrollback is limited to 1 MiB and 10000 rows. The first limit that the terminal reaches applies.
Eviction removes only the oldest completed scrollback rows.
If the complete scrollback does not fit in the body limit, the checkpoint MUST drop the oldest scrollback rows until the body fits.
The checkpoint MUST record the number of dropped rows in `droppedScrollbackRows`.
If the state without scrollback does not fit in the body limit, the checkpoint fails with `limit_exceeded`.

The body schema is `VTStateV1`.
The members MUST appear in the order of this table:

| Member | Contract |
| --- | --- |
| `version` | The integer `1`. |
| `engineVersion` | The identifier of the pinned engine. It names the vendored VT revision and the module versions that set grapheme widths. |
| `styles` | Indexed style records that contain colors, underline kind, and text attribute flags. |
| `links` | Indexed `{uri, id}` records under the document hyperlink allowlist. |
| `currentStyle` | Valid index into `styles`. |
| `currentLink` | Optional. Valid index into `links` for the active hyperlink. |
| `activeScreen` | Exactly `primary` or `alternate`. |
| `primary`, `alternate` | Screen objects that contain `rows`, `cursor`, `savedCursor`, and `margins`. |
| `scrollback` | Oldest-first row objects within the scrollback limits. |
| `droppedScrollbackRows` | The number of oldest scrollback rows that the checkpoint dropped to fit the body limit. |
| `modes` | `{ansi, dec}` lists of enabled mode numbers in ascending order. The pinned engine has no saved mode values. |
| `tabStops` | Sorted unique zero-based columns below `columns`. |
| `charsets` | G0 through G3 designation, active GL and GR, and any pending single shift. |
| `cursorStyle`, `cursorVisible` | Supported cursor shape, blink state, and visibility. `cursorVisible` MUST agree with DEC mode 25. |
| `parserStateBase64` | At most 64 KiB of versioned parser continuation from the pinned checkpoint adapter. |

A row is `{cells, softWrapped}` and contains exactly `columns` cells.
A cell is `{text, width, style, link?}`.
Width is zero for a wide-character continuation, otherwise one or two.
Style and link indices MUST reference existing entries.
A cursor is `{row, column, wrapPending}` with positions inside its screen.
A saved cursor also records its style, an optional `link`, origin mode, and character set state.
Margins are inclusive `{top, bottom, left, right}` positions inside the screen.
Colors are `{kind:"default"}`, `{kind:"indexed", index}`, or `{kind:"rgb", red, green, blue}`.
Color components and indexed values are integers from zero through 255.
Mode numbers and flags are validated against the supported set of the pinned engine.
A decoder MUST reject a body that is not in canonical form.

The adapter owns the exact parser continuation encoding for checkpoint version one.
It MUST reject unknown flags, impossible cell geometry, unsupported parser state, and invalid UTF-8 outside preserved partial parser bytes.
The implementation MUST publish independent checkpoint fixtures covering every supported parser state before advertising checkpoint version one.
It cannot serialize only the visible grid and claim equivalent continuation.

The daemon and GUI MUST use the same pinned VT engine and checkpoint schema.
The checkpoint adapter belongs outside the GUI package so the daemon never imports Gio.
`internal/dalgona/vtstate` owns the shared VT processor and canonical checkpoint import/export adapter on `github.com/charmbracelet/x/ansi`.
A mismatch of the checkpoint version or the engine version returns `incompatible` before input is accepted.

The daemon's authoritative VT processor alone generates automatic terminal protocol replies.
This includes device attributes and status-report responses.
It sends each response once while consuming live PTY output.
GUI processors suppress automatic replies during checkpoint import and live rendering.
Reader attachments never write protocol responses.
Writer leases authorize user input and user resizing only.
Daemon-generated protocol responses use a separate internal output path without consuming user input sequence numbers.
The terminal owner serializes that path with user input before either reaches PTY stdin.

Terminal input is limited to 16 KiB per write.
`inputSeq` starts at `"1"` and increases by one for the writer lease.
The server retains the last 256 input digests and acknowledgments.
It reserves each sequence and digest as pending before dispatching any byte.
An exact duplicate of a pending write returns `busy` without another write.
Exact duplicates return the prior acknowledgment without writing again.
An older unretained sequence returns `expired`. A sequence gap or changed duplicate returns `operation_conflict`.
The GUI allows at most 64 unacknowledged input writes.

`acceptedInputSeq` advances only after every byte in that sequence is proven written.
A partial write or unprovable remote acknowledgment returns `unknown_outcome` and sets the terminal's `inputState` to `uncertain`.
The server retains that outcome and MUST NOT replay the consumed prefix or dispatch queued or new input.
The same rule applies when an automatic terminal reply is only partly written or has an unprovable outcome.
Output reading and explicit close remain available.
Attach, read, and list expose that terminal-wide state. Reconnect and a different writer lease cannot clear it.
The UI offers Stop and an explicit new terminal action without resending the uncertain input.
Exited and closed terminals expose `inputState:"closed"`.

Resize uses an independent increasing `resizeSeq` and the same duplicate rules.
That writer sequence is separate from the terminal-wide resize ordinal.
An acknowledged resize changes both the PTY and authoritative emulator dimensions and appends exactly one resize record before replying.
Output processing MUST NOT cross that commit point while only one side has changed.
An exact duplicate returns the original acknowledgment and MUST NOT append another record.
An unconfirmed PTY resize returns `unknown_outcome` and sets `inputState:"uncertain"` without publishing a successful resize record.
The authoritative emulator retains its last committed dimensions while output remains readable.
Further writes and resizes MUST fail until the user explicitly stops that uncertain terminal.

Read, write, resize, attach, and checkpoint operations renew a 30-second connection lease.
An otherwise idle visible terminal sends a read at least every ten seconds.
Transport loss preserves the terminal for 30 seconds after its last successful lease renewal.
The writer lease remains reserved during that interval.
Reattachment with its secret in `resumeLease` restores the same sequence counters and ownership.
The GUI keeps that secret in memory only and discards it after expiry.
It reconciles pending input against `acceptedInputSeq` before retrying an exact retained sequence.
It MUST NOT resend uncertain input through a newly allocated lease.
The running session ends when its final connection lease expires.
Detaching the last attachment leaves its previous lease deadline as the stop deadline and MUST NOT extend that deadline.

Hiding a terminal panel does not release the application's attachment.
The application continues its ten-second lease reads while retaining that terminal.
Explicit Stop and the window-exit decision perform close.
Attach with `access:"read"` and the current `resumeLease` releases writer ownership while retaining a reader attachment.
Detach releases only the named attachment, its checkpoint, and any writer lease it owns.
It MUST NOT close another attachment or report that the process exited.
Repeating detach is harmless. A foreign attachment MUST NOT be detached or exposed.

Terminals do not survive daemon restart.
Recovered identifiers return `expired` and never attach to a different process.
Runner loss reports unavailable or exited status without launching a replacement shell.
Final output and status remain readable for sixty seconds after finalization, including after explicit close.
This fixed `outputExpiresAt` deadline MUST NOT be extended by reads, attach, or repeated close.
Read leases on finalized terminals are capped by that deadline.
Fresh authorized attachments MAY inspect the retained terminal with `access:"read"` before expiry. Writer attachment MUST fail.
The client MUST read until both `finalOffset` and `finalResizeOrdinal` are reached before declaring final output collected.
Byte-ring eviction still reports `replay_gap`. A final checkpoint can recover retained screen state, not discarded raw history.
Finalized terminals count toward the existing terminal-session and memory bounds until their retained state is released.
Detaching the last attachment after finalization releases that retained state early.
At retention expiry, the daemon releases every remaining attachment, checkpoint, resize record, and output byte.
An expired identifier MUST NOT reopen a process or return data from another terminal.

Reattachment requires a fresh workspace handle with the necessary terminal right.
Terminal identifiers alone are insufficient authority.
The implementation MUST bind each attachment to its authenticated endpoint and thread.

Terminal output and input are unmasked raw data.
They MUST NOT enter transcript journals, telemetry, or failure excerpts automatically.
Copying selected terminal text requires an explicit user action.

### Terminal implementation

The daemon implements all R12 methods in `internal/dal/rpcserver` and advertises `terminal:1` only when `dalgona` supplies the `vtstate` engine.
The `dal` binary does not advertise the feature, and its terminal methods return `unavailable`.
Every terminal method requires the negotiated `dalgonaNative` capability and returns `incompatible` without it.

The runner owns the process with `runner.TerminalOpener`.
Unix uses a PTY with a new session and a controlling terminal. Windows uses ConPTY inside a kill-on-close job object.
The shell is `SHELL` or `/bin/sh` on Unix and `ComSpec` on Windows, taken from the target environment.
A box runner opens the terminal through the exec-server methods `terminal/open`, `terminal/read`, `terminal/write`, `terminal/resize`, `terminal/signal`, and `terminal/close`.
The exec-server `terminal/open` result is `{terminalId, shell, sandbox}`. The runner refuses and closes a terminal whose result does not report both values.
The exec server holds at most 1 MiB of unread output per terminal and stops reading the PTY when that buffer is full.
It closes a terminal after two minutes without a call.
The daemon retries a failed or timed-out `terminal/read` at the same offset with backoff of at most one second.
It marks the terminal lost only when no read succeeds within 30 seconds of the first failure. This is the terminal lease.
A lost terminal reports `state:"exited"` without `exitCode`, and its final output is marked truncated.
An exec server that forgets the terminal or a closed exec connection marks the terminal lost at once.

These rules settle the error kinds that the contract above leaves open:

- An unknown terminal, attachment, or checkpoint identifier returns `expired`, including identifiers from an earlier daemon.
- A foreign attachment returns `expired` and detach returns `notFound`.
- Attach with a workspace whose thread, runner, root, or binding revision differs from the terminal returns `not_found`.
- A writer attachment on an exited or closed terminal returns `permission_denied`.
- Write or resize after exit or close returns `expired`. A writer lease from another connection returns `permission_denied`.
- New input or resize while `inputState` is `uncertain` returns `unavailable` before dispatch.
- Close requires an attachment of the calling connection on that terminal.
- A failed checkpoint construction, a body above 8 MiB, or the shared budget returns `limit_exceeded` and keeps the previous checkpoint.
- Attach with `access:"read"` and the current `resumeLease` removes the attachment that held the writer lease.

## R13. Remote and runner management

Endpoint inventory and session lifecycle remain in `EndpointSet`.
`Endpoints` returns every configured endpoint with its ID, label, kind, and phase.
`EndpointSet.SaveRemote` applies admission control and delegates configuration storage to `client.Remotes.SaveRemote`.
`client.Remotes` owns configuration storage, validation, the box bridge, and the client-side cloud operations.
It exposes `SaveRemote`, `CloudUp`, `CloudPull`, and `CloudDown`.
Every request MUST name its target `EndpointID` explicitly.
The owner MUST resolve configuration and credentials only for that target.
It MUST NOT infer the target from an open thread or another endpoint connection.
These operations return typed progress and final outcomes instead of parsing CLI output.

Cloud progress MUST use the callback in `CloudRequest`, not a wire notification.
The callback MUST receive `client.Progress{Endpoint, OperationID, Phase, Done, Total}` at each operation step.
The client MUST retain `(Endpoint, OperationID)` identity when it surfaces that callback.

The existing product methods retain their names:

| Method | Native parameters | Native result |
| --- | --- | --- |
| `dalgona/remote/pull` | `{threadId, dalgonaOperationId}` | `{exitCode, output, changedPaths, conflictPaths, bindingRevision, truncated}`. |
| `dalgona/remote/gc` | `{yes, previewRevision?, dalgonaOperationId}` | `{exitCode, output, candidates, destroyed, failures, previewRevision, truncated}`. |

Structured fields apply only after `runnerManagement:1` negotiation.
The existing `exitCode` and `output` remain available.
`output` is masked and limited to 64 KiB in native results.
Path lists contain at most 1000 entries with an explicit `truncated` flag when their display summary exceeds that count.
Truncating the display summary MUST NOT change the reported mutation outcome.

`gc` with `yes:false` produces a non-destructive candidate preview.
Destructive execution requires a confirmation bound to that preview's ledger revision.
The native request then includes `previewRevision` and `yes:true`.
A changed ledger returns `stale_revision` before any destruction.
Candidate records contain `{boxId, service, threadIds, reason}`.
Failure records contain `{boxId, kind}` without credentials. `kind` is `failed` or `cancelled`.
`destroyed` lists the destroyed box identifiers. `previewRevision` is the ledger revision that the next confirmation must send.
`yes:true` without `previewRevision` keeps the legacy unconditional `dalgona runner gc --yes` behavior and returns only `{exitCode, output}`.
The ledger revision is the SHA-256 digest of `boxes.log` and the current candidate list.

The daemon implements `dalgona/remote/status {threadId?, cursor?, limit?}` for runner inventory and binding state.
Its result is `{runners, bindings, ledgerRevision, nextCursor?}`. A cursor from another ledger revision returns `stale_revision`.
Runners are `local` and every `[runners.<name>]` entry. `available` is true when the service can be constructed.
Binding `state` is `bound`, `archived`, `destroyed`, or `unbound`. `unbound` appears only for a requested thread without a box. An unknown thread returns `not_found`.
Runner records contain `{name, service, available, capabilities}`.
Binding records contain `{threadId, runnerId, boxId?, sharedThreadIds, state, bindingRevision}`.
The default is 100 records. The maximum is 500 records per page across both collections.
Pagination uses the opaque `cursor` parameter and `nextCursor` result.

Native pull progress uses `dalgona/remote/progress {operationId, phase, completed, total?}`.
`phase` is `connecting`, `reading`, `merging`, `publishing`, or `finished`.
Counts use decimal strings. An unknown total is omitted.
Notifications are limited to four per second and do not replace the final mutation result.
The daemon sends progress only when the request carries `dalgonaOperationId`, and uses that value as `operationId`.
A pull with an empty diff sends only `finished`.
Cloud operations report progress only through the `CloudRequest` callback defined above.
The client MUST still demultiplex wire notifications by `(EndpointID, operationId)` before applying them to a session.
Pull preserves the existing three-way merge and conflict behavior.
The UI shows its local destination domain before execution.
Archive confirmation discloses whether the last shared thread box will be destroyed.
Cloud down separately discloses loss of the remote daemon and every thread stored there.

## R14. Diagnostics and failure records

The product extension `dalgona/diagnostics/run {online:false|true}` returns `{rows, exitCode}`.
[internal/dalgona/daemon/native_diagnostics.go](../../../internal/dalgona/daemon/native_diagnostics.go) registers it.
The `online` member is required. A missing or non-boolean value returns `invalid_params`.
Each row is `{status:"ok"|"warn"|"fail", check, detail}`.
Rows preserve the order and meaning in [doctor.md](doctor.md).
Each detail is masked, control-cleaned, and limited to 400 characters.
`exitCode` is 1 when a row has the status `fail`. Otherwise it is 0.
More than 1000 rows or 1 MiB of encoded JSON returns `limit_exceeded`.
The run has the 30-second page deadline.

Online mode requires an explicit action and sends only the existing bounded model-list probes.
Each probe has a five-second deadline, no retry, no account rotation, and no token refresh.
Offline mode makes no provider request.
Neither mode starts MCP, runs sandbox commands, repairs files, or starts a daemon.

The local disconnected panel uses `doctor.Diagnose` with the same row engine.
It MUST remain usable when startup itself fails.
Connected remote diagnostics describe the remote endpoint, never the GUI host.
Unavailable remote diagnostics cannot be replaced silently by local results.

The core method `dalgona/failures/list {cursor?, limit?}` returns `{records, nextCursor?}`.
It lists masked metadata summaries in reverse chronological order. Records with equal times sort by descending identifier.
Each summary is `{id, time, product, version, os, arch, class, tool, fingerprint, contentFree, reportable}`. `time` is a `Timestamp`.
The default limit is 50. The maximum is 100.
A full page includes `nextCursor`. The page after it can be empty.
The cursor freezes a listing boundary and expires after five minutes.
An expired cursor returns `expired`. A malformed cursor or a limit below 1 or above 100 returns `invalid_params`.

The core method `dalgona/failures/read {id}` returns the existing public `Record` schema.
Its masking, classification, bounds, and content-free fallback follow [failures.md](../../dal/spec/failures.md).
It MUST NOT include the local correlation sidecar or private replay inputs.
Downloading a record exports only those same masked public fields.
An identifier that is not 32 lowercase hexadecimal digits returns `invalid_params`. An unknown record returns `not_found`.
Both failure methods have the 10-second metadata deadline. An unreadable record store returns `unavailable`.

## R15. Consented reporting

The product extension `dalgona/reporting/read {method?}` returns:

```json
{
  "method":"app",
  "enabled":false,
  "available":true,
  "consentText":"exact substituted text",
  "textHash":"sha256",
  "consentReceipt":null,
  "authorization":"missing",
  "restriction":null,
  "queueCount":0,
  "uncertainCount":0
}
```

`method` is `app` or `gh` and defaults to the configured method.
`consentReceipt` is null or `{schemaVersion:1, time, method, textHash}`.
`authorization` is `ready`, `missing`, `expired`, or `unavailable`.
`restriction` is null or `{kind, until?, message}` using the reporter's existing bounded state.
`kind` is `stopped` for an HTTP stop latch or unreadable reporter state, `rateLimited` for a GitHub rate-limit wait, or `localLimit` for an exhausted daily cap.
`until` is a `Timestamp` and is present for `rateLimited` and `localLimit`.
`available` is false for an overridden home or an `unavailable` authorization.
App authorization is `unavailable` without the App client identifier. Gh authorization is `ready` when the `gh` executable resolves and `unavailable` otherwise. The read never runs `gh`.
`enabled` is true only when the configuration enables reporting with this method and a valid receipt for this method exists.
[internal/dalgona/daemon/native_reporting.go](../../../internal/dalgona/daemon/native_reporting.go) registers the three reporting methods. Enable and disable are receipt-covered mutations.

The product extension `dalgona/reporting/enable` accepts `{method, textHash, confirmation, operationId}`.
`confirmation` MUST equal the exact string `yes`. Any other value returns `permission_denied`.
The hash MUST match the current substituted consent text and selected method. A different hash returns `stale_revision` with the current hash as `currentRevision`.
The daemon writes the receipt durably before enabling configuration.
It then writes `failure_reports.auth` and `failure_reports.enabled` in one settings write.
A write failure leaves reporting off and returns `unavailable` with stage `consent` or `config`.
The result is `{consentReceipt, authorization}` with the stored receipt and current authorization state.

The native typed confirmation explicitly extends the existing terminal-only consent presentation.
It preserves the requirement for a deliberate person action and exact text.
Checkbox defaults, generic settings writes, project configuration, and environment variables cannot opt in.
Changing authentication methods requires a new receipt and cannot inherit old consent.

The product extension `dalgona/reporting/disable {operationId}` disables first and removes consent, App credentials, and queued excerpts.
It preserves local records, receipts, counters, and restriction deadlines.
The result is `{enabled:false, queuedReportsDeleted:true, publishedIssuesDeleted:false}`.
A failed configuration write returns `unavailable` with stage `config`. A failed removal returns `unavailable` with stage `consent`.
After each enable or disable call, the daemon closes its reporter and opens it again from the live configuration and receipt.
Enable therefore activates reporting without a restart. Disable deactivates it without a restart.

Reporter login uses R09 with the reporter target.
App mode retains its separate client identifier, device flow, repository checks, and restricted permission.
Gh mode uses only the existing explicit `gh auth token --hostname github.com --no-refresh` path.
The native client MUST display that acquisition notice before enabling gh mode.
There is no fallback, login, refresh, or inherited provider credential.

All queue, privacy, rate, restriction, and uncertain-POST rules remain those of [report.md](report.md).
Overridden homes and testing modes remain ineligible for remote reporting.
Neither restarting nor changing authentication clears an HTTP restriction.
The panel MUST show uncertain reports without offering an automatic duplicate submission.

The daemon also wires `dalgona/bug/bundle {threadId?, submit?, note?}` through `report.SubmitBugBundle`.
Local redacted bundle creation runs without network access when `submit` is `false`.
Remote submission to `gosuda/dalgona` runs only when `submit` is `true` and reporting consent and home eligibility hold.

## R17. Presets, usage, syntax, topology, LSP, and plugins

The RPC server serves `dalgona/preset/list`, `dalgona/preset/set`, `dalgona/role/set`, `dalgona/recipe/run`, `dalgona/usage/read`, `dalgona/flow/query`, `dalgona/symbol/search`, `dalgona/btw/ask`, `dalgona/thread/undoFiles`, `dalgona/thread/handoff`, `dalgona/topology/read`, `dalgona/thread/export`, `dalgona/bug/bundle`, and `dalgona/lsp/query`.
Every reply uses `rpc.Marshal` so empty arrays encode as `[]`.

`dalgona/preset/set` and `dalgona/role/set` MUST accept `global` or `thread` scope plus `reset` to restore `Inherited` defaults. `dalgona/recipe/run` MUST start built-in or `.star` workflows asynchronously. Live topology changes MUST emit flat `dalgona/topology/updated` notifications without nested wrapper shapes.

When running under the dalgona daemon, `dalgona/topology/read` merges the thread topology with any active `agent.TopologySnapshot` recorded for that thread.
The daemon wires an opt-in read-only LSP bridge in [lsp.go](../../../internal/dalgona/daemon/lsp.go) for `dalgona/lsp/query`.
The bridge pools long-lived server sessions by workspace root and command with bounded idle eviction and clean shutdown on daemon close.
Pooled sessions sync file text incrementally with `didOpen` and `didChange`.
When a query fails and the bridge retires its server, queued queries MUST NOT reuse that server.
A query that times out in the queue MUST NOT interrupt the active query.
The LSP reader handles server-to-client requests and notifications without matching them against pending client request identifiers.
When `[lsp].enabled` is `false`, no server matches the file language, or the configured binary is missing, `dalgona/lsp/query` MUST return `{available:false}`.
Every LSP query uses a short bounded timeout and MUST NOT block agent turns or send mutating requests.

The daemon wires Starlark plugin commands and hooks at the RPC boundary in [plugin_native.go](../../../internal/dalgona/daemon/plugin_native.go).
Starting a thread invokes `orchestrate.EmitSessionStart` when `session_start` hooks exist.
`dalgona/plugin/commands {}` returns `{commands:[{name, description}]}` from `orchestrate.PluginCommands`.
`dalgona/plugin/run {threadId, name, args?}` executes `orchestrate.RunPluginCommand` and returns `{status, prints, value?, error?}`.
For `dalgona/plugin/run`, an unknown thread returns `not_found` (`-32020`), and an unknown command returns `invalid_params` (`-32602`).
Thread state conflicts return `-32600`, cancellation or deadline expiry returns `cancelled` (`-32019`), and other runtime errors return `-32603`.

## R16. Deadlines, cancellation, and verification

Ordinary metadata reads have a ten-second deadline.
History and workspace pages have a thirty-second deadline.
A PTY read waits at most one second within the thirty-second page deadline.
The GUI applies a five-second request deadline to each PTY read.
Authentication uses its flow-specific limits.
Long runner operations report bounded progress and accept cancellation without inventing a successful rollback.

Native connections support the new notification `$/cancelRequest {id}` after `requestCancellation:1` negotiation.
`id` preserves the exact original JSON-RPC identifier type and value.
The server maps it only to an active request on that connection.
Unknown or completed identifiers are ignored.
Cancellation requests stop cancellable work and do not imply rollback of a dispatched effect.
After negotiation, `rpc.Conn` maps `$/cancelRequest` to the matching active request on that connection.
The request scope of a cancellable method then ends, and the method returns `cancelled`.
A deadline expiry also returns `cancelled`, with `stage:"deadline"` in the error data.

Every worker inherits its owning connection context unless the contract explicitly grants a reconnect lease.
Cancellation before effect returns `cancelled`.
Cancellation after dispatch follows R07 and may produce `unknown_outcome`.
No cancellation response may claim that a committed filesystem write, credential change, or cloud action was undone.

The native release MUST pass independent fixtures for every method family and all error variants.
Malformed sizes, foreign handles, cross-thread image reads, and stale binding revisions MUST fail before their effects.
Stream tests MUST cover snapshot races, coalescing boundaries, pending requests, and disconnect during mutation dispatch.
History tests MUST prove bounded reads on long threads and continuation within oversized turns.
PTY tests MUST split UTF-8 and escape sequences at every checkpoint boundary.
Auth tests MUST cover every provider and MCP resource mismatch without exposing secrets.
Reporting tests MUST prove receipt-before-enable ordering and unchanged restriction latches.

The implementation MUST update the affected core topic specifications in the same behavior change.
This native document does not silently redefine existing daemon, OAuth, runner, or reporter behavior for legacy clients.
