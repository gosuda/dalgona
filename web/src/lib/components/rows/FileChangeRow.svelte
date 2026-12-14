<script lang="ts">
import DiffCard from "#lib/components/DiffCard.svelte";
import type { RowProps } from "#lib/components/rows/types.ts";
import StateTag from "#lib/components/StateTag.svelte";
import { stateKey } from "#lib/labels.ts";
import { itemDisplayStatus } from "#lib/reducer.ts";
import { fullPresentation } from "#lib/verbosity.ts";

let {
	item,
	awaiting,
	presentation = fullPresentation,
	onOpen,
	onInspectFlow,
}: RowProps = $props();
</script>

{#if item.kind === "fileChange"}
	{@const state = stateKey(itemDisplayStatus(item.status, item.id, awaiting))}
	<article class="tool-item">
		<header>
			<span class="item-label">File changes</span>
			{#if state}
				<StateTag state={state} />
			{:else}
				<span class="item-status">{item.status}</span>
			{/if}
		</header>
		{#if item.decline}
			{#if item.changes.length === 0 && item.decline.paths.length > 0}
				<code>{item.decline.paths.join(", ")}</code>
			{/if}
			{#if item.decline.reason}
				<p class="decline">{item.decline.reason}</p>
			{/if}
		{/if}
		{#each item.changes as change, index (`${index}:${change.path}`)}
			<DiffCard {change} open={false} tail={item.status === "failed"} limit={presentation.mode === "full" ? Number.POSITIVE_INFINITY : presentation.tailLines} {onInspectFlow} />
		{/each}
		{#if presentation.mode !== "full" && onOpen}
			<button type="button" aria-label="Open full text" onclick={onOpen}>Open</button>
		{/if}
		{#if item.review !== null}
			<p class="edit-review" data-verdict={item.review.verdict}>{item.review.summary}</p>
		{/if}
	</article>
{/if}

<style>
	.tool-item {
		min-width: 0;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--surface);
		padding: var(--space-4);
	}

	.tool-item header {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.item-label {
		display: block;
		margin-block-end: var(--space-2);
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: 650;
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.item-status {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	code,
	.decline {
		overflow-wrap: anywhere;
	}

	.decline {
		margin: var(--space-2) 0 0;
	}

	.edit-review {
		margin: var(--space-2) 0 0;
		color: var(--dim);
		font-size: var(--size-small);
	}

	.edit-review[data-verdict="flagged"] {
		color: var(--warning-text);
	}

	.edit-review[data-verdict="error"] {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

</style>
