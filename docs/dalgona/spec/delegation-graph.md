# Delegation graph value

A `Graph` is strict JSON with one `nodes` array in `internal/dalgona/orchestrate`. `Parse` MUST decode raw JSON and reject duplicate and unknown members. `Validate` MUST check every bound below and report shape errors first. `Compile`, `Run`, and `TopologySnapshot` execute built-in Starlark recipes (`boost`, `teamwork`, `swarm`) and validated graphs.

```go
type Graph struct {
    Nodes []Node `json:"nodes"`
}

type Node struct {
    ID      string       `json:"id"`
    Needs   []string     `json:"needs"`
    Profile string       `json:"profile"`
    Prompt  string       `json:"prompt"`
    Writes  []string     `json:"writes"`
    Schema  jsontext.Value `json:"schema,omitzero"`
}

func Parse(raw jsontext.Value) (Graph, error)
func Validate(value Graph) error
```

## Node grammar

A graph MUST contain 1 to 64 nodes, including extensions. Its serialized size MUST NOT exceed 1048576 bytes. Submitted node order is preserved. Canonical needs and writes are lexical.

Node ids MUST match `[a-z][a-z0-9_-]{0,47}`. Profile names use the same grammar. An empty profile means explorer. Each node MUST have at most 63 distinct needs. A need MUST NOT name the node itself. A prompt MUST be valid UTF-8, contain non-whitespace text, and fit within 65536 bytes.
A profile matching a preset role MUST select that role’s model.
Other named profiles MUST inherit the parent thread’s model.

## Writes and isolation

Each node MUST have at most 64 distinct write claims. Each claim MUST be at most 1024 UTF-8 bytes. A claim is a workspace-relative path, a glob (`*`, `?`, `**`, `[...]`), or the whole-workspace value `.`. Malformed glob classes MUST fail validation.

Claims MUST reject absolute paths, backslashes, NUL, control characters, drive prefixes, empty components, dot and traversal components, and case-insensitive `.git` components. The sole dot exception is the whole-workspace value. Literal claims cover the named path and descendants. Glob claims match workspace-relative paths segment by segment. Existing ancestors resolve against the canonical workspace at admission and merge. Symlink escape MUST fail. A symlink without a target MUST fail. Missing leaf paths are valid.

Empty writes mean no writes. An empty-writes node MUST force a read-only authority intersection with enforced read-only confinement. A writing profile MUST NOT override it. Nonempty writes MUST run in isolated `git worktree` sandboxes. Actual patch paths, including rename sources and destinations, MUST remain inside the claims. Parallel wave patches MUST merge through atomic `git apply --3way` and reject conflicts with zero partial workspace corruption.

When the requested working directory lies below a Git root, each isolated child MUST start in the corresponding subdirectory of its worktree. Claims, including `.`, MUST stay relative to that subdirectory. Patch capture and application MUST use repository-relative paths and reject changes outside the requested directory.

An omitted schema accepts any output text. A string yielded as data MUST retain its JSON quotes when a schema is present. Without a schema the worker returns the decoded string. With a schema, the node output MUST be one valid JSON value that matches the schema. Whitespace around the value is permitted. An `integer` is a number without a fractional part. The check MUST use the exact decimal value of the number, not a rounded binary value. An `enum` member matches by canonical JSON value. An explicit null schema is invalid. Schemas consume the shared 16384-byte, depth-16 keyword subset with no references and no external resolution.

## Ordering and overlap

Needs define execution order. Writes define merge order. Overlapping write claims between nodes MUST be ordered explicitly. Unordered overlap MUST fail validation. Patch paths outside a node's claims MUST fail with a patch-outside-claims error. Report shape errors first, then node-local errors in submission order, then unknown needs, cycles, and overlapping writes. Overlapping pairs select submission order with their lexical first overlapping path.

## Limits and errors

| Condition | Error |
|---|---|
| Node count outside bounds | `graph: nodes must contain 1 to 64 nodes` |
| Serialized size | `graph: value exceeds 1048576 bytes` |
| Invalid JSON or shape | `graph: invalid value` |
| Duplicate member | `graph: duplicate member "<name>"` |
| Unknown member | `graph: unknown member "<name>"` |
| Invalid id | `graph: invalid node id "<id>"` |
| Duplicate id | `graph: duplicate node id "<id>"` |
| Invalid profile | `graph: invalid profile "<profile>"` |
| Empty prompt | `graph: node "<id>" needs a prompt` |
| Invalid or oversized prompt | `graph: node "<id>" prompt must be valid utf-8 within 65536 bytes` |
| Too many needs | `graph: node "<id>" exceeds 63 needs` |
| Duplicate need | `graph: node "<id>" repeats need "<need>"` |
| Unknown need | `graph: node "<id>" has unknown need "<need>"` |
| Self-need | `graph: node "<id>" needs itself` |
| Cycle | `graph: dependency cycle` |
| Too many writes | `graph: node "<id>" exceeds 64 writes` |
| Invalid or escaping write | `graph: node "<id>" has invalid write path "<path>"` |
| Duplicate write | `graph: node "<id>" repeats write path "<path>"` |
| Unordered overlap | `graph: unordered writes overlap between "<a>" and "<b>" at "<path>"` |
| Patch outside claims | `graph: node "<id>" wrote outside its claims at "<path>"` |
| Output outside schema | `graph: node "<id>" output does not match its schema` |

Schema errors retain the shared schema exact strings.

## Runtime limits and live topology

`internal/dal/scripthost` MUST compile declarative graphs for built-in recipes (`boost`, `teamwork`, `swarm`) and workspace `.star` files. Child spawning MUST enforce `maxChildren = 4` with FIFO slot parking when all slots are busy. The `"post"` tool MUST stay exempt from child tool ceilings. `Postbox` delivery MUST stay scoped to threads in the same run. An absolute `.star` path MUST be accepted when its resolved parent directory lies inside the resolved workspace. Any other absolute path MUST fail closed.
A recipient's terminal transition or removal MUST wait for any delivery already reserved for that thread to finish.
Every `Postbox.Close` caller MUST wait for the router to stop or return its own context error.
One caller's timeout MUST NOT release other callers or interrupt a committed delivery.

Without a nonempty `operationId`, each `/run` MUST start a fresh run with distinct child thread IDs. This rule also applies to identical requests. Retrying the same target on the same thread with the same nonempty `operationId` MUST preserve the run ID.

Both runners MUST follow the [shared recipe rules](../../dal/spec/starlark.md#shared-compiler-and-built-in-recipes) for dependency text and interrupted waves. After failure or interruption, the last topology update and the returned snapshot MUST agree. The active count MUST be zero.

Live topology updates MUST emit flat `dalgona/topology/updated` payloads. Clients MUST render Wave-grouped `/agents` cards and an opt-in 4-palette D2 `Graph` tab.
