# Edit styles

## Invariant

`anchor` MUST be the default edit style. `hashline-light`, `hashline-enhanced`, and `magic` MUST be selected only by the user's `edit_style` configuration. A model MUST NOT select a style. A refused Enhanced edit MUST NOT fall back to Light. The `patch` tool MUST reject symbol locators (`N*`).

A `magic` edit MUST call its apply model inside `Plan`, against in-memory drafts only. It MUST stage its result through the same writer as every other style, so approval, the omission check, and rollback see final bytes. A `magic` editor without a `MagicCompleter` MUST refuse the call.

## Scope

This decision applies to `internal/dal/tool/patch`, the `edit_style` key in `internal/dal/config`, and the `MagicCompleter` that `internal/dal/app` builds. [edit-styles.md](../spec/edit-styles.md) defines grammars and refusals. [The hashline README](../spec/hashline/README.md) lists the profile contracts.

The `magic` style ports the magic edit mode of oh-my-pi. The sources are `packages/coding-agent/src/edit/magic.ts`, `magic-sections.ts`, `magic-view.ts`, `magic-calls.ts`, `magic-tools.ts`, and the three `magic-apply*.md` prompts. Their tests are in `packages/coding-agent/test/edit-magic.test.ts`. The port keeps the section grammar, the view heuristics, the tool limits, the written-call intake, the 12-turn bound, and the 120-second budget. The prompts live as Go constants in `magic_prompts.go`, so the docs link check never reads them.

The port differs from the source in four ways. Sections of one call run in sequence and stage as one atomic batch, not as independent per-file commits. A missing path creates a file instead of failing. The syntax check uses `syntax.Check`. The apply model comes from `[roles] smol` through the host role resolver.

## Enforcement

`TestLoad_defaults` in `internal/dal/config/config_test.go` and `TestStyleAliasesAndDefault` in `internal/dal/tool/patch/property_test.go` check the `anchor` default. `TestLoad_editStyleMagic` in `internal/dal/config/config_test.go` checks that a scalar and a glob row accept `magic`. `TestPatchSchemaOffersNoStyleArgument` in `internal/dal/tool/patch/profile_test.go` checks that no style schema takes a style argument. `TestMagicSpecKeepsPatchSchema` in `internal/dal/tool/patch/magic_test.go` checks the same for `magic`. `TestHashlineRejectsSymbolOperations` in `profile_test.go` checks rejection without a write. `TestEnhancedCoverageAndValidNoop` in the same file checks that a refused Enhanced edit writes nothing and does not fall back to Light.

`internal/dal/tool/patch/magic_test.go` checks the `magic` contracts with a scripted completer. `TestMagicPlanRefusesWithoutCompleter` checks the refusal without a completer. `TestMagicPlanStagesWithoutWritingAndAppliesAtomically` checks that `Plan` writes nothing. `TestMagicRollsBackEveryFileOnMidCommitFailure` checks rollback across files. `TestMagicSyntaxRegressionGetsRepairTurn` and `TestMagicSyntaxRegressionFailsClosedAfterRepeatedBreak` check the syntax gate. `TestMagicStopsAtMaxTurns` checks the turn bound. `internal/dal/app/magic_test.go` checks the `smol` role, the thread model fallback, and the unknown provider error against a scripted server. `just test` runs them.

## Rejected alternatives

- `hashline-enhanced` as the default. It lost because C18 of [the shared contract](../spec/hashline/hashline-common-v1.md) forbids a default change before five kinds of evidence exist. The evidence is conformance, legacy regression tests, platform faults and races, host resource measurements, and paired end-to-end edit evaluations. [The conformance suite](../spec/hashline/hashline-conformance-v1.md) states that its product checks were not executed in that task.
- Symbol locators (`N*`). They lost because they need a language parser per file type, and line ranges from read output address the same text without one.
- A `magic` model key such as the source's `edit.magic.model`. It lost because `[roles] smol` already names a fast model, and a second key would split one choice in two.
- Calling the apply model in `Apply`. It lost because approval would then judge a description instead of the bytes that get written.
- Committing each `magic` file on its own. It lost because one call would leave a partial batch, which every other style refuses.
