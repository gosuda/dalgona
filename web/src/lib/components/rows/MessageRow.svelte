<script lang="ts">
import { onDestroy } from "svelte";
import KeywordText from "#lib/components/KeywordText.svelte";
import Markdown from "#lib/components/Markdown.svelte";
import type { RowProps } from "#lib/components/rows/types.ts";

let { item, running, onFork, onRewind }: RowProps = $props();
let copied = $state(false);
let copyTimer: ReturnType<typeof setTimeout> | undefined;

onDestroy(() => clearTimeout(copyTimer));

async function copyMessage(text: string): Promise<void> {
	const write = navigator.clipboard?.writeText;
	if (typeof write !== "function") {
		copied = false;
		return;
	}
	try {
		await write.call(navigator.clipboard, text);
		copied = true;
		clearTimeout(copyTimer);
		copyTimer = setTimeout(() => {
			copied = false;
		}, 1800);
	} catch {
		copied = false;
	}
}
</script>

{#if item.kind === "userMessage"}
	<article class="user-message">
		<header class="message-head">
			<span class="item-label">You</span>
			<div class="turn-actions">
				<button
					type="button"
					class="quiet"
					onclick={() => void copyMessage(item.text)}
				>{copied ? "Copied" : "Copy"}</button>
				{#if onFork !== undefined}
					<button
						type="button"
						class="quiet"
						onclick={() => onFork(item.turnId)}
					>Fork</button>
				{/if}
				{#if onRewind !== undefined}
					<button
						type="button"
						class="quiet rewind"
						aria-label="Rewind to here"
						onclick={() => onRewind(item.turnId)}
					>Rewind</button>
				{/if}
			</div>
		</header>
		<p class="prose"><KeywordText text={item.text} matches={item.keywords} /></p>
		{#if item.keywords.length > 0}
			<p class="keywords">Keywords: {item.keywords.map((match) => match.word).join(", ")}</p>
		{/if}
	</article>
{:else if item.kind === "agentMessage"}
	<article class="agent-message">
		<header class="message-head">
			<span class="item-label">dalgona</span>
			<div class="turn-actions">
				<button
					type="button"
					class="quiet"
					onclick={() => void copyMessage(item.text)}
				>{copied ? "Copied" : "Copy"}</button>
				{#if onFork !== undefined && item.turnId !== undefined}
					{@const turnId = item.turnId}
					<button
						type="button"
						class="quiet"
						onclick={() => onFork(turnId)}
					>Fork</button>
				{/if}
			</div>
		</header>
		<div class="prose">
			<Markdown text={item.text} streaming={!item.complete && running} />
		</div>
	</article>
{/if}

<style>
	.message-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-block-end: var(--space-2);
	}

	.item-label {
		display: block;
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.turn-actions {
		display: inline-flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
	}

	@media (hover: hover) and (pointer: fine) {
		.turn-actions {
			opacity: 0;
			transition: opacity var(--motion-quick) var(--ease);
		}

		article:hover .turn-actions,
		article:focus-within .turn-actions {
			opacity: 1;
		}
	}

	.user-message {
		border-inline-start: var(--selection-bar-width) solid var(--accent-text);
		padding: var(--space-2) var(--space-4);
		background: var(--tone);
	}

	.user-message .prose {
		max-width: 70ch;
		margin: 0;
		letter-spacing: var(--tracking-body);
		line-height: var(--leading-body);
		white-space: pre-wrap;
		text-wrap-style: stable;
	}

	.agent-message {
		padding-block: var(--space-2);
	}

	.agent-message .prose {
		max-width: 70ch;
		letter-spacing: var(--tracking-body);
		line-height: var(--leading-body);
		text-wrap-style: stable;
	}

	.keywords {
		margin: var(--space-2) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}
</style>
