# Recovery

The agent core recovers a thread after a halt, Ctrl-C, SIGKILL, or host reboot. The journal is the authority. Recovery MUST read only the journal, the blob store, the runner, and the workspace files.

## When recovery runs

- dalgona MUST call `Host.Recover` at daemon start. It MUST recover every thread that has an open turn.
- dal MUST recover a thread when `Host.Resume` opens it.
- `Host.Recover` MUST NOT resume advisor child threads. The advisor runtime MUST resume them with `Host.ResumeWith` and the advisor tools and prompt.
- A damaged thread MUST open read-only up to its last good sequence. Recovery MUST NOT write to it.
- Recovery MUST NOT quarantine a mirror because another process holds its lock or access fails with a permission error.
- Once `Host.Close` starts closing, `Host.Start`, `Host.Resume`, and `Host.ResumeWith` MUST fail fast with `ErrClosed`.
- `Thread.Close` MUST cancel and drain active workers before stopping the thread actor loop so terminal events commit without deadlock.

## Folded state

The host MUST replay the journal through the event fold before it acts. Grants, read snapshots, runner bindings, advisor notes, and completed turns MUST fold over the full journal. Model context MUST use only the active path.

Read snapshots MUST be restored from their blobs in epoch and revision order. A snapshot that cannot be restored MUST be logged. It MUST NOT stop recovery. The exception is a snapshot whose masked bytes contain a secret placeholder that cannot be unmasked. That snapshot MUST abort the open with an error. That snapshot MUST NOT populate the snapshot store with placeholder text.

## Rules

Recovery MUST walk the tool calls of the last `assistant.message` of the open turn, in call order. Each call MUST match exactly one row.

|State at crash|Recovery|
|---|---|
|Turn open, no call pending|Rebuild the request from the folded active path and call the model again. Recovery discards streamed text that was not journaled.|
|Call with `tool.completed`, other than the next row|No action.|
|`tool.completed` of an edit call, no `tool.judged`|No action. Recovery MUST NOT call the decision model and MUST NOT journal `tool.judged`.|
|`approval.requested` without `approval.resolved`|Decide again. `auto`: static rules, then the [decider](approvals.md). `ask`: ask the clients again. If the sandbox is unavailable and the journal holds no `sandbox.chosen`, recovery asks the sandbox question first. With no subscribed client, that question declines the call as [the sandbox spec](sandbox.md) states. For every other call with no subscribed client, decline with `declined: no client could approve this call`. Recovery MUST reuse the existing request id.|
|`approval.resolved` with `decline` or `cancel`, no `tool.completed`|Journal `tool.completed` with `ok=false`, `recovered=none`, and the decline reason as output.|
|`approval.resolved` with `accept` or `accept_session`, no `tool.started`|Journal `tool.completed` with `ok=false`, `recovered=skipped`, output `skipped: the host restarted before this call ran`. The call MUST NOT run. A thread grant from `accept_session` stays in force because the fold records it at `approval.resolved`.|
|Assistant call with no approval and no `tool.started`|Same as the previous row: `recovered=skipped`, output `skipped: the host restarted before this call ran`.|
|`tool.started` for `ask`|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the host restarted before the user answered`. The question MUST NOT be asked again.|
|`tool.started` for `ratchet` with action `approve`|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the host restarted before the user answered`. The approval MUST NOT be asked again.|
|`tool.started`, class `read`|Run the call again. Journal `recovered=replayed`.|
|`tool.started`, class `edit`, no `files`|Plan and apply the edit again. Journal `recovered=replayed`.|
|`tool.started`, class `edit`, every file sha equals `post_sha`|Journal `ok=true`, `recovered=replayed`, output `the edit was applied before the host restarted`.|
|`tool.started`, class `edit`, every file sha equals `pre_sha`|Plan and apply the edit again. Journal `recovered=replayed`.|
|`tool.started`, class `edit`, any other mix|Restore each file whose sha equals `post_sha` from its `pre_blob` with the current file's mode (`0644` when the file is absent). Remove the file when `pre_sha` is empty. Journal `ok=false`, `recovered=interrupted`, output `interrupted: files changed during recovery: <paths>`. `<paths>` lists every file whose sha differed from `pre_sha`, joined with `, `.|
|`tool.started`, class `exec`, exit recorded|Complete with the recorded output, projected from the tail, and the exit code. Recovery MUST query the latest `tool.process_bound` identifier when present, or `call_id` otherwise. Journal `recovered=replayed`.|
|`tool.started`, class `exec`, process alive|Wait through the exec tool using the latest `tool.process_bound` identifier when present, or `call_id` otherwise. `runner.Start` with the same process id MUST be a no-op. Journal `recovered=replayed`.|
|`tool.started`, class `exec`, process gone without exit|Complete with the output read so far and the line `interrupted: the host restarted while this command ran; it may have partly run`. Journal `ok=false`, `recovered=interrupted`.|
|`tool.started`, class `exec`, no run record|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the host restarted while this command ran; it may have partly run`. The command MUST NOT run again.|
|`tool.started`, class `agent` (`task`)|Find the subagent through the call's `child.spawned`. If the subagent thread exists, resume it and wait for its final `turn.completed`. If only `child.spawned` exists, create the subagent with that id. If no `child.spawned` exists, nothing ran, so spawn it. A subagent with no user message gets the task prompt. Complete the call from the subagent's last successful `yield` (`{"data":…}` or `{"error":…}`), or after one `Call yield now: data on success, error on failure.` follow-up with `subagent ended without yield; last message: <first 2000 characters>`. If the follow-up turn failed, complete the call with `{"error":"child turn failed: <model>: <error>"}` instead. `<model>` is the model the journal records for that turn. Omit `<model>: ` when the journal records none. Prefix a yielded error the same way with its turn's model. A second subagent MUST NOT be spawned for the same call. Journal `recovered=replayed`.|
|`tool.started`, class `script` (`eval` or a plugin tool)|First apply this table to every in-flight call `<call_id>/<n>` of the run, so an interrupted nested call completes with `recovered=interrupted`. Then call the tool again with the same call id. The engine re-executes the pinned source with the pinned seed and replays recorded effects. An interrupted effect ends the run with status `indeterminate`. A run that already has `script.completed` returns its recorded outcome, and the engine does not run the source again. Recovery reuses an unresolved approval of a nested call and does not request it again. Journal `recovered=replayed`.|
|`tool.started`, class `remote`|Journal `ok=false`, `recovered=interrupted`, output `interrupted: the tool may have partly run`. The call MUST NOT run again.|
|`tool.started` for a tool that the thread no longer has|Same as class `remote`.|

The `task` row MUST restore `child.spawned.tools` before child execution.
The host MUST intersect that ceiling with currently available tools.
A missing legacy ceiling MUST fail closed with `agent: child tool ceiling unavailable`.
Legacy records without `tools` remain readable.
Each executing child MUST hold one root-owned slot until its turn ends or it stops.
Recovery MUST share an existing child's slot and MUST NOT charge another start.
An idle child MUST release its slot when the `task` call ends.
If the child remains busy on interrupt or timeout, the host MUST evict the slot once the child becomes idle.
Child turn waiters MUST observe `Thread.Done` and `Status.Closing`, unsubscribe on exit, and stop resubscribing once closing.

A background index build writes no journal event. A crash during a build leaves one generation directory, which the next publish removes.

Sha values MUST be SHA-256 of the file bytes, as lowercase hex. An absent file MUST have the empty sha.

An edit that recovery runs, replays, or completes MUST NOT be judged.

A call with `hashline.invocation_started` and no `tool.completed` MUST NOT match the `tool.started` edit rows. Recovery MUST NOT run it again and MUST NOT change its files. Recovery reads its invocation records, as [C16](hashline/hashline-common-v1.md#c16-invocation-identity-and-replay) states:

- With `hashline.invocation_settled`, recovery MUST journal the settled `ok`, output, spill, and metadata with `recovered=replayed`. The `hashline` object MUST carry `replayed=true`.
- Without it, recovery MUST journal `ok=false` and `recovered=interrupted`. The `hashline` object MUST carry status `indeterminate`, commit state `unknown`, reason `commit_unknown`, and the current state of each started file.

A `hashline-light` or `hashline-enhanced` call in the row `approval.requested` without `approval.resolved` comes from an earlier open, so its evidence expired. Recovery MUST NOT decide it again or run it. Recovery MUST journal `approval.resolved` with `decline` and the existing request id, then `tool.completed` with `ok=false` and reason `reference_expired`.

Recovery MUST NOT run the [turn review](edit-review.md).

A Cursor in-band call is journaled only after its `assistant.message`. A crash before that message repeats the model request, and the in-band call MAY run again.

After the calls are complete, recovery MUST continue the turn loop. The next model request MUST carry a result for every call.

A recovered turn MUST take its reasoning effort in this order: the `effort` field, a declared keyword `max`, the thread effort, then config `reasoning`. A stored effort of a top-level thread that the model's declared levels do not contain MUST be omitted from the request. The host MUST log `reasoning effort <x> is not supported by <model>; sent without effort`. A thread that is not top-level MUST follow the nearest-lower rule of [providers](providers.md).

The model, approval, and sandbox of a turn step MUST come from the last `user.message` on the active path that sets each field. A field that no such message sets MUST come from `session.created`. Thread-scoped preset and role overrides MUST fold from `thread.preset_set` and `thread.role_set` on the active path. Thread-scoped directory grants from `sandbox.root_granted` MUST fold over the full journal so they survive a restart. A fork copies the active path, so the fork MUST keep these values. A turn step MUST rebuild the tool set when its model differs from the model of the current tool set. The rebuilt tool set makes the edit style follow the model.

Recovery MUST start at most one worker per thread. A second resume of a thread that is already open MUST return the open thread and MUST NOT start another recovery.

## Crash loop

- A boot is one open of a thread whose turn is open. `Host.Recover`, `Host.Resume`, `thread/resume`, and a child open each count as a boot.
- The host MUST journal `turn.recovery` before it starts recovery on boots 1 to 3. `attempt` is the boot number.
- `turn.recovery` is advisory. It names no call, and the call table ignores it.
- On boot 4 the host MUST NOT journal a fourth `turn.recovery` and MUST NOT start recovery.
- On boot 4 the host MUST complete unfinished calls as `skipped` or `interrupted`. It MUST then journal `turn.completed` with status `failed` and error `recovery gave up after 3 attempts`.
- On boot 4 the host MUST NOT call the model and MUST NOT replay a call. The thread opens idle and accepts a new turn.
- Progress between boots MUST NOT reset the count. A new turn starts its own count.
- The open MUST NOT return before these records are durable.
- A failed append of these records MUST fail the open with the append error. Recovery MUST NOT start.
- The host MUST log `agent: recovery halted after 3 attempts` with the thread and turn when boot 4 closes the turn.

## Failure behavior

- A journal append failure during recovery MUST end the turn with status `failed` and the error text.
- An interrupt during recovery MUST end the turn with status `interrupted`. Unfinished calls MUST complete as `skipped` or `interrupted` before `turn.completed`.
- Cancellation waits on supervision and judge steps MUST preserve host closure, timeout, and user interrupt attribution.
- Recovery MUST NOT drop or rewrite a committed event.

## Image input

- Recovery MUST read each image of a turn from its blob.
- Recovery MUST NOT open the path of an image.
- A blob MUST match its SHA-256, its byte count, and its image type before the server sends it.
- A failed blob check MUST fail the turn with `agent: image blob <sha> does not match its journal record`.

## Undo files

- `Thread.UndoFiles` MUST inspect only the last completed turn on the active path.
- `Thread.UndoFiles` MUST refuse when any `exec` class tool started in that turn.
- Before writing any file, `Thread.UndoFiles` MUST verify every target file's live on-disk SHA-256 equals `post_sha` and every `pre_blob` matches `pre_sha`.
- On any drift, missing pre-image, or masked pre-image, `Thread.UndoFiles` MUST refuse atomically with zero partial writes.
- `Thread.UndoFiles` MUST check every target against the thread's current write boundary before reading target files.
- If any target is forbidden, undo MUST refuse the whole operation without writes and report the path and reason.
- A dry run MUST run all checks and write no files.
