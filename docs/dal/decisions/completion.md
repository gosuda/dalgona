# Completion ranking

## Invariant

`internal/dal/completion` MUST rank candidates consistently across clients. Each client MUST choose what accepting a match does.
Contiguous matching MUST take time linear in the query length plus the total length of all candidate fields.
After exact, prefix, substring and subsequence matches, the ranker accepts trigram overlap covering at least half the distinct query trigrams.
Completion lists emphasize the winning field’s matched spans without changing the inserted text.

## Scope

Terminal and desktop pickers share the ranking order. They own their candidate lists, selection state, and actions.

## Enforcement

The `tui-imports-only-rpc` and `gui-imports` depguard rules in [.golangci.yml](../../../.golangci.yml) admit the shared ranker. `TestRankVectors` checks match order. `TestTiesKeepInputOrderAcrossLimits` checks that tied candidates retain their input order even when the list is limited.
