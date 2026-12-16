<script lang="ts">
import CommandCard from "#lib/components/rows/CommandCard.svelte";
import FileChangeRow from "#lib/components/rows/FileChangeRow.svelte";
import type { RowProps } from "#lib/components/rows/types.ts";
import StateTag from "#lib/components/StateTag.svelte";
import { formatDuration } from "#lib/format.ts";
import { countLabel, stateKey } from "#lib/labels.ts";
import { itemDisplayStatus } from "#lib/reducer.ts";
import { approvalText } from "#lib/text/display.ts";
import {
	firstDiagnostic,
	isPrivateAsk,
	isToolItem,
	type ToolItem,
	tailoredOutput,
	toolArguments,
	toolProgress,
	toolTarget,
} from "#lib/verbosity.ts";

let {
	item,
	threadId = null,
	awaiting,
	questionFact,
	onAnnounce,
	onOpen,
	onInspectFlow,
}: RowProps = $props();
let expanded = $state(false);
const detailId = $props.id();

function questionStatus(
	status: string,
	resolution: string | null | undefined,
): string {
	switch (resolution) {
		case "answered":
			return "Answered";
		case "cancelled":
			return "Dismissed";
		case "interrupted":
		case "declined":
		case "timedOut":
			return resolution;
		default:
			return stateKey(status) ?? "Status unavailable";
	}
}
</script>

{#snippet status(word: string)}
	{@const state = stateKey(word)}
	{#if state}
		<StateTag {state} />
	{:else}
		<span class="item-status">{approvalText(word)}</span>
	{/if}
{/snippet}

{#snippet details(item: ToolItem)}
	<div class="detail" id={detailId}>
		{#if item.kind === "fileChange"}
			<FileChangeRow {item} {onInspectFlow} />
		{:else}
			{#if item.kind === "commandExecution"}
				<CommandCard command={item.command} {onAnnounce} />
				{#if item.outputTruncated}<span>Earlier output unavailable while running.</span>{/if}
			{:else}
				{@const args = toolArguments(item)}
				{#if args}<span>Arguments</span><pre>{args}</pre>{/if}
			{/if}
			{#if item.spill}<span>Only part of the output is shown. Open full text to read more.</span>{/if}
			{#if item.output}
				<span>Output</span>
				<pre class="output">{approvalText(item.kind === "toolCall" ? tailoredOutput(item.output) : item.output)}</pre>
			{/if}
		{/if}
	</div>
{/snippet}

{#if isToolItem(item)}
	{@const word = itemDisplayStatus(item, threadId, awaiting)}
	<article class="tool-item">
		{#if isPrivateAsk(item)}
			<div class="summary">
				<strong class="item-label">Ask</strong>
				{#if questionFact}<span>{countLabel(questionFact.count, "question", "questions")}</span>{/if}
				<span class="meta">{@render status(questionStatus(word, questionFact?.resolution))}</span>
			</div>
		{:else}
			{@const target = toolTarget(item)}
			{@const progress = toolProgress(item)}
			{@const diagnostic = firstDiagnostic(item)}
			<div class="headline">
				<button type="button" class="summary" aria-expanded={expanded} aria-controls={expanded ? detailId : undefined} onclick={() => (expanded = !expanded)}>
					<span class="subject">
						<span aria-hidden="true">{expanded ? "▾" : "▸"}</span>
						<strong class="item-label">{item.kind === "commandExecution" ? "Shell" : item.kind === "fileChange" ? "Edit" : approvalText(item.name) || "Tool"}</strong>
						{#if item.kind === "commandExecution"}
							<CommandCard command={item.command} inline />
						{:else if target}
							<span class="target">{target}</span>
						{/if}
					</span>
					<span class="meta">
						{@render status(word)}
						{#if item.kind === "commandExecution" && item.exitCode !== null}
							<span class:nonzero={item.exitCode !== 0}>exit {item.exitCode}</span>
						{/if}
						{#if progress}<span>{progress}</span>{/if}
						{#if item.kind !== "fileChange" && item.durationMs !== null}
							<span>{formatDuration(item.durationMs)}</span>
						{/if}
					</span>
					{#if diagnostic}<span class="diagnostic">{diagnostic}</span>{/if}
				</button>
				{#if onOpen}
					<button type="button" class="quiet" aria-label="Open full text" onclick={onOpen}>Open</button>
				{/if}
			</div>
			{#if expanded}
				{@render details(item)}
			{/if}
		{/if}
	</article>
{/if}

<style>
	.tool-item {
		min-width: 0;
		container-type: inline-size;
	}

	.headline, .summary, .subject, .meta {
		display: flex;
		align-items: center;
		min-width: 0;
		gap: var(--space-2);
	}

	.tool-item .summary {
		flex: 1;
		flex-wrap: wrap;
		border-color: transparent;
		background: transparent;
		padding: var(--space-1) var(--space-2);
		transition: none;
	}

	div.summary, .subject, .meta, .diagnostic {
		text-align: start;
		white-space: normal;
		line-height: var(--leading-body);
		font-size: var(--size-small);
		font-weight: var(--weight-text);
	}

	.subject {
		flex: 1;
	}

	.item-label {
		font-weight: var(--weight-strong);
		overflow-wrap: anywhere;
	}

	.subject .item-label { min-width: 0; }

	.target {
		flex: 1;
		min-width: 0;
		font-family: var(--face-mono);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.meta {
		flex-wrap: wrap;
		margin-inline-start: auto;
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		overflow-wrap: anywhere;
	}

	.nonzero {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.diagnostic {
		flex-basis: 100%;
		overflow-wrap: anywhere;
		font-family: var(--face-mono);
		font-size: var(--size-caption);
	}

	.detail {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-2);
		padding-inline-start: var(--space-3);
		margin-block-start: var(--space-2);
		border-inline-start: var(--border-width) solid var(--line);
		color: var(--dim);
		font-size: var(--size-caption);
	}

	pre {
		margin: 0;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		color: var(--text);
		font-family: var(--face-mono);
		line-height: var(--leading-code);
	}

	@container (max-width: 40rem) {
		.subject { flex-basis: 100%; }
		.meta { margin-inline-start: 0; }
		.headline { align-items: flex-start; }
	}
</style>
