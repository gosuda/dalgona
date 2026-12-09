<script lang="ts">
import KeywordText from "#lib/components/KeywordText.svelte";
import Markdown from "#lib/components/Markdown.svelte";
import type { RowProps } from "#lib/components/rows/types.ts";

let { item, running, onRewind }: RowProps = $props();
</script>

{#if item.kind === "userMessage"}
	<article class="user-message">
		<span class="item-label">You</span>
		<p class="prose"><KeywordText text={item.text} matches={item.keywords} /></p>
		{#if item.keywords.length > 0}
			<p class="keywords">Keywords: {item.keywords.map((match) => match.word).join(", ")}</p>
		{/if}
		{#if onRewind !== undefined}
			<button type="button" class="rewind" onclick={() => onRewind(item.turnId)}>Rewind to here</button>
		{/if}
	</article>
{:else if item.kind === "agentMessage"}
	<article class="agent-message">
		<span class="item-label">dalgona</span>
		<div class="prose">
			<Markdown text={item.text} streaming={!item.complete && running} />
		</div>
	</article>
{/if}

<style>
	.item-label {
		display: block;
		margin-block-end: var(--space-2);
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-control);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.user-message {
		border-inline-start: 2px solid var(--accent-text);
		padding: var(--space-2) var(--space-4);
		background: var(--tone);
	}

	.user-message .prose {
		max-width: 70ch;
		margin: 0;
		letter-spacing: var(--tracking-body);
		line-height: 1.6;
		white-space: pre-wrap;
		text-wrap-style: stable;
	}

	.agent-message {
		padding-block: var(--space-2);
	}

	.agent-message .prose {
		max-width: 70ch;
		letter-spacing: var(--tracking-body);
		line-height: 1.6;
		text-wrap-style: stable;
	}

	.keywords {
		margin: var(--space-2) 0 0;
		color: var(--dim);
		font-size: var(--size-caption);
	}
</style>
