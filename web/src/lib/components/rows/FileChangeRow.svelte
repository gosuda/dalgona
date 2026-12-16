<script lang="ts">
import DiffCard from "#lib/components/DiffCard.svelte";
import type { RowProps } from "#lib/components/rows/types.ts";
import { approvalText } from "#lib/text/display.ts";
import type { FileChange, TranscriptItem } from "#lib/types.ts";

interface Props {
	item: Extract<TranscriptItem, { kind: "fileChange" }>;
	view?: "unified" | "split";
	onInspectFlow?: RowProps["onInspectFlow"];
	onQuote?: ((text: string) => void) | undefined;
}

let { item, view = "unified", onInspectFlow, onQuote }: Props = $props();

function displayed(change: FileChange): FileChange {
	const path = approvalText(change.path);
	const diff = approvalText(change.diff);
	if (path === change.path && diff === change.diff) return change;
	return { ...change, path, diff };
}
</script>

{#if item.decline}
	{#if item.changes.length === 0 && item.decline.paths.length > 0}
		<code>{approvalText(item.decline.paths.join(", "))}</code>
	{/if}
	{#if item.decline.reason}
		<p class="decline">{approvalText(item.decline.reason)}</p>
	{/if}
{/if}
{#each item.changes as change, index (`${index}:${change.path}`)}
	<DiffCard change={displayed(change)} open limit={Number.POSITIVE_INFINITY} {view} {onInspectFlow} {onQuote} />
{/each}
{#if item.review !== null}
	<p class="edit-review" data-verdict={item.review.verdict}>{approvalText(item.review.summary)}</p>
{/if}

<style>
	code,
	.decline,
	.edit-review {
		margin: 0;
		overflow-wrap: anywhere;
	}

	.edit-review {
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
