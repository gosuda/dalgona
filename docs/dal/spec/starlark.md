# Durable Starlark

This specification defines package `internal/dal/script`: the shared run engine, the `eval` tool, and tool modes. Battery-only adapters for plugins, workflows, and the agent extension live in `internal/dalgona/orchestrate`. The shared host `internal/dal/scripthost` exposes only `eval` through `NewEffects`. The standard library is defined by `internal/dal/script/stdlib`.

## Dialect

A script MUST parse with `syntax.FileOptions{Set: true, While: true, TopLevelControl: true, GlobalReassign: true, Recursion: true}`. A run MUST stop with status `limit_exceeded` after 1,000,000,000 execution steps. A done context MUST cancel the Starlark thread.

When the last top-level statement is an expression, its value MUST be the run result. Otherwise the result MUST be `None`. The result MUST encode as JSON. A result that does not encode MUST fail with code `result` and stage `result`.

`print` MUST append each line to the run prints. Prints MUST stop at 1000 lines or 64 KiB. After the limit, `truncated` MUST be `true`.

## The Effects seam

The agent host implements one interface. It is built from small interfaces that each name one behavior.

```go
type Journal interface {
	Started(start RunStart) (RunStart, *Outcome, error)
	Lookup(run string, n int) (Recorded, bool)
	Record(slot Slot, result jsontext.Value) error
	Completed(run string, outcome Outcome) error
}
type ToolCaller interface {
	CallTool(ctx context.Context, slot Slot, name string, args jsontext.Value) (jsontext.Value, error)
}
type Children interface {
	Spawn(ctx context.Context, slot Slot, prompt string, opts SpawnOpts) (string, error)
	Wait(ctx context.Context, ids []string) ([]string, error)
}
type Judger interface {
	Judge(ctx context.Context, slot Slot, req JudgeRequest) (jsontext.Value, error)
}
type Logger interface {
	Log(run, msg string)
}
type Effects interface {
	Journal
	ToolCaller
	Children
	Judger
	Logger
}
```

- `Started` MUST journal `script.started` when the run id is new in the open turn and return the given start. For a known open run id it MUST NOT journal and MUST return the pinned start. A known run id that completed earlier in the same open turn MUST return its recorded outcome. That outcome applies only when the request has the same entry point, source, and arguments. The engine MUST NOT run the source again. A different request with that run id MUST fail as a duplicate run id. A run id from a prior turn MUST start fresh. The recorded outcome has the status that the run ended with. A completed run has the value. A failed or stopped run has the code, the message, and the stage. It has no prints. The engine MUST execute the pinned `Source` with the pinned `Seed`.
- `Lookup` MUST return the recorded effect `n` of a run in the open turn. `Recorded.Interrupted` MUST be `true` when the effect started and its outcome is unknown after the host applied the recovery table. `Recorded.Error` MUST hold the failure text of a failed effect. `Recorded.Denied` MUST be `true` only for a recorded denial.
- `Record` MUST journal `script.effect` with `run_id`, `n`, `op`, `args_sha`, and `result`. The engine calls `Record` for `time`, `sleep`, and `judge`.
- `Completed` MUST journal `script.completed` for the run: `ok` and `value` for status `completed`, otherwise `ok=false` and the error message. The engine MUST call it once when any started run ends: an eval cell, a plugin tool, hook, or command, and a workflow. The host MUST cut an error message longer than 64 KiB, as [Event journal](journal.md#script-errors) defines. The host MUST cut the `error` of a recorded denial in the same way.
- `CallTool` MUST run the tool through approvals and the thread's runner. It MUST journal `tool.started` and `tool.completed` with `call_id = "<run>/<n>"`. A later `Lookup` of that index MUST return the recorded value. A tool failure MUST return an error. A denial MUST wrap `script.ErrDenied`.
- `Spawn` MUST journal `child.spawned` with `call_id = "<run>/<n>"`. A later `Lookup` MUST return the subagent id as a JSON string.
- `Wait` MUST return the final text of each subagent, in input order.
- `Judge` MUST ask the decider for `req.Model`, or for the resolved `[approval_decider] decider` when the model is empty. It MUST return `{"answers": <question map>, "model": <answering model>, "fallback": <primary and failure>}`. `fallback` MUST be omitted when empty. Each answer has `choice`, `noul`, `score`, `probabilities`, and `confidence` as the answer has them.

## Effects and replay

Each effect MUST get an index `n` when the script submits it. The first effect of a run is `1`. Concurrent effects MUST keep their submission index, so they replay in the same slots.

| Builtin | `op` | Arguments hashed |
| --- | --- | --- |
| `ctx.tools.<name>(**kw)` | `tool:<name>` | the keyword arguments as one JSON object |
| `ctx.spawn` | `spawn` | `{"prompt","runner","model"}` |
| `time.time()` | `time` | `null` |
| `ctx.sleep(s)`, `time.sleep(s)` | `sleep` | the duration in nanoseconds |
| `ctx.judge`, each `ctx.judge_batch` item | `judge` | `{"state","questions","model"}` |

`args_sha` MUST be the lowercase hex SHA-256 of the argument bytes (`script.ArgsSHA`). `ctx.wait` and `ctx.log` MUST NOT take an index.

For each effect the engine MUST call `Lookup` first:

- No record: the effect MUST run live.
- A record with a different `op` or `args_sha`: the run MUST stop with status `failed`, code `nondeterminism`, and message `nondeterminism at effect <n>: recorded <op>, got <op>`.
- `Interrupted`: the run MUST stop with status `indeterminate`.
- `Denied`: the run MUST stop with status `denied`. Any other `Error`: the effect MUST fail with that text.
- Otherwise the effect MUST return the recorded result and MUST NOT run again.

`sleep` MUST record the absolute wake deadline in Unix nanoseconds before it waits.
The duration and any new deadline MUST each fit in a signed 64-bit count of nanoseconds.
On overflow, the call MUST raise a run error without recording a sleep or waiting.
A replayed sleep MUST use the recorded deadline without computing a new one.

## The ctx object

Workflows and `eval` cells have `ctx` and `tools` (the same as `ctx.tools`). Plugin functions receive `ctx` as the first argument.

- `ctx.tools.<name>(**kw)` and `ctx.tools["<name>"](**kw)` MUST call the tool. Positional arguments MUST fail. A failed call MUST stop the script.
- `ctx.try_call(op, *args, **kw)` MUST return `struct(ok, value, error)`. It MUST NOT catch a denial, `scope_exceeded`, cancellation, nondeterminism, an interrupted effect, or a step limit.
- `ctx.scope(limit)` MUST accept a limit from 1 to 64. `scope.tools.<name>(**kw)` MUST submit the call and return `None`. At most `limit` calls MUST run concurrently. `scope.all()` MUST wait for every submitted call and return the results in submission order. A failed call MUST raise the first failure in submission order. A scope MUST hold at most 4096 pending calls.
- `ctx.spawn(prompt, runner = None, model = None)` MUST return the subagent id. At most 4 subagents MUST run concurrently. A spawn MUST wait while 4 subagents run. Closing a subagent MUST free its slot. A subagent MUST hold its slot until its turn ends or the subagent stops. A call from a subagent thread or an advisor thread MUST fail with `agent: subagents cannot spawn subagents`. That call MUST start no subagent.
- The `task` tool and `ctx.spawn` `model` MUST be a role (`default`, `slow`, `smol`, `advisor`) or a catalog model `<provider>/<model>` with an optional `:<effort>` suffix.
  The provider MUST have a usable credential and its loaded catalog MUST list the model and effort.
  A model effort suffix MUST be `auto`, `low`, `medium`, `high`, or `xhigh`, except where `max` is permitted.
  Scripts using `ctx.spawn` and user mentions MAY also select `max` through a model suffix.
  The model-facing `task` tool MUST reject `max` in either `effort` or the model suffix with a typed error listing allowed levels.
  Any other value MUST fail with a typed error that names the value and says to run `<product> models`.
  When the catalog cannot be loaded, the call MUST fail.
- `ctx.wait(ids)` MUST return a list of final texts.
- `ctx.sleep(seconds)` MUST accept non-negative finite seconds within the [sleep limits](#effects-and-replay).
- `ctx.log(msg)` MUST pass the message to `Log`.
- `ctx.judge(state, questions, model = None)` MUST return `struct(answers, model, fallback)`. `answers` maps each question name to its answer. The state MUST be a string, dict, or list. Each question MUST be a dict with `type` `choice`, `noul`, `bool`, or `score`. `bool` MUST be sent as `noul`. A `choice` answer is `struct(choice, probabilities, confidence)`. A `noul` answer is `struct(noul)`. A `score` answer is `struct(score, probabilities, confidence)`. A missing field MUST be `None`. `model` MUST be the answering model. `fallback` MUST be the primary model and its failure, or an empty string.
- `ctx.judge_batch(states, questions, concurrency = 8, model = None)` MUST return one `struct(answers, model, fallback, error)` per state, in input order. `concurrency` MUST be from 1 to 64. An item failure MUST set `error` to a string and `answers`, `model` and `fallback` to `None`. Invalid questions, an invalid concurrency, and each stop condition listed for `ctx.try_call` MUST raise. A batch MUST hold at most 4096 states.

## The eval tool

`eval` has class `Script`. Its arguments MUST be `{"code": str, "lang"?: "star"|"js", "uses"?: [str], "data"?: any}`. Another field MUST fail with code `invalid_args` and stage `args`.

`lang` MUST default to `star`. A `lang` value outside `"star"` and `"js"` MUST fail with code `invalid_args` and stage `args`.

A cell MUST see `ctx`, `tools`, and `data`. `data` MUST be `None` when absent. A cell MUST NOT keep globals for the next cell. Each call MUST be a durable run with `run_id = call_id`.

A `data` value that cannot decode MUST fail with status `failed`, code `invalid_args`, and stage `args`.

`uses` lists tool names. The allow list MUST be `[eval] uses` when that key is set. Otherwise it MUST be every tool a cell reaches. A cell without `uses` MUST get the whole allow list. A `uses` entry outside the allow list MUST stop the cell before it runs, with status `denied`, code `scope_exceeded`, and stage `uses`. A call to a tool outside the cell's list MUST stop the cell with status `denied` and code `scope_exceeded`. `uses` does not limit `ctx.spawn`, `ctx.wait`, `ctx.judge`, `ctx.judge_batch`, `ctx.sleep`, or `ctx.log`.

A cell MUST NOT reach `eval` or `yield`. A cell MUST stop at its 1025th tool call with status `limit_exceeded` and code `limit_exceeded`. The first 1024 calls MUST run.

The `eval` description MUST show a Starlark keyword call. For undefined bare dictionary keys matching tool parameters, Starlark cells MUST suggest keyword arguments. For undefined `undefined`, `null`, `true`, or `false`, they MUST suggest `None`, `True`, and `False`. Both hints MUST share one line after the parse diagnostics.

The reply MUST be:

```json
{"invocation_id": "<call id>", "status": "completed", "value": 42, "prints": {"lines": [], "truncated": false}}
```

`status` MUST be one of `completed`, `failed`, `denied`, `cancelled`, `limit_exceeded`, or `indeterminate`. `value` MUST appear only when the status is `completed`. Otherwise `error` MUST appear as `{"code", "message", "stage"}`.

| Code | Status | Stage |
| --- | --- | --- |
| `invalid_args` | `failed` | `args` |
| `syntax` | `failed` | `parse` |
| `scope_exceeded` | `denied` | `uses` or `run` |
| `denied` | `denied` | `run` |
| `cancelled` | `cancelled` | `run` |
| `limit_exceeded` | `limit_exceeded` | `run` |
| `indeterminate` | `indeterminate` | `run` |
| `nondeterminism` | `failed` | `run` |
| `journal` | `failed` | `run` |
| `error` | `failed` | `run` |
| `result` | `failed` | `result` |

The status, error code and stage MUST describe the same outcome, even if an interrupt arrives while formatting the error.
`tool.Result.OK` MUST be `true` only for `completed`.

## JavaScript cells

A `lang` of `"js"` MUST run `code` as ECMAScript 2023 on an embedded QuickJS engine. The run MUST journal the same effects as a Starlark cell. Starlark MUST remain the default eval language.

A JavaScript cell MUST see `ctx`, `tools`, `data`, and `console`. `data` MUST be `null` when absent. The completion value of the source, as `eval` computes it, MUST be the result. A non-JSON result MUST encode as `null`.

`console.log` MUST write print lines. `tools.<name>(arg)` MUST call the tool with `arg` as the one JSON argument object, defaulting to `{}`. `ctx.tools` MUST be `tools`. Every call MUST journal the `tool:<name>` effect and MUST replay it on recovery.

The `ctx` surface MUST be `ctx.log(msg)`, `ctx.sleep(seconds)`, `ctx.spawn(prompt, opts?)`, `ctx.wait(ids)`, `ctx.judge(state, questions, model?)`, `ctx.judgeBatch(states, questions, model?)`, and `ctx.tryCall(fn, arg)`. `ctx.tryCall` MUST return `{ok, value, error}` and MUST rethrow a stop condition. JavaScript cells MUST NOT provide `ctx.scope`, and their calls MUST run serially.

`ctx.judge` MUST take `questions` as a JSON object in the same shape Starlark requires. `ctx.judgeBatch` MUST return one `{answers, model, fallback, error}` object per state, in input order.

A syntax error MUST fail with code `syntax` and stage `parse`. A source that cannot compile MUST fail the same way. The same statuses, codes, limits, `uses` checks, and `waitsForUser` denials MUST apply as for Starlark cells.

A JavaScript cell MUST run with at most 5000 stack slots and 256 MiB of memory. A cell past its limits MUST fail. A JavaScript run MUST stop with status `limit_exceeded` and code `limit_exceeded` after 30 seconds of eval time.

JavaScript `ctx.sleep` MUST accept both integer and fractional seconds. The eval time limit MUST apply during sleep and host calls. An earlier caller interrupt MUST retain status `cancelled`.

`Math.random` MUST draw from a generator seeded with the pinned run seed. `Date.now` and a no-argument `Date` constructor MUST read the journaled `time` effect.

## Tool modes

| Mode | Model-visible tools | Default allow list |
| --- | --- | --- |
| `normal` | every tool | every tool except `eval` and `yield` |
| `eval-first` | `read`, `search`, `patch` or `apply_patch`, `exec`, `ask`, `ratchet`, `yield`, `eval`, in this order, each where the thread registers it | every tool except `eval` and `yield` |
| `eval-only` | `ask`, `ratchet`, `yield`, `eval`, in this order, each where the thread registers it | every tool except `eval` and `yield` |

`ModelTools` MUST return the visible list. `FoldedTools` MUST return the other tools. The `eval` description MUST end with one line `<name>: <first description line>` per folded tool. `CheckDirect` MUST fail a direct call to a hidden tool with `tool <name> is not available in tool_mode <mode>; call it from eval`. Every tool except `eval` and `yield` MUST be reachable inside cells. A cell call to `ask`, or to `ratchet` with action `approve`, MUST be refused with status `denied` and code `scope_exceeded`. The message MUST be `tool <name> needs the user and runs only as a direct call`, where `<name>` is `ask`, or `ratchet approve`. `yield` MUST stay a direct call in every tool mode, because a nested `yield` ends a child before its cell returns.

In mode `ask`, a cell call to `task` MUST NOT prompt the user, because the gate accepts class `agent` by `mode:ask`, as [approvals.md](approvals.md) states. A call of the child that `task` starts MUST NOT inherit this acceptance.

## Workflows

`RunWorkflow` MUST run a file as a durable run. It MUST predeclare `ctx`, `tools`, and `args`, the decoded JSON arguments or `None`. Every tool except ask and ratchet with action approve MUST be reachable and allowed. The engine calls `Completed` with the returned `Outcome`. `Outcome.Reply` MUST encode the reply shape above.

A workflow whose `args` cannot decode MUST fail with status `failed`, code `invalid_args`, and stage `args`.

`dalgona run <file.star> [--arg k=v ...]` MUST read the file in the client and call the daemon method `dalgona/script/run` with `{"entry", "source", "args"?, "cwd"}`. `entry` is the path as typed. `cwd` is the client's working directory. Each `--arg k=v` MUST become member `k` of one `args` object. The value MUST be the JSON value when `v` is valid JSON. Otherwise it MUST be the string `v`. Without `--arg`, `args` MUST be absent and the script MUST see `None`. Another argument shape MUST exit with code 2 and the usage line.

The daemon MUST start a new thread with `cwd` and the configured model, approval, and sandbox. The run id MUST be the thread id. The run MUST execute inside one turn: `turn.started`, then one `user.message` of kind `prompt` with the verbatim text `dalgona run <entry>`, then the run's events, then `turn.completed`. This message marks a workflow turn. No other event kind marks it. The turn MUST NOT call the model, also after recovery. Tool calls MUST pass the approval gate of the thread. A client disconnect MUST interrupt the turn.

Recovery of an open workflow turn MUST first apply the recovery table to each in-flight call under `<run>/`. It MUST then re-run the pinned `script.started` of the run with replay, so recorded effects are not run again. When the run already has `script.completed`, recovery MUST end the turn as `completed` without running it. When the turn has no `script.started` for the run, recovery MUST end the turn as `interrupted`. An open turn with an `assistant.message` is a model turn, even when its prompt starts with `dalgona run `.

The reply MUST be `{"exitCode", "output"}`. `output` MUST hold each print line followed by a newline. For status `completed`, `exitCode` MUST be `0` and `output` MUST end with the result JSON and a newline. Otherwise `exitCode` MUST be `1` and `output` MUST end with `workflow <status>: <message> (<code> at <stage>)`. The client MUST write `output` to stdout and exit with `exitCode`.

## Plugins

`LoadPlugins(home)` MUST load `<home>/plugins/*.star` in name order. It MUST keep every valid file. It MUST return one error per failing file, prefixed `plugin <file>: `.

The top level MAY call only these registration builtins:

- `tool(name, description, params, impl)`: `params` MUST be a dict JSON Schema. `impl(ctx, **args)` runs the tool.
- `command(name, description, impl)`: `impl(ctx, args)` receives the argument string.
- `on(event, impl)`: `event` MUST be `session_start`, `tool_call`, `tool_result`, or `turn_end`. `impl(ctx, event)` receives the event payload.

Each effect at load time MUST fail with `effects are not allowed at load time`. A tool or command name MUST be unique across files.

Each plugin call MUST be a durable run. Its source MUST be the defining file. The engine MUST re-execute that source with load-time rules, then call the registered function with the same kind, name, and function name. A plugin tool MUST have class `Script` and `run_id = call_id`. A hook run MUST use `run_id = <runID>/hook:<file>:<fn>`.

`ToolCall` MUST run every `tool_call` hook in load order and MUST return every hook failure joined. A hook failure MUST count as no opinion for that hook only and MUST NOT skip later hooks. A hook MUST return `None`, `{"decision": "allow"}`, or `{"decision": "deny", "reason": str}`. The first `deny` MUST win. Otherwise the first `allow` MUST win. `HookDecision.By` MUST be `hook:<file>:<fn>`. The host MUST journal it as `approval.resolved` with that `by`. Any other result MUST fail with the hook name. `Emit` MUST run `session_start` and `turn_end` hooks in load order and MUST return every hook failure joined. A hook failure MUST NOT skip later hooks. `Emit` MUST refuse each other event and MUST start no run for it.

`ToolResult` MUST run every `tool_result` hook in load order after a tool call returns. The payload MUST be `{"call_id", "tool", "args", "output", "is_error"}`. `output` MUST be the output text of the call. `is_error` MUST be `true` when the call failed. A `tool_result` hook run MUST use `run_id = <call_id>/tool_result/hook:<file>:<fn>`. A hook MUST return `None` or `{"context": str}`. Any other result MUST fail with the hook name. A result with a `decision` key or an `output` key MUST fail. A `tool_result` hook MUST NOT accept a call, decline a call, or change the output of a call. `ToolResult` MUST return one `HookContext` for each hook that returns a `context` with text, in load order. `HookContext.By` MUST be `hook:<file>:<fn>`. `HookContext.Text` MUST be the `context` string. `None` and an empty `context` MUST add no `HookContext`. A hook failure MUST add no `HookContext` for that hook only and MUST NOT skip later hooks. `ToolResult` MUST return every hook failure joined. The agent MUST call `ToolResult` once for each tool call that runs, after the tool returns and before the host journals its `tool.completed` event. This includes a nested call from an `eval` cell. The host MUST deliver each `HookContext` to the model as an `advisor.note`. Its `advisor` MUST be `HookContext.By` and its `note` MUST be `HookContext.Text`. Its `severity` MUST be `concern` and its requested delivery MUST be `steer`. Its `review_seq` MUST be the journal head after the hooks run. A hook failure or a delivery failure MUST be logged and MUST NOT change the result of the call.

Each `tool_call` hook and each `tool_result` hook MUST run under its own deadline. The deadline MUST be 5 seconds unless `internal/dalgona/orchestrate.Config.HookTimeout` sets another duration. A hook that runs past its deadline MUST stop. Its failure text MUST be `plugin <file> hook timed out after <duration>`. A timed-out `tool_call` hook MUST count as no opinion. The approval gate MUST log the failure and MUST continue with the next hook or gate step. A timed-out `tool_result` hook MUST add no `HookContext`. A plugin tool and an `eval` cell MUST inherit the deadline of the tool call that runs them. They MUST NOT add a deadline of their own. A `turn_end` hook MUST keep the 30 second deadline of the turn. The host adapter in `internal/dalgona/orchestrate` MUST wire `Plugins.Commands`, `RunCommand`, and `EventSessionStart`.

## Shared compiler and built-in recipes

`internal/dal/scripthost` MUST provide the declarative DAG compiler and execution runtime for built-in recipes (`boost`, `teamwork`, `swarm`) and workspace `.star` files. `dal run <target> [--arg k=v ...]`, `dalgona run <target> [--arg k=v ...]`, and `/run <target> [prompt]` MUST dispatch through this shared engine.

An absolute `.star` target MUST resolve its directory through symlinks and short names before the workspace check. A target whose directory cannot resolve MUST fail.

Child spawning MUST enforce `maxChildren = 4` with FIFO slot parking when all slots are busy. The `"post"` tool MUST stay exempt from child tool ceilings. `Postbox` routing MUST stay scoped to threads within the same orchestration run.

Persisted `script.started` and `script.completed` events and their blobs MUST mask registered secrets before writing to storage. Empty-writes DAG nodes MUST run with read-only child authority. Cancelled supervision MUST interrupt and drain the child thread before returning. External turn recovery MUST return the recorded failure error when `script.completed` has `OK == false`. Writing DAG nodes in `internal/dal/scripthost` MUST run inside isolated git worktrees and MUST verify every touched path against declared `writes` claims before atomic patch application. Non-git workspaces MUST fail closed when a recipe declares writing nodes.

The built-in `boost` verifier MUST run checks in an isolated worktree and claim only `.dalgona-verify/**`. The runner MUST discard verifier scratch changes after checking the claims. Planning and critique nodes MUST remain read-only. A failed or interrupted child turn MUST fail its node before the runner accepts output, applies changes, or schedules dependants. A failed child turn's node error MUST carry the same `child turn failed: <model>: <error>` text as the `task` result.

Each dependency MUST contribute at most 16384 bytes to a worker prompt. The runner MUST cut valid UTF-8 only between characters. The worker's dependency map MUST keep the full output.

After interruption, the runner MUST stop dispatching queued nodes and wait for active workers. An interrupted or failed wave MUST NOT publish its outputs. Earlier completed waves MUST keep their outputs. An interruption MUST NOT count toward the worker's repeated failure limit. The final topology MUST mark unfinished nodes as stopped and retain completed and failed states.

Before spawning a writer, the standalone runner MUST record its worktree path, creation identity and base commit. Recovery of an unapplied wave MUST collect the patch from that same worktree against the recorded base and check the original write claims. Missing or mismatched worktrees MUST fail the run. A replacement at the same path and commit MUST NOT qualify as the original worktree. Recovery MUST NOT pair an earlier yield with a fresh worktree. The runner MUST record successful wave application before removing its worktrees so later recovery can reuse outputs without applying those patches again. If recording fails, the runner MUST retain the original worktrees.

A node schema MUST validate the yielded data, not its transport envelope. The runner MUST treat plain assistant text as the node output.
