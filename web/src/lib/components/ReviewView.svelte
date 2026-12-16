<script lang="ts">
import { getAbortSignal } from "svelte";
import Markdown from "#lib/components/Markdown.svelte";
import Panel from "#lib/components/panels/Panel.svelte";
import CommandCard from "#lib/components/rows/CommandCard.svelte";
import FileChangeRow from "#lib/components/rows/FileChangeRow.svelte";
import { formatDuration } from "#lib/format.ts";
import { stateKey } from "#lib/labels.ts";
import { stateWords } from "#lib/language.generated.ts";
import { approvalText } from "#lib/text/display.ts";
import type { OutputPage, TranscriptItem } from "#lib/types.ts";
import { isPrivateAsk, tailoredOutput, toolArguments } from "#lib/verbosity.ts";

interface Props {
	readonly target: TranscriptItem | null;
	readonly ambiguousSpill?: boolean;
	readonly readOutput: (itemId: string, offset: number) => Promise<OutputPage>;
	readonly onClose: () => void;
	readonly onAnnounce?: ((text: string) => void) | undefined;
	readonly onQuote?: ((text: string) => void) | undefined;
}

let {
	target,
	ambiguousSpill = false,
	readOutput,
	onClose,
	onAnnounce,
	onQuote,
}: Props = $props();
const item = $derived(target && !isPrivateAsk(target) ? target : null);
let diffView = $state<"unified" | "split">("unified");
let loaded = $state.raw<{ item: TranscriptItem; text: string } | null>(null);

function checkOutputPage(
	page: OutputPage,
	offset: number,
	total: number,
): void {
	if (
		page.total !== total ||
		page.offset !== offset ||
		page.next > total ||
		page.next < offset ||
		(page.next === offset && offset < total)
	)
		throw new Error("Output range unavailable");
}

async function loadSpill(
	current: TranscriptItem,
	signal: AbortSignal,
): Promise<void> {
	let text = "";
	let offset = 0;
	let total: number | undefined;
	try {
		for (;;) {
			const page = await readOutput(current.id, offset);
			if (signal.aborted) return;
			total ??= page.total;
			checkOutputPage(page, offset, total);
			text += page.text;
			if (page.next === total) break;
			offset = page.next;
		}
	} catch (error) {
		if (signal.aborted) return;
		const reason = error instanceof Error ? error.message : String(error);
		text = `Could not load the full output: ${reason}. Reopen this row to try again.`;
	}
	loaded = { item: current, text };
}

$effect(() => {
	const source = item;
	loaded = null;
	if (!source || !("spill" in source) || !source.spill || ambiguousSpill)
		return;
	void loadSpill(source, getAbortSignal());
});

const output = $derived.by(() => {
	if (item?.kind !== "toolCall" && item?.kind !== "commandExecution") return "";
	let text = item.output;
	if (item.spill && !ambiguousSpill) {
		if (loaded?.item !== item) return "Loading the full output…";
		text = loaded.text;
	}
	return approvalText(item.kind === "toolCall" ? tailoredOutput(text) : text);
});
</script>

<Panel title="Full text" open={item !== null} {onClose}>
	{#if item !== null}
		<section class="full-item">
			{#if item.kind === "fileChange"}
				{#if item.changes.length}
					<div class="diff-controls" role="group" aria-label="Diff layout">
						<button type="button" class={diffView === "unified" ? undefined : "quiet"} aria-pressed={diffView === "unified"} onclick={() => (diffView = "unified")}>Unified</button>
						<button type="button" class={diffView === "split" ? undefined : "quiet"} aria-pressed={diffView === "split"} onclick={() => (diffView = "split")}>Split</button>
					</div>
				{/if}
				<FileChangeRow {item} {onQuote} view={diffView} />
			{:else if item.kind === "commandExecution" || item.kind === "toolCall"}
				{@const state = stateKey(item.status)}
				{#if item.kind === "commandExecution"}
					<CommandCard command={item.command} modal {onAnnounce} />
				{:else}
					<p class="label">{approvalText(item.name)}</p>
					{@const args = toolArguments(item)}
					{#if args}<pre>{args}</pre>{/if}
				{/if}
				<p class="meta">
					{state === null ? approvalText(item.status) : stateWords[state]}{item.kind === "commandExecution" && item.exitCode !== null ? ` · exit ${item.exitCode}` : ""}{item.durationMs !== null ? ` · ${formatDuration(item.durationMs)}` : ""}
				</p>
				{#if item.spill && ambiguousSpill}
					<p>Full output unavailable: this call ID is reused.</p>
				{:else if item.kind === "commandExecution" && item.outputTruncated}
					<p>Earlier output unavailable while running.</p>
				{/if}
				{#if output}<pre>{output}</pre>{/if}
			{:else if item.kind === "reasoning"}
				<p class="prose reasoning">{item.text}</p>
			{:else if item.kind === "agentMessage"}
				<Markdown text={item.text} streaming={false} />
			{:else if item.kind === "userMessage"}
				<p class="prose">{item.text}</p>
			{/if}
		</section>
	{/if}
	{#snippet footer()}
		<button type="button" onclick={onClose}>Close</button>
	{/snippet}
</Panel>

<style>
	.diff-controls {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
		margin-block-end: var(--space-3);
	}

	.full-item {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-3);
		margin-block-end: var(--space-4);
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.meta,
	.label {
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}

	pre {
		margin: 0;
		overflow-x: auto;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		color: var(--text);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		line-height: var(--leading-code);
	}

	.reasoning {
		margin: 0;
		white-space: pre-wrap;
		color: var(--dim);
	}
</style>
