# Exec server

## Purpose

The exec server runs processes and filesystem operations through one `Local` runner. A `Remote` runner calls it over a bidirectional stream. The same wire protocol works over standard input and output, an in-process stream, or a websocket.

## Framing

- Messages MUST use JSON-RPC 2.0. Each message MUST occupy one line. The maximum line size is 16 MiB.
- Requests MUST contain `id`, `method`, and `params`. The server MUST ignore unknown parameter fields.
- File and process output bytes MUST use standard base64 in `dataBase64`.
- Malformed JSON MUST produce error `-32700`. An unknown method MUST produce `-32601`. Invalid parameters MUST produce `-32602`.
- A missing process MUST produce `-32001`. A missing file MUST produce `-32002`. Other operation failures MUST produce `-32000`.
- The server MUST close the stream when cancellation ends the read operation. The client MUST wake every pending call when the stream closes.
- The client MUST NOT send a request withdrawn while waiting for another writer.
- If an interrupted write cannot finish its frame within one second, the client MUST close the stream. It MUST NOT replay the request.
- An interrupt while waiting for a reply MUST leave the stream open for other requests.
- When `TERM` fails because the stream closed, the caller MUST open one fresh connection if the runner can redial. That connection MUST open within 2 s. Over that connection, the caller MUST send `TERM`, poll, and `KILL`.

## Methods

### `initialize`

Params contain `clientName`. The result contains `environmentInfo.executorVersion` and `capabilities` from `HostCapabilities()`.

`NewRemote` MUST compare this version with the local binary version. A mismatch MUST fail with:

```
runner: box <id> runs dalgona <v1>; this is <v2>; use the matching box image
```

An unstamped binary MUST use `(devel)` as its version.

### Process methods

`process/start` params contain `processId`, `argv`, `cwd`, `env`, and `sandbox`. `env` is an object. `sandbox` contains `mode`, optional `network`, optional `profile`, and `writableRoots`. `process/start` params MAY also contain integer `leaseMs`. A negative `leaseMs` MUST fail with `-32602`. `Remote.Start` MUST send `leaseMs` when `ProcessSpec.Lease` is positive. The server MUST pass these values to `Local.Start`. `Remote.Start` MUST send sandbox mode `off`, because the box is the sandbox. A repeated `processId` MUST NOT start a second process. A request on the websocket box channel MUST NOT weaken the sandbox below the server start floor. The floor is `off` (rank 0) when `DALGONA_SANDBOX_MODE` is empty or `off`, `workspace-write` (rank 1), or `read-only` (rank 2). Any other value normalizes fail-closed to `read-only` (rank 2). When `floor != off` and `UnavailableCause() != ""`, `exec-server` MUST fail closed at startup. On the box channel, `process/start`, `terminal/open`, `fs/writeFile`, `fs/rename`, and `fs/remove` MUST fail with `-32602` when a request weakens the floor. Under a `read-only` floor, all mutating `fs/*` and `workspace/call` RPCs MUST fail with `-32602`. The server MUST clamp `cwd`, `writableRoots`, and `fs/*` paths inside its resolved `--root` using `os.OpenRoot`, failing with `-32602` (`runner: path escapes exec-server root`) on escape. It MUST clamp `workspace/open` `root` and tokenless `workspace/call` `root` inside `--root` the same way. When the floor is `off`, `process/start` MAY use mode `off`.

`process/read` params contain `processId`, `offset`, and `limit`. The result contains `dataBase64`, `next`, `exit`, `alive`, and `path`. A non-null `exit` contains `code`, `signal`, and `endedAtMs`. The server MUST return at most `limit` bytes. The default `limit` is 1 MiB when `limit` is missing or out of range. That keeps each response line within the 16 MiB framing cap. The client MUST send `limit` and MUST keep reading from `next` while a page is full.

`process/signal` params contain `processId` and `signal`. The signal MUST be `term` or `kill`.

`process/renewLease` params contain `processId` and `leaseMs`. `leaseMs` MUST be a positive integer, or the server MUST fail with `-32602`. The server MUST call `Local.RenewLease` and return an empty object.

`process/terminate` params contain `processId`. It MUST send `kill`. The result MUST contain `running`.

### Filesystem methods

With `--root`, `fs/readFile` and `fs/getMetadata` MUST also accept the absolute `process/read` output path `<home>/.dalgona/runs/<processId>/out` for a recorded run.
The server MUST open only regular output files beneath the runs directory without following symlinks in either component.
This exception MUST NOT permit directory listings, mutations, or access to other run files.

- `fs/readFile` takes `path`, `offset`, and `limit`, and returns `dataBase64` with the `next` offset. Pages MUST be at most `limit` bytes, defaulting to 1 MiB, and the client MUST loop from `next` until a short page arrives.
- `fs/writeFile` takes `path`, `dataBase64`, numeric `mode`, and `offset`. Offset zero MUST replace the file atomically. A nonzero `offset` MUST write one chunk of a paged upload at that byte position. The client MUST split large files into 1 MiB chunks. That keeps each request line within the 16 MiB framing cap. The client MUST stage a multi-chunk upload in a temporary file in the destination directory. The client MUST publish that file with `fs/rename` only after the last chunk succeeds. The client MUST derive the staging directory from the destination text. When the destination contains `/`, the staging directory ends after the last `/`. In that case, `\` is a name byte. Otherwise, when the destination contains `\`, the staging directory ends after the last `\`. Otherwise, the staging name stands alone. An empty destination MUST fail before any upload. The staging basename MUST be `.dalgona-partial-` followed by 16 lowercase hex digits. The client MUST take those digits from a cryptographic random source. The basename is 33 bytes in total, whatever the destination name length. Each upload selects 64 random bits, so a collision between concurrent uploads is improbable. The first chunk MUST replace an existing staging name atomically, so a collision loses the older upload's staged data. The basename MUST NOT reuse the destination name. So the staged file cannot shadow a user file. The `.dalgona-partial-` prefix MUST let a later cleanup recognize a file that a crashed upload left behind. The client MUST remove the staged file when a chunk or the rename fails. The removal MUST run under a context detached from the upload context. The removal MUST have a 5 s timeout. So a silent server cannot block the caller past that timeout. The client MUST skip the removal when no chunk call returned. A mode outside 0 to 4294967295 MUST produce `-32602`. A negative `offset` MUST produce `-32602`. On Linux, when `DALGONA_SYNCFS` names a directory, the server MUST call `syncfs` on that directory after each write completes. A sync failure MUST fail the call. On other systems the variable MUST have no effect.
- `fs/rename` takes `from` and `to`. The server MUST publish `from` at `to` with one atomic rename. The server MUST sync the parent directory after the rename completes. On Windows the parent directory sync MUST be a no-op. On Linux, when `DALGONA_SYNCFS` names a directory, the server MUST call `syncfs` on that directory after the rename completes. A sync failure MUST fail the call. On other systems the variable MUST have no effect.
- `fs/getMetadata` takes `path` and returns `name`, `size`, `mode`, `modTimeMs`, `isDirectory`, and `isFile`.
- `fs/readDirectory` takes `path` and returns `entries`. Each entry uses the metadata fields above.
- `fs/remove` takes `path`.
- `workspace/call` takes one runner `WorkspaceRequest` object and returns its `WorkspaceResult`. Byte fields use standard base64. A request without `token` MUST run through `Local.Workspace` on the request `root`. A request with `token` MUST run on the root that `workspace/open` pinned for that token, and the server MUST ignore `root`. An unknown `token` MUST fail with `-32012`. Under a `read-only` floor, mutating `workspace/call` operations MUST fail with `-32602`. When `--root` is set, tokenless `workspace/call` MUST clamp `root` inside it.
- `workspace/open` takes `root` and returns `token` and `root`. The server MUST open the directory once as a Go `os.Root` and keep it open for the token. The token is 32 lowercase hex digits from a cryptographic random source. The result `root` is the name of the opened directory. An empty `root` MUST produce `-32602`. When `--root` is set, `workspace/open` MUST clamp `root` inside it. The token is valid only on the connection that opened it. The server MUST close each open root when the connection ends.
- `workspace/check` takes `token`. It MUST succeed only when the path that `workspace/open` received still names the pinned directory. Otherwise it MUST fail with `-32012`. An empty `token` MUST produce `-32602`.
- `workspace/close` takes `token` and closes its pinned root. An unknown `token` MUST succeed. An empty `token` MUST produce `-32602`.
  `Remote.OpenWorkspace` MUST return `ErrWorkspaceUnsupported` when the server answers `workspace/open` with `-32601`, with `-32013`, or with an empty token. The handle that `Remote.OpenWorkspace` returns MUST send its token with each `workspace/call`. Its `VerifyExec` MUST return `ErrWorkspaceChanged` when `workspace/check` fails.
  Workspace errors use these codes:
  - `-32003`: escaping path.
  - `-32004`: wrong file kind.
  - `-32005`: existing destination.
  - `-32006`: root refused.
  - `-32007`: list limit.
  - `-32008`: stale revision. The message holds the current revision.
  - `-32009`: staging offset.
  - `-32010`: nonempty directory.
  - `-32011`: malformed request.
  - `-32012`: changed workspace root or unknown token.
  - `-32013`: workspace pinning not supported.

  The client MUST preserve each runner error through `errors.Is` or `errors.As`.

The server MUST preserve the runner operation semantics. The client MUST preserve `ErrProcessNotFound` and `fs.ErrNotExist` through `errors.Is`.

## Server command

`ExecServerMain` accepts `--listen stdio://` or `--listen ws://IP:PORT`, plus `--root DIR` and optional `--data DIR`.

The production entrypoint accepts `--shell-env snapshot|inherit` and defaults to `snapshot`.
It supplies the shared secret-name predicate to the runner.
One snapshot serves all processes on that remote host.
`ExecServerMain` supplies no predicate and defaults to inherit for tests.
Explicit snapshot mode without a predicate fails before listening with `exec-server: snapshot requires a secret-name predicate`.
Invalid values fail with `exec-server: shell-env must be one of snapshot, inherit`.
`process/start` accepts optional boolean `envResolved`, defaulting to false.
A nonboolean marker MUST fail parameter validation.
The remote client refuses true markers instead of sending a local resolved environment.


The `--root` flag defaults to `/workspace`. An invalid command line MUST exit with status 2. A listen address other than `stdio://` or `ws://IP:PORT` MUST fail with `exec-server: listen must be stdio:// or ws://IP:PORT`.

Websocket mode MUST require `DALGONA_BOX_TOKEN` with at least 32 characters. Startup without it MUST fail with:

```
exec-server: ws listen needs DALGONA_BOX_TOKEN (32+ characters)
```

Every websocket request MUST carry `Authorization: Bearer <token>`. The server MUST compare tokens in constant time. A request with a missing or wrong token MUST receive HTTP 401 on every path. A request with the right token to another path MUST receive HTTP 404.

Path `/` serves the exec protocol. Path `/bridge` calls the supplied `BridgeFunc`. A missing bridge MUST produce HTTP 503.

The box channel is the `/` path. On cancellation, a websocket server MUST stop and wait at most 5 s for shutdown.

With `--data`, the server MUST create `<data>/workspace` and `<data>/home`. It MUST link the selected root to the workspace and set `HOME` to the home directory. An existing non-symlink root MUST NOT be removed.

## Bootstrap

`Bootstrap` MUST probe `uname -m` and `~/.dalgona/bin/dalgona --version`. It MUST support `amd64` and `arm64`. The remote version is the last whitespace-separated field of the `--version` output. A version equal to the local binary version MUST skip the upload. A version mismatch MUST select the matching local Linux binary and upload it to `~/.dalgona/bin/dalgona` with mode 0755.

The upload MUST use standard base64 with 76-column lines, each ending in a newline. It MUST run `mkdir -p "$(dirname "$1")" && tmp="$1.tmp.$$" && trap 'rm -f "$tmp"' EXIT && head -c "$3" | base64 -d > "$tmp" && chmod "$2" "$tmp" && mv "$tmp" "$1"` with the destination, `0755`, and the exact encoded byte count. The decode MUST land in a temporary file in the same directory. The install MUST be an atomic rename. A running detached binary never sees a truncated page. The write never hits `ETXTBSY`. The box MUST stop reading after that count, so the upload MUST NOT depend on stdin EOF. A stream with `CloseWrite` MUST still half-close after the last byte. A stream without it MUST stay open until the command exits.

A missing sibling binary MUST report:

```
runner: no linux/<arch> dalgona binary next to <exe>; build it with GOOS=linux GOARCH=<arch> CGO_ENABLED=0 go build -o <path> ./cmd/dalgona
```

A box without `base64` MUST report:

```
runner: box <id> has no base64; use an image with coreutils
```

## Workspace upload

`Upload` MUST enumerate `git ls-files -co --exclude-standard -z` in a git work tree. Outside a work tree it MUST walk regular files and skip `.git`. Both paths MUST skip `.dalgona-baseline`.

- The client MUST keep at most 16 file writes in flight.
- Remote paths MUST be `/workspace/<slash-relative-path>`.
- Files MUST retain their permission bits. Files with mode 0755 MUST also pass through the prescribed `chmod +x` batch.
- The server MUST run `git init -q && git add -A && git write-tree` in `/workspace` and require exit code zero.
- The server MUST write the returned tree ID to `/workspace/.dalgona-baseline`.
- Process output MUST be read until the durable exit record appears. A process without an exit record MUST NOT be treated as complete.
