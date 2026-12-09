# Journal authority and mirror

## Invariant

JSONL MUST be the event authority. The mirror MUST remain repairable from JSONL. A successful JSONL append MUST NOT disappear because a mirror write fails. The store MUST validate the sequence, CRC, and hash chain before replay.

Repair MUST use verified records. A damaged thread MUST retain its valid prefix and remain read-only. The store MUST quarantine damaged bytes. It MUST NOT discard a committed event without reporting the damage.

Persistent Pebble mirror operations (`pebble.Open`, queries, batch writes, and `Close`) MUST execute on one runner goroutine created outside any caller `testing/synctest` bubble because Pebble's internal `wal-sync` goroutine coordinates with writers via `sync.WaitGroup`.

## Scope

This decision applies to `internal/dal/journal` and all state derived from its events. [journal.md](../spec/journal.md) defines the record, append, repair, backup, and lock rules. [recovery.md](../spec/recovery.md) defines tool recovery. The mirror is not an independent source of thread truth.

## Enforcement

`internal/dal/journal/journal_test.go` checks truncated tails, middle-record repair, damage without a usable mirror, a corrupt mirror, restored tails, and writer exclusion. `TestStoreAppendInsideSynctestBubble` in `internal/dal/journal/hardening_test.go` checks that appending to an open store inside a `synctest` bubble does not cross Pebble's `wal-sync` bubble boundary. Event-fold tests in `internal/dal/agent/event/state_test.go` check derived state. `just test` runs these tests with the race detector.
