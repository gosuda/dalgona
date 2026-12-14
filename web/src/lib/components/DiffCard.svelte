<script lang="ts">
import { untrack } from "svelte";
import {
	formatAstDiffHeader,
	formatSymbolDelta,
	hasStructuralDelta,
	shouldCollapseAstDiff,
} from "#lib/ast-diff.ts";
import { quoteText } from "#lib/attachments.ts";
import {
	type DiffLine,
	numberDigits,
	parseDiff,
	type QuoteSide,
	quoteRange,
	toSplitDiff,
} from "#lib/diff.ts";
import { countLabel } from "#lib/labels.ts";
import type { FileChange } from "#lib/types.ts";
import { diffLines } from "#lib/verbosity.ts";

interface Props {
	readonly change: FileChange;
	readonly open: boolean;
	readonly limit?: number;
	readonly tail?: boolean;
	readonly view?: "unified" | "split";
	readonly onQuote?: ((text: string) => void) | undefined;
	readonly onInspectFlow?:
		| ((symbol?: string, path?: string) => void)
		| undefined;
}

type DiffRow =
	| DiffLine
	| {
			readonly kind: "more";
			readonly text: string;
			readonly old: null;
			readonly new: null;
	  };

let {
	change,
	open,
	limit = diffLines,
	tail = false,
	view = "unified",
	onQuote,
	onInspectFlow,
}: Props = $props();

let expandedOverride = $state<boolean | null>(null);
let disclosed = $state(untrack(() => open));
$effect(() => {
	disclosed = open;
});
const astSummary = $derived(change.astSummary);
const showAstHeader = $derived(hasStructuralDelta(astSummary));
const astCollapsedByDefault = $derived(shouldCollapseAstDiff(astSummary));
const showDiffBody = $derived(
	expandedOverride === null ? !astCollapsedByDefault : expandedOverride,
);
const astHeaderLine = $derived(
	astSummary !== undefined ? formatAstDiffHeader(astSummary) : "",
);
const primarySymbol = $derived(astSummary?.symbols[0]?.name);

const kindWords: Readonly<Record<string, string>> = {
	add: "Added",
	update: "Changed",
	delete: "Deleted",
};
const tags: Readonly<Record<string, string>> = { add: "ins", del: "del" };
const kindWord = $derived(kindWords[change.kind] ?? change.kind);
const parseNeeded = $derived(disclosed && !change.diffOmitted && showDiffBody);
const lines = $derived(parseNeeded ? parseDiff(change.diff) : []);
const digits = $derived(parseNeeded ? numberDigits(lines) : 0);
const kept = $derived(
	tail ? lines.slice(Math.max(0, lines.length - limit)) : lines.slice(0, limit),
);
const hidden = $derived(lines.length - kept.length);
const note = $derived(`… ${countLabel(hidden, "more line", "more lines")}`);
const rows = $derived.by((): readonly DiffRow[] => {
	if (hidden === 0) return kept;
	const more: DiffRow = { kind: "more", text: note, old: null, new: null };
	return tail ? [more, ...kept] : [...kept, more];
});
const splitRows = $derived(view === "split" ? toSplitDiff(rows) : []);
const counted = $derived(change.additions !== undefined);
let anchor = $state.raw<{ line: DiffLine; side: QuoteSide } | null>(null);
let endpoint = $state.raw<DiffLine | null>(null);
const selection = $derived(
	anchor && endpoint
		? quoteRange(
				kept,
				kept.indexOf(anchor.line),
				kept.indexOf(endpoint),
				anchor.side,
			)
		: null,
);
const marked = $derived(selection && new Set(selection.lines));

function selectLine(line: DiffLine, side: QuoteSide, event: MouseEvent): void {
	if (!event.shiftKey || !anchor || !kept.includes(anchor.line)) {
		anchor = { line, side };
	}
	endpoint = line;
}

function insertQuote(): void {
	if (!selection || !onQuote) return;
	const { side, lines } = selection;
	const start = lines[0]?.[side];
	const end = lines.at(-1)?.[side];
	if (start == null || end == null) return;
	onQuote(
		quoteText(
			change.path,
			side,
			start,
			end,
			lines.map((line) => line.text),
		),
	);
	anchor = null;
	endpoint = null;
}
</script>

{#snippet numberCell(line: DiffLine, side: QuoteSide)}
	{@const value = line[side]}
	{#if onQuote && value !== null}
		<button type="button" class="number quiet" data-number={value}
			aria-label={line.kind === "add" ? `Quote line ${value}` : `Quote line ${value} (${side})`}
			aria-pressed={selection?.side === side && (marked?.has(line) ?? false)}
			onclick={(event) => selectLine(line, side, event)}></button>
	{:else}
		<span class="number" data-number={value ?? ""}></span>
	{/if}
{/snippet}

<details class="file-change" class:wide-card={view === "split"} bind:open={disclosed}>
	<summary>
		<span class="file-path">{change.path}</span>
		<span class="kind">{kindWord}</span>
		{#if counted}
			<span class="counts"><span class="added">+{change.additions}</span>{#if change.deletions !== undefined}{" "}<span class="removed">−{change.deletions}</span>{/if}</span>
		{/if}
	</summary>
	{#if showAstHeader && astSummary !== undefined}
		<div class="ast-header">
			<div class="ast-bar">
				<span class="ast-summary">{astHeaderLine}</span>
				<div class="ast-actions">
					{#if onInspectFlow}
						<button
							type="button"
							class="quiet ast-btn"
							onclick={() => onInspectFlow(primarySymbol, change.path)}
						>Callers</button>
					{/if}
					{#if astCollapsedByDefault && !change.diffOmitted}
						<button
							type="button"
							class="quiet ast-btn"
							aria-expanded={showDiffBody}
							onclick={() => (expandedOverride = !showDiffBody)}
						>{showDiffBody ? "Collapse diff" : "Expand diff"}</button>
					{/if}
				</div>
			</div>
			{#if astSummary.symbols.length > 0}
				<ul class="ast-symbols">
					{#each astSummary.symbols.slice(0, 6) as sym, idx (`${idx}:${sym.name}:${sym.line}`)}
						<li><code>{formatSymbolDelta(sym)}</code></li>
					{/each}
				</ul>
			{/if}
		</div>
	{/if}
	{#if change.diffOmitted}
		<p class="omitted">Diff not shown.</p>
	{:else if !showDiffBody}
		<p class="omitted">Structural summary shown. Expand diff for raw lines.</p>
	{:else if disclosed && view === "split"}
		<pre class="diff split" class:numbered={digits > 0} style:--diff-digits={digits}>{#each splitRows as row, index (index)}{#if row.kind === "wide"}<span class="line wide {row.lineKind}">{row.text}</span>{:else}<span class="split-row"><span class="split-cell {row.left?.kind ?? 'empty'}">{#if row.left !== null}{#if digits > 0}{@render numberCell(row.left, "old")}{/if}<svelte:element this={tags[row.left.kind] ?? "span"} class="body"><span class="sign">{row.left.text.slice(0, 1)}</span><span class="code">{row.left.text.slice(1)}</span></svelte:element>{/if}</span><span class="split-cell {row.right?.kind ?? 'empty'}">{#if row.right !== null}{#if digits > 0}{@render numberCell(row.right, "new")}{/if}<svelte:element this={tags[row.right.kind] ?? "span"} class="body"><span class="sign">{row.right.text.slice(0, 1)}</span><span class="code">{row.right.text.slice(1)}</span></svelte:element>{/if}</span></span>{/if}{/each}</pre>
	{:else if disclosed}
		<pre class="diff" class:numbered={digits > 0} style:--diff-digits={digits}>{#each rows as row, index (index)}{#if row.kind === "hunk" || row.kind === "meta" || row.kind === "more"}<span class="line wide {row.kind}">{row.text}</span>{:else}<span class="line {row.kind}">{#if digits > 0}{@render numberCell(row, "old")}{@render numberCell(row, "new")}{/if}<svelte:element this={tags[row.kind] ?? "span"} class="body"><span class="sign">{row.text.slice(0, 1)}</span><span class="code">{row.text.slice(1)}</span></svelte:element></span>{/if}{/each}</pre>
	{/if}
	{#if onQuote && selection}<button type="button" onclick={insertQuote}>Quote lines</button>{/if}
</details>

<style>
	.file-change {
		min-width: 0;
		max-width: 70ch;
		margin-block-start: var(--space-3);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.file-change.wide-card {
		max-width: 100%;
	}

	.file-change summary {
		display: flex;
		min-width: 0;
		max-width: 100%;
		flex-wrap: wrap;
		align-items: baseline;
		gap: var(--space-2);
		color: var(--text);
		cursor: pointer;
		font-weight: 600;
	}

	.file-path {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.kind {
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.counts {
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.added {
		color: var(--added-text);
		font-weight: var(--weight-strong);
	}

	.removed {
		color: var(--failed-text);
		font-weight: 400;
	}

	.omitted {
		margin: var(--space-3) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	.ast-header {
		margin-block-start: var(--space-2);
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--tone);
		display: grid;
		gap: var(--space-1);
	}

	.ast-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.ast-summary {
		color: var(--text);
		font-size: var(--size-caption);
		font-weight: var(--weight-strong);
		font-variant-numeric: tabular-nums;
	}

	.ast-actions {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
	}

	.ast-btn {
		padding: 0 var(--space-2);
		font-size: var(--size-caption);
	}

	.ast-symbols {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-1);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.ast-symbols code {
		overflow-wrap: anywhere;
	}

	.diff {
		margin-block-start: var(--space-3);
		overflow-x: visible;
		overflow-y: visible;
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-tag);
		background: var(--surface);
		color: var(--dim);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		line-height: var(--leading-code);
	}

	.line {
		display: grid;
		grid-template-columns: var(--diff-sign-width) minmax(0, 1fr);
	}

	.numbered .line {
		grid-template-columns:
			repeat(2, max(var(--diff-number-width), calc(var(--diff-digits) * 1ch + var(--diff-padding))))
			var(--diff-sign-width) minmax(0, 1fr);
	}

	.line.wide {
		display: block;
	}

	.number {
		padding-inline-end: var(--diff-padding);
		color: var(--dim);
		text-align: end;
		font-variant-numeric: tabular-nums;
		user-select: none;
	}

	button.number {
		min-height: var(--target-min);
		min-width: var(--target-min);
		padding: 0 var(--diff-padding) 0 0;
		font: inherit;
		align-self: start;
	}

	button.number[aria-pressed="true"] {
		background: var(--tone);
		color: var(--text);
		text-decoration: underline;
	}

	.number::before {
		content: attr(data-number);
	}

	.sign {
		text-align: center;
	}

	.body {
		display: contents;
		text-decoration: none;
	}

	.diff ins {
		color: var(--added-text);
	}

	.diff del {
		color: var(--failed-text);
		font-weight: 400;
	}

	.hunk {
		color: var(--dim);
	}

	.more {
		display: block;
		color: var(--dim);
	}

	.split-row {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: var(--space-2);
	}

	.split-cell {
		display: grid;
		grid-template-columns: var(--diff-sign-width) minmax(0, 1fr);
		min-width: 0;
	}

	.diff.split.numbered .split-cell {
		grid-template-columns:
			max(var(--diff-number-width), calc(var(--diff-digits) * 1ch + var(--diff-padding)))
			var(--diff-sign-width) minmax(0, 1fr);
	}

	.split-cell.empty {
		min-height: 1em;
	}

	@media (max-width: 48rem) {
		.split-row {
			grid-template-columns: minmax(0, 1fr);
			gap: 0;
		}
	}
</style>
