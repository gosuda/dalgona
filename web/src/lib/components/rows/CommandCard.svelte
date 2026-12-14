<script lang="ts">
import type { RowProps } from "#lib/components/rows/types.ts";
import StateTag from "#lib/components/StateTag.svelte";
import { formatDuration } from "#lib/format.ts";
import { stateKey } from "#lib/labels.ts";
import { itemDisplayStatus } from "#lib/reducer.ts";
import { approvalText } from "#lib/text/display.ts";
import { fullPresentation, lastLines } from "#lib/verbosity.ts";

let {
	item,
	awaiting,
	presentation = fullPresentation,
	onOpen,
}: RowProps = $props();
const output = $derived(item.kind === "commandExecution" ? item.output : "");
const tailLines = $derived(
	presentation.mode === "tail" ? presentation.tailLines : null,
);
const shown = $derived(
	tailLines === null || !output ? null : lastLines(output, tailLines),
);
const command = $derived(
	item.kind === "commandExecution" ? approvalText(item.command) : "",
);
function copyCommand(event: ClipboardEvent) {
	if (item.kind !== "commandExecution" || !event.clipboardData) return;
	const selected = window.getSelection()?.toString();
	if (selected !== command && selected !== `$ ${command}`) return;
	event.clipboardData.setData("text/plain", item.command);
	event.preventDefault();
}
</script>

{#if item.kind === "commandExecution"}
	{@const state = stateKey(itemDisplayStatus(item.status, item.id, awaiting))}
	<article class="tool-item">
		<header>
			<p class="command" oncopy={copyCommand}>$ {command}</p>
			<span class="meta">
				{#if state}
					<StateTag state={state} />
				{:else}
					<span class="item-status">{item.status}</span>
				{/if}
				{#if item.exitCode !== null}
					<span class="item-status">exit {item.exitCode}</span>
				{/if}
				{#if item.durationMs !== null}
					<span class="item-status">{formatDuration(item.durationMs)}</span>
				{/if}
			</span>
		</header>
		{#if presentation.mode !== "line" && presentation.mode !== "hidden" && item.output}
			<pre class="output">{shown ? shown.text : item.output}</pre>
			{#if shown && shown.total > presentation.tailLines}
				<p class="cut">Showing the last {presentation.tailLines} of {shown.total} lines. <button type="button" onclick={onOpen}>Show all</button></p>
			{/if}
		{/if}
		{#if presentation.mode !== "full" && onOpen}
			<button type="button" aria-label="Open full text" onclick={onOpen}>Open</button>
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

	.command {
		margin: 0;
		border-radius: var(--radius-control);
		background: var(--tone);
		padding: var(--space-3);
		font-size: var(--size-small);
		line-height: var(--leading-code);
		white-space: pre-wrap;
		overflow-wrap: anywhere;
	}

	.meta {
		display: inline-flex;
		align-items: baseline;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.item-status {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.output {
		margin-block-start: var(--space-3);
		overflow: auto;
		overscroll-behavior: contain;
		color: var(--dim);
		font-size: var(--size-caption);
		line-height: var(--leading-code);
	}
</style>
