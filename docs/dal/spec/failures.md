# Failure records

The failure package owns bounded masked records of product failures. It has no network imports. `dal` links it directly. Records and capture MUST land atomically with correlation, bounds, and refusal behavior. No landed revision may expose records without those contracts.

## Classification

The closed `Class` values are `panic`, `tool`, `model`, `journal`, and `runtime`. A person decline, cancellation, interrupted turn, skipped call, or permission refusal is not a failure. Expected invalid tool input, missing requested files, and edit conflicts are ordinary tool results. An ordinary nonzero command exit is not a product failure unless the exec tool itself failed. Classification uses typed provenance, never message matching.

Local capture includes side-conversation failures. Remote reporting excludes them. One terminal model failure is captured after retries and failover finish.

HTTP `413` responses and provider context-limit phrasings classify as context overflow for compaction rather than immediate terminal failure. Empty-reply retries MUST NOT replay once in-band calls commit, while provider and overflow retries MUST NOT replay once assistant deltas or in-band calls commit. Review and subagent failures preserve `ErrClosed` shutdown, `DeadlineExceeded` timeout, and turn interrupt attribution.

## Capture

The host opens the store under `<home>/failures` for both `dal` and `dalgona`, with the auth store as masker. If the store cannot open, the host logs `failure log unavailable; failures are not recorded` and captures nothing, but it still contains panics. A tool marks its own failure with the typed result kind `internal`. The `tool.completed` event then carries `failure` `internal`. Each record keeps the session, turn, and call ids that apply in its correlation sidecar.

Tools mark only their own machinery. `exec` marks a missing runner, a process that cannot start, and a failed output read. A kill-guard refusal or a sandbox downgrade refusal stays ordinary. `web_fetch` and `search` mark failures to start, wait for, or read their helper subprocess. `ask` marks a failed question delivery. `patch` and `rewrite` mark a commit that ends as `write_error` or `indeterminate`, unless the cause is a refused or missing requested path. A cancelled call or one past its own deadline is never marked.

| Class | Capture point | Failing step |
|---|---|---|
| `tool` | A tool result of kind `internal` | Converted from the recorded call |
| `panic` | A panic in a tool run or edit apply completes the call as failed with `failure: recovered panic` and kind `internal`, and the turn continues. A panic in turn setup or the turn loop ends the turn `failed` with `failure: recovered panic`. A panic in a provider stream ends the turn `failed` with `model: provider panicked` and keeps the provider frames. A panic in a thread actor closes that thread, which can be resumed from its journal. The host keeps serving other threads in every case. | `failure case unavailable: panic has no completed tool call` |
| `model` | The terminal provider error, empty response, or repeated overflow of a turn that was not interrupted | `failure case unavailable: provider failures cannot be replayed` |
| `journal` | The first failed journal append of a session in one host process, except cancellation | `failure case unavailable: environment and external state are not recorded` |
| `runtime` | The crash-loop breaker abandons a turn after three recovery attempts | `failure case unavailable: sandbox and process state are not recorded` |

Advisor sessions capture with origin `side`. Other sessions capture with origin `main`. The host calls the product sink once after each committed record. `dalgona` passes the consented reporter queue and `dal` passes none. A refused capture, such as a failed write, is logged and never reaches the sink.

The store MUST check the record and its local correlation file before it removes older records. An unreadable or conflicting destination MUST stop capture. A retry MUST restore a missing file without announcing a new failure. New records and retries MUST enforce the same retention limits, even if an interruption left both files in place. A local correlation file without a public record MUST count toward the byte limit. Retention MUST NOT remove that file on its own. If a selected public record disappears or changes identity, retention MUST report the conflict before removing its local correlation file. The store MUST NOT evict older records if publication fails. A failed write MUST NOT expose an incomplete record or replace another occurrence’s files.

## Record shape

```go
type Class string
type Origin string

type Frame struct {
    Function string
    File     string
    Line     int
}

type Record struct {
    SchemaVersion int
    ID            string
    Time          time.Time
    Product       string
    Version       string
    OS            string
    Arch          string
    Class         Class
    Tool          string
    Error         string
    Stack         []Frame
    Args          string
    Output        string
    Fingerprint   string
    ContentFree   bool
    Reportable    bool
    FailingStep   *FailureStep
}
```

`Build` takes an `Input` with id, time, product, version, class, tool, error, frames, args, output, workspace, origin, correlation, and failing step, plus a `Masker`. Production uses the auth store. Tests use an in-memory or failing masker.

Record JSON members are exactly `schemaVersion`, `id`, `time`, `product`, `version`, `os`, `arch`, `class`, `tool`, `error`, `stack`, `args`, `output`, `fingerprint`, `contentFree`, `reportable`, and `failingStep`. Frame members are `function`, `file`, and `line`. Schema version is 1. Time is UTC RFC3339Nano. Correlation is stored separately and has no public Record member.

Ids are 16 cryptographically random bytes encoded as 32 lowercase hex digits. An empty id generates one. An empty version becomes `unknown`. Empty tool and excerpts are valid. Product is exactly `dal` or `dalgona`. Unknown product, class, or origin MUST fail with `failure: invalid record`. Nonempty tool names MUST match `[A-Za-z0-9_.-]{1,64}`. Versions MUST match `[A-Za-z0-9_.+-]{1,80}`. Invalid values become `unknown`. Origins are `main`, `side`, `doctor`, and `test`.

The store lists public records newest first. Records with equal times sort by descending id. One list returns at most 100 records. A list can start after a time and id position and then returns only older records in the same order. A missing record MUST fail with `failure: record not found`.

## Masking and bounds

`Build` MUST decode valid argument JSON and mask every string key and value. Invalid JSON is treated as plain text. All text runs through the masker, then the built-in secret scanner regardless of configuration. Residual matches become `[redacted]`, longest first with deterministic lexical ties.

The public privacy policy applies before truncation to every serialized string. Workspace paths become workspace-relative with `/`. Rejected escapes become `[path]`. URL userinfo, query, and fragment are removed. Prompts, session turns, correlation keys, file contents, environment values, usernames from paths, and the project repository name MUST never appear. File hashes can reveal whether guessed content matches, so their privacy implication MUST be documented to the person enabling reporting.

Post-mask UTF-8 limits are 4096 bytes for error and output, 2048 for arguments, and 32 frames. Function and frame file names are limited to 256 bytes each. `[truncated]` counts inside each limit. Input over 1 MiB raw per field selects content-free fallback without unbounded processing.

Masking failure or no masker MUST discard every detail. The fallback sets `ContentFree` true with error `failure details withheld: masking failed`. It keeps empty arguments and output with no frames. Its `FailingStep` carries only schema version 1, `unavailable` status, and reason `failure case unavailable: masking failed`. It retains only validated metadata, id, time, and class. It MUST NOT include the masking error.

Frames normalize by removing headers, arguments, offsets, receiver addresses, and compiler generic shape arguments. Runtime and failure-package frames drop out. Order is preserved with the first 16 remaining frames. Module files are relative to `github.com/gosuda/dalgona`. An absolute file is a module file only under the module root of the build, the checkout that holds the failure package source. A folder name such as `dal` or `cmd` elsewhere in the path does not make it one. Standard library files use `std/<package>/<base>`. Other files use `[external]/<base>`.

## Fingerprint

`Fingerprint` is the full lowercase SHA-256 over NUL-separated fields `failure-v1`, product, class, tool, then each normalized `function@file`. No trailing NUL is used. Product version and line numbers never enter the hash. A version-only rebuild creates no new issue. Empty and content-free stacks contribute `no-stack`. Ids, error text, arguments, output, and timestamps never enter it. SHA-256 collision risk is negligible, but semantic coalescing is not: distinct stackless failures of one product, class, and tool share a fingerprint. Fingerprint equality MUST NOT prove that a local case reproduces an issue. A package move changes the module-relative file of each moved frame. It changes the fingerprints of those stacks once. An issue filed before the move does not dedupe with the same failure after it.

`Reportable` is true only for dalgona origin main. `ReportText` renders the shared title and body from masked records with no network imports. `dal` consumes it directly for manual output. `dal failures` lists the local records newest first with id, time, class, and tool. `dal failures <id>` prints the report text of one record to a file. An id that is not 32 lowercase hexadecimal digits or names no record fails with exit status 1.

## Converter

The converter belongs to the package that owns the record. Conversion needs no battery imports and is available in `dal`. No second converter or second failure package may exist. The typed contracts are `Correlation`, `FileRequirement`, `RecordedCall`, `ScriptToolCall`, `ScriptStep`, `FailureStep`, and `LocalRecord`, with `BuildFailureStep`, `ValidateFailureStep`, and a local store reader.

Correlation holds session, turn, and call id. It is local-only, stored in a 0600 sidecar under the 0700 failure directory, at most 4096 bytes. Public call ids remap to the synthetic constant `failure-call`. Session and turn ids and timestamps MUST never enter attachments. A missing sidecar MUST fail with `failure case unavailable: local correlation is missing`. A sidecar that is not valid JSON, has a different schema version, or names a different failure MUST fail with `failure case unavailable: local metadata is invalid`.

The public attachment is an allowlisted failing step only. It holds one recorded call plus the script step that re-emits that same call. It holds one finish step with tool calls and at most 32 file requirements. Arguments are masked, valid object JSON, at most 8192 encoded bytes. File paths are at most 256 bytes and the attachment JSON is at most 16384 bytes. No file contents, earlier prompts, session events, output blobs, raw errors, or original correlation ids enter it. Inline file-content payloads select `unavailable` rather than publish content.

Every automatic issue contains an attachment envelope, including unavailable cases. Status is exactly `ready` or `unavailable`. Unavailable envelopes carry only schema version, status, and reason. Over-bound arguments yield `unavailable`, never partial executable JSON. No automatic conversion runs commands or spends model tokens.

| Condition | Exact reason |
|---|---|
| No local correlation | `failure case unavailable: local correlation is missing` |
| No recorded call or completion | `failure case unavailable: recorded tool completion is missing` |
| Freeform call | `failure case unavailable: freeform tool calls are not supported` |
| Non-object arguments | `failure case unavailable: tool arguments are not an object` |
| Provider failure without tool completion | `failure case unavailable: provider failures cannot be replayed` |
| Panic without a completed call | `failure case unavailable: panic has no completed tool call` |
| Placeholder-dependent replay | `failure case unavailable: masked arguments cannot be replayed exactly` |
| Secret masking failure | `failure case unavailable: masking failed` |
| Masked pre-image mismatch | `failure case unavailable: masked pre-image cannot seed the recorded state` |
| Required timing or scheduling | `failure case unavailable: timing and concurrency are not recorded` |
| Required sandbox or process state | `failure case unavailable: sandbox and process state are not recorded` |
| Required network or remote service | `failure case unavailable: network and remote state are not recorded` |
| Required environment or filesystem state | `failure case unavailable: environment and external state are not recorded` |
| Signature or redacted thinking | `failure case unavailable: provider-specific call state is not supported` |
| Inline file-content payload | `failure case unavailable: inline file content is not included in cases` |
| Bound exceeded | `failure case unavailable: replay data exceeds its limit` |
| Arguments with private content | `failure case unavailable: public arguments contain private content` |
