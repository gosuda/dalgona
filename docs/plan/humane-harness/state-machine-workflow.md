# Confirmed three-tier state-machine specification

Status: Approved on `2026-12-10` for direct implementation in Go and TypeScript types. See [overview.md](overview.md), [provider-auth-and-fallback.md](provider-auth-and-fallback.md), and [first-principles-rebuild.md](first-principles-rebuild.md) for wave assignments.

## System boundaries and state owners

Anchor: Tony Hoare, Edsger W. Dijkstra, David Parnas

- **Tier 1 (Turn lifecycle and two-tier auth and model pool):** Owned by `internal/dal/agent`, `internal/dal/auth/pool`, and `internal/dal/model/fallback`.
- **Tier 2 (Unified orchestration and Daltoki taste guardian):** Owned by `internal/dalgona/orchestrate` and `internal/dalgona/daltoki`.
- **Tier 3 (Client surface, viewport, and candy craft):** Owned by `internal/dal/tui`, `web/src/lib`, and `internal/dalgona/gui`.

## Distinct states and entry conditions

Anchor: Tony Hoare, Edsger W. Dijkstra

| Tier | State | Entry condition | Outgoing transitions |
|---|---|---|---|
| Tier 1 | `IdleThread` | Thread loaded with no active turn | `UserSubmit`, `ContextNearLimit`, `ExplicitUndoFiles` |
| Tier 1 | `PreflightSlotSelect` | Turn submitted with `auth.lock` held and `auth.json` reloaded | `StartStream`, `AuthExpiredOrRevoked`, `SlotExhaustedOrRateLimited`, `AllTier1SlotsFailed` |
| Tier 1 | `SameModelProviderFallback` | Pre-delta `401` refresh or sibling OAuth, API-key, or same-model provider hop selected | `StartStream`, `SlotExhaustedOrRateLimited`, `AllTier1SlotsFailed` |
| Tier 1 | `CrossModelChainFallback` | All same-model provider slots exhausted and active `/preset` or fallback chain has next model | `StartStream`, `AllModelsExhausted` |
| Tier 1 | `StreamingTurn` | HTTP response opened with `0` or more stream deltas | `FirstDeltaEmitted`, `ToolApprovalNeeded`, `TurnSettled`, `PostDeltaError`, `PreDeltaError` |
| Tier 1 | `AwaitingDecision` | Pending approval or `ask` tool question awaits operator decision | `DecisionResolved`, `TurnInterrupted` |
| Tier 1 | `CompactingLedger` | Live context `>= 80%` or `/compact` requested between turns | `CompactSucceeded`, `CompactFailed` |
| Tier 1 | `TerminalExhausted` (milestone/terminal) | All registered Tier 1 slots and Tier 2 models failed or post-delta error stopped stream | `UserSubmit` (after fixing auth or config or next turn) |
| Tier 2 | `TopologyCompiling` | Recipe (`boost`/`teamwork`/`swarm`) or `daltoki` fix job admitted | `CompiledValid`, `OverlapOrCycleRejected` |
| Tier 2 | `TerritoryRunning` | Isolated git worktrees and postbox endpoints running within lease | `WorkerFinished`, `LeaseStagnated`, `WorkerFailed` |
| Tier 2 | `ThreeWayMerging` | All non-skipped worker patches validated against declared `writes` globs | `MergeClean`, `PatchConflictRejected` |
| Tier 2 | `DaltokiTasteAuditing` | Ready PR, `daltoki`-labeled Draft PR, or open issue admitted for read-only audit | `ReadyToPostTasteComment`, `IssueDraftReady`, `FixBranchCandidate` |
| Tier 2 | `DaltokiAutoPostingReview` | Taste audit finished on allowlisted repository with cooldown clear | `CommentUpserted`, `RateLimitOrForbidden` |
| Tier 2 | `DaltokiWaitingFixApproval` | 3-node fix graph (`plan -> fix -> taste-verify`) passed cleanly | `OperatorApprovedCAS`, `OperatorRejected`, `DraftEdited` |
| Tier 2 | `DaltokiRateLatched` | Host returned HTTP `429` or `403` on GitHub write | `CooldownClearedByOperator`, `ResetToIdleOnClose` |
| Tier 3 | `InlineFollowing` | Viewport anchored to transcript tail with `0` pending strain | `UserScrollUp`, `PanelOpenRequested`, `StrainDetected`, `VerifiedTurnComplete` |
| Tier 3 | `UserScrolledBack` | User upward wheel, touch, or `PgUp` disengaged auto-follow | `JumpToBottom`, `NewSubmitAutoFollow` |
| Tier 3 | `DockPanelOpen` | Overlay modal or `/btw` panel open above fixed-height dock | `EscClose`, `ApplySelection` |
| Tier 3 | `TopologyInspecting` | `/agents` or `Ctrl+O` Topology view active (2D canvas or `<80`-col tree) | `EscClose` |
| Tier 3 | `CandyStrained` | `contextPct >= 85` or `>= 3` consecutive failing verification turns | `StrainHealed` |
| Tier 3 | `CandyStampedClean` (milestone) | Last verified turn exited `0` with all gates green | `UserSubmit`, `StrainDetected` |

## Five-field guarded transitions

Anchor: Tony Hoare, Claude Shannon

| Source state | Destination state | Triggering event | Guard condition | Observable outcome |
|---|---|---|---|---|
| `IdleThread` | `PreflightSlotSelect` | `UserSubmit` | No active running turn on this thread | Acquire `auth.lock`, call `adoptExternalChanges`, pick sticky active slot |
| `PreflightSlotSelect` | `SameModelProviderFallback` | `AuthExpiredOrRevoked` | Zero deltas emitted AND (`status == 401` OR revoked `403`) AND refresh not yet tried on slot | Force one OAuth refresh under `auth.lock` and retry once |
| `PreflightSlotSelect` | `SameModelProviderFallback` | `SlotExhaustedOrRateLimited` | Zero deltas emitted AND (`status in {402,429,529}` OR `quota_code` OR `subscription_expired`/`plan_expired`/`invalid_grant`) | Stamp slot cooldown or expired reason, emit 1-line `dim` notice, select next Tier 1 slot or same-model provider |
| `SameModelProviderFallback` | `CrossModelChainFallback` | `AllTier1SlotsFailed` | Zero deltas emitted AND every Tier 1 slot and provider tried `<= 1` time AND active `/preset` or chain has untried model | Re-clamp effort, project journal messages safely across wire formats, start stream on fallback model |
| `CrossModelChainFallback` | `TerminalExhausted` | `AllModelsExhausted` | All Tier 1 slots and Tier 2 models failed for this turn | Emit per-slot summary naming rate-limited, out-of-quota, and expired slots and stop turn cleanly |
| `StreamingTurn` | `TerminalExhausted` | `PostDeltaError` | At least 1 text or tool-call delta already emitted | Record stream error verbatim in journal with `0` credential or model retries |
| `IdleThread` | `IdleThread` | `ExplicitUndoFiles` | Invoked via `/undo-files` AND `0` mutating `ClassExec` commands in span AND disk SHA-256 == `PostSHA` AND `TargetBlob.Blob == TargetSHA` | Atomically write `PreBlob` bytes to disk and record undo note |
| `CompactingLedger` | `IdleThread` | `CompactSucceeded` | Block ledger `blobs/<sha256>` valid AND `80%` `smol` summary well-formed | Swap older prompt history for narrative summary plus 3-line `recall_block` stubs |
| `TopologyCompiling` | `TerritoryRunning` | `CompiledValid` | DAG is acyclic AND all parallel `writes` globs are disjoint | Allocate worktrees, register `postbox` addresses, emit topology snapshot |
| `TerritoryRunning` | `ThreeWayMerging` | `WorkerFinished` | All workers settled AND modified files stay inside declared `writes` globs | Apply diffs via `git apply --3way` and reject graph on any conflict |
| `DaltokiTasteAuditing` | `DaltokiAutoPostingReview` | `ReadyToPostTasteComment` | Repository allowlisted AND last host write `>= 1s` ago AND rate latch clear | `PATCH` or `POST` single `<!-- daltoki:taste:<pr> -->` `COMMENT` review |
| `DaltokiAutoPostingReview` | `DaltokiRateLatched` | `RateLimitOrForbidden` | GitHub response HTTP `429` or `403` | Set write latch immediately, stop all further host writes, log retry header |
| `DaltokiWaitingFixApproval` | `DaltokiTasteAuditing` | `OperatorApprovedCAS` | `expectedRevision` matches current draft SHA-256 (`state + title + body`) | Push `daltoki/<job>` with header-only token and open draft or fix PR once |
| `InlineFollowing` | `UserScrolledBack` | `UserScrollUp` | Upward wheel, `touchmove`, or `PgUp` detected above bottom threshold | Set `following = false` on first pixel or line and keep scroll offset anchored |
| `InlineFollowing` | `CandyStrained` | `StrainDetected` | `contextPct >= 85` OR `>= 3` consecutive verification failures | Switch `>= 24px` graphic candy to static `hairline-crack` asset paired with status warning words |
| `CandyStrained` | `InlineFollowing` | `StrainHealed` | `/compact` completed OR `/new` started OR next verification command exits `0` | Restore `>= 24px` candy graphic to static `intact` or `stamped-clean` asset |

## Milestone and terminal observables

Anchor: Tony Hoare, Edward Tufte

- `TurnSettled`: Appends complete `assistant.message` and exact usage cost to append-only JSONL journal, attributes `ServingModel`, and updates `CandyStampedClean` when verification exits `0`.
- `TerminalExhausted`: Writes one non-secret failure record with per-slot cooldown or expiry summary and preserves thread read-only consistency.
- `ThreeWayMerging -> MergeClean`: Applies verified disjoint worker patches into target worktree with `git status` clean of conflict markers.
- `DaltokiAutoPostingReview -> CommentUpserted`: Upserts exactly one marked `<!-- daltoki:taste:<pr> -->` review comment on the target PR and records delivery receipt in the `daltoki` journal.

## Explicit illegal transitions and rationale

Anchor: Tony Hoare, Edsger W. Dijkstra

1. **`StreamingTurn -> SameModelProviderFallback` or `CrossModelChainFallback` after delta emission:** Switching credentials or models after sending partial text or tool-call deltas corrupts tool-call ID continuity and accounting ledgers.
2. **`DaltokiTasteAuditing -> GitHubFixBranchPush` skipping `DaltokiWaitingFixApproval`:** Unlike read-only PR taste `COMMENT` reviews, pushing code changes to a repository MUST pass operator `expectedRevision` SHA-256 CAS verification first.
3. **`DaltokiRateLatched -> DaltokiAutoPostingReview` without clear:** Automatic retries or header workarounds after GitHub `429` or `403` violate host write safety limits and MUST remain blocked until cooldown expiry or explicit operator clear.
4. **`IdleThread -> DiskOverwriteOnRewind` over `ClassExec` spans:** `/rewind` moves append-only journal pointers only. Automatically overwriting disk files across a span containing shell side effects leaves half-reverted state (`/undo-files` requires `0` mutating `ClassExec` plus `PostSHA` match).
5. **`DockPanelOpen(/btw) -> JournalAppend`:** Side questions MUST remain tool-free and zero-journal so main thread context and prompt cache prefixes never mutate.
