# herdr integration

## Scope

`dal` and `dalgona` MUST report their own lifecycle to herdr under the agent author contract of herdr 0.9.5.
They MUST NOT need a herdr installer, hook, or plugin.
The preview-only OSC 7501 channel is out of scope.

One reporter in `cmd/internal/herdr` MUST serve both commands.
`Wrap(product, subagentPanes, backend)` MUST wrap the interactive TUI backend and return a backend.
The wrapper MUST use the `OnStatus` and `OnChildSpawned` hooks of `app.TUIOptions`.
It MUST keep any hook that the caller already set.
Only an interactive TUI run reports. Headless runs, tools, and child processes MUST NOT report.
User notifications, the title, graphics, and keyboard handling MUST stay as [tui.md](tui.md) defines them.

## Activation

The reporter MUST be active only when `HERDR_ENV` is `1`.
`HERDR_PANE_ID`, `HERDR_BIN_PATH`, and `HERDR_SOCKET_PATH` MUST also all be set and not empty.
Otherwise the reporter MUST run no command, and it MUST leave the hooks unchanged.

The reporter MUST run the executable that `HERDR_BIN_PATH` names, with an argument vector.
It MUST NOT search `PATH`, open the herdr socket itself, or build a shell command line.
The reporter MUST resolve a bare executable name against the working directory.
The command MUST inherit the process environment, so herdr finds its server through `HERDR_SOCKET_PATH`.
The pane in every command MUST be the value of `HERDR_PANE_ID`.

## Identity

`dal` MUST report `--source dal --agent dal`.
`dalgona` MUST report `--source dalgona --agent dalgona`.

## State reports

A state report MUST run this command:

```text
<HERDR_BIN_PATH> pane report-agent <pane> --source <product> --agent <product> --state <state> [--message <message>] --seq <seq> --agent-session-id <thread> [-- <resume command>]
```

The state MUST follow this table:

| TUI state | `--state` | `--message` |
|---|---|---|
| `running` | `working` | none |
| `awaiting approval` | `blocked` | `Approval required` |
| `awaiting input` | `blocked` | `Answer required` |
| any other state | `idle` | none |

The reporter MUST NOT report `done`.
The herdr server derives `done` itself from a finished idle state that the user has not seen yet.

For a local thread, the `--agent-session-id` value MUST be the thread ID.
For a remote thread, it MUST be `remote:<byte length of name>:<name><thread>`.
This value keeps a remote thread apart from a local thread with the same ID.

The resume command MUST reopen the reported thread:

- `dal`: `dal --resume <thread>`.
- `dalgona` on the local endpoint: `dalgona --local --resume <thread>`.
- `dalgona` on a remote endpoint: `dalgona --remote <name> --resume <thread>`.

Each string of the resume command MUST be a separate argument after `--`.
Before it sends a report, the reporter MUST check the resume command against the rules of herdr.
The command MUST hold 1 to 64 strings and at most 8192 bytes of valid UTF-8.
Each string MUST NOT hold a control character or an apostrophe.
The first string MUST be a bare command name.
A bare name holds only ASCII letters, digits, `_`, `-`, and `.`, and it does not start with `-`.
The herdr server rejects the whole report when the command breaks a rule.
In that case the reporter MUST send the state report without `--` and without the resume command.

## Sequence

`--seq` MUST be an unsigned 64-bit number.
Within one process, the sequence MUST grow with every report and release across threads and TUI runs.
The reporter MUST sample the wall clock in Unix nanoseconds when starting each command.
If the clock has not advanced past the last value, the reporter MUST use that value plus one.
After a backward clock step across a restart, herdr may ignore reports until the clock passes the previous value.

The journal sequence in `Status.Seq` MUST NOT become `--seq`.
It still orders status updates inside the client.

## Status filter

The TUI calls `OnStatus` only for the focused endpoint, as [tui.md](tui.md) defines.
A status without a thread MUST NOT be reported.
For the same endpoint and thread, a status equal to the last accepted status MUST NOT be reported.
For the same endpoint and thread, a status with a lower journal sequence MUST NOT be reported.
A different state at an equal journal sequence MUST be reported.
A status from another endpoint or thread MUST be reported, even when it repeats an earlier status.
A return of focus to an endpoint therefore reports that endpoint again.

## Thread switch and release

A thread switch MUST send a state report for the new thread with its resume command.
A thread switch MUST NOT release the pane.

The reporter MUST release the pane only when the TUI run ends, just before the process exits.
It MUST release only when this process sent at least one state report.
A signal that ends the TUI MUST NOT skip the release.
The release MUST run this command:

```text
<HERDR_BIN_PATH> pane release-agent <pane> --source <product> --agent <product> --seq <seq>
```

## Delivery

One worker for each TUI run MUST run the herdr commands in the background.
The hooks MUST return without waiting for herdr.
A failure MUST NOT block or slow a turn.
Each command MUST stop after 5 seconds.
The reporter MUST reject command output above 64 KiB on stdout.
On timeout, the reporter MUST stop the command and its process group.
If a command fails, the command runner MUST stop its process group and return the command error to the reporter.

While the worker is busy, only the newest status for each endpoint and thread MUST wait.
A replaced entry MUST move to the end of the queue.
The last delivered report therefore describes the latest focused endpoint.
The worker MUST hold at most 64 subagent pane requests, and it MUST drop any later request.

When the TUI run ends, the process MUST wait at most 5 seconds for the waiting commands.
After that wait, it MUST stop the command that still runs and skip the rest.
Then it MUST run the release with its own 5-second limit.
A full queue MUST NOT drop the release.

The reporter MUST log the first failure of a TUI run with `log/slog`.
It MUST NOT log any later failure of that run.
The reporter MUST NOT pass the error to the worker.

## Subagent panes

`[herdr] subagent_panes` is a `dalgona` boolean setting that defaults to `false`.
When it is `false`, the reporter MUST NOT open subagent panes.
`dal` has no pane support, because a second process cannot attach to its in-process thread.
Subagent panes MUST run only for the local endpoint.
A remote workspace path MUST NOT become the working directory of a local pane.

When enabled, the reporter MUST first run this command for each local subagent spawn:

```text
<HERDR_BIN_PATH> pane split <pane> --direction right --cwd <cwd> --no-focus
```

The split MUST target the reporter's own pane, never the pane that has focus.
The response MUST contain the string field `.result.pane.pane_id`.
The reporter MUST parse the response with a token decoder, never with reflection-based JSON decoding.
A malformed response MUST count as a failure, and the reporter MUST then run no further command for that subagent.

The reporter MUST then run this command, with the text after the pane as one argument:

```text
<HERDR_BIN_PATH> pane run <subagent-pane> "dalgona --local --resume <subagent-thread>"
```

The herdr server types that text into the shell of the new pane.
The subagent thread ID MUST therefore be a bare name.
Otherwise the reporter MUST run no command for that subagent and MUST count a failure.

## Not in scope

`herdr agent start` and guarded prompts accept only agent kinds that herdr compiles in.
Registering `dal` and `dalgona` as known kinds needs a pull request to herdr.
That change waits for the decision of the user.

## Sources

- [herdr agent author guide](https://herdr.dev/docs/add-herdr-support/), `add-herdr-support.mdx:17-99` at tag `v0.9.5`.
- herdr `v0.9.5` sources: `socket-api.mdx:608-707,753-771`, `agent-automation.mdx:76-82`, `src/app/api/panes.rs:1554-1699,1890-1910`, and `src/agent_resume.rs:7-8,56-88`.
