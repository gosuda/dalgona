# llmstub test support

## Invariant

The scripted server in `llmstub` MUST use only the standard library. It MUST NOT import any package of this module. Inside this module, only test files and the command `llmstub/cmd/llmstub` MAY import it. The package is public, so this rule cannot bind another module. An outside module MAY import it, for example to script a provider in its own tests.

## Scope

This decision covers `llmstub`, its command `llmstub/cmd/llmstub`, and every test file that imports it. `dal/model/chatcompat/llmstub_test.go` checks the chat-completions decoder against stub frames. `internal/dal/e2e` and `internal/dalgona/e2e` drive the stub from fixtures in their `testdata` directories. `internal/dal/app/edit_judge_test.go` runs one patch turn on `dal` and `dalgona` hosts against the stub, and `internal/dal/app/failure_log_test.go` records tool failures on both hosts. `internal/dal/e2e/tui_pty_unix_test.go` builds the command for terminal tests. [Public packages](public-packages.md) places the package at the module root.

## Enforcement

The `llmstub-leaf` depguard rule in `.golangci.yml` rejects every module import in the package and its command. Its test files are exempt, because `live_login_test.go` reads the stub with the `openai` adapter. The `llmstub-tests-only` rule rejects the package in every non-test file except the command. The leaf and wire rules also reject it in their test files. `just lint` runs these rules.

`llmstub/llmstub_test.go` checks script parsing, bearer authentication, unmatched requests, once turns, client cancellation of a delay, the model list, and the record line. It also checks the 404 path answer, the 405 method answer, and the 401 token answer. The command tests in `llmstub/cmd/llmstub` start the server from the small script in `llmstub/testdata/script.json` and check the key requirement, serving, and shutdown on cancel. `TestLiveModelListAnswersTheOpenAIKeyCheck` in `llmstub/live_login_test.go` builds a two-model inline script and reads it with the real `openai` adapter and the `/login` key. It expects `qwen-test` and `qwen-small`, and it expects `http 401` for another key. The two workspace behavior tests now live in `internal/dal/e2e`, which owns the shared turns. `TestLiveWorkspaceFailOutputIsExecutable` checks that `fail-output.sh` has the owner execute bit and that `a.txt` has none. `TestLiveWorkspaceFailOutputFollowsTheT12Contract` runs the script and checks exit status 3, the lines 1 to 30 on standard output, and `boom` on standard error. `TestLiveSessionDriftNamesMissingAndUnrowedTurns` in `llmstub/live_session_test.go` is the negative control of the drift check. It checks that the drift check reports a turn that a row names and the script lacks, and a script turn that no row drives. It also checks that a consistent table reports none. `dal/model/chatcompat/llmstub_test.go` checks that the chat-completions decoder reads a tool call, a reasoning stream, a `Retry-After` delay, and an error frame from the stub. `TestEditJudgeOnlyInDalgona` in `internal/dal/app/edit_judge_test.go` checks that the stub receives the judge requests of a `dalgona` host and none from a `dal` host. `just test` runs these tests.

## Rejected alternatives

- An exported test constructor in `dal/model/chatcompat`. It lost because the decoder test would depend on an unused exported surface while leaving a second copy of the frame format.
- Fake stream bodies copied into each test file. It lost because every copy has to follow the decoder, and the copies drift when the decoder changes.
