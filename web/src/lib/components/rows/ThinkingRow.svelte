<script lang="ts">
import { MediaQuery } from "svelte/reactivity";
import type { RowProps } from "#lib/components/rows/types.ts";
import { formatDuration } from "#lib/format.ts";
import { countLabel } from "#lib/labels.ts";
import { fullPresentation, lastLines } from "#lib/verbosity.ts";

let {
	item,
	running,
	presentation = fullPresentation,
	onOpen,
}: RowProps = $props();

const reducedMotion = new MediaQuery("(prefers-reduced-motion: reduce)");
let startedAtMs = $state<number | null>(null);
let observedMs = $state<number | null>(null);

function textLines(text: string): number {
	const trimmed = text.replace(/\n+$/u, "");
	return trimmed === "" ? 0 : trimmed.split("\n").length;
}

$effect(() => {
	if (item.kind !== "reasoning") return;
	if (item.durationMs != null) {
		observedMs = item.durationMs;
		return;
	}
	if (!item.complete && running) {
		if (startedAtMs === null) {
			startedAtMs = Date.now();
		}
		const origin = startedAtMs;
		observedMs = Math.max(0, Date.now() - origin);
		if (reducedMotion.current) return;
		const timer = setInterval(() => {
			observedMs = Math.max(0, Date.now() - origin);
		}, 1000);
		return () => clearInterval(timer);
	}
	if (item.complete && startedAtMs !== null) {
		observedMs = Math.max(0, Date.now() - startedAtMs);
	}
	return undefined;
});

const lines = $derived(item.kind === "reasoning" ? textLines(item.text) : 0);
const shownDuration = $derived(
	item.kind === "reasoning" ? (item.durationMs ?? observedMs) : null,
);
const tailPreview = $derived(
	item.kind === "reasoning" && presentation.mode === "tail"
		? lastLines(item.text, presentation.tailLines).text
		: "",
);
</script>

{#if item.kind === "reasoning"}
	<div class="thinking-row">
		<details
			class="reasoning"
			open={presentation.mode === "full" && !item.complete && running}
		>
			<summary>
				<span class="thinking-title">Thinking</span>
				{#if lines > 0}
					<span class="thinking-meta">{countLabel(lines, "line", "lines")}</span>
				{/if}
				{#if shownDuration !== null}
					<span class="thinking-duration">{formatDuration(shownDuration)}</span>
				{/if}
				{#if tailPreview !== ""}
					<span class="thinking-tail">{tailPreview}</span>
				{/if}
			</summary>
			<p class="thinking-body">{item.text}</p>
		</details>
		{#if presentation.mode !== "full" && onOpen}
			<button
				type="button"
				class="quiet"
				aria-label="Open full text"
				onclick={onOpen}
			>Open</button>
		{/if}
	</div>
{/if}

<style>
	.thinking-row {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: var(--space-2);
		max-width: 70ch;
	}

	.reasoning {
		flex: 1 1 auto;
		min-width: 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.reasoning summary {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-2);
		color: var(--text);
		cursor: pointer;
		font-weight: var(--weight-strong);
	}

	.thinking-meta,
	.thinking-duration {
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
		font-variant-numeric: tabular-nums;
	}

	.thinking-tail {
		flex: 1 1 100%;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.thinking-body {
		margin-block: var(--space-2) 0;
		padding-inline-start: var(--space-3);
		border-inline-start: var(--border-width) solid var(--line);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		line-height: var(--leading-body);
		text-wrap-style: stable;
	}
</style>
