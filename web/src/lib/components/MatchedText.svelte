<script lang="ts">
import type { Span } from "#lib/completion.ts";
import EscapedText from "#lib/components/EscapedText.svelte";
import { highlightSegments } from "#lib/palette.ts";

interface Props {
	readonly text: string;
	readonly spans?: readonly Span[] | undefined;
}

let { text, spans }: Props = $props();
</script>

{#if spans?.length}
	{#each highlightSegments(text, spans) as segment}
		{#if segment.matched}
			<mark class="palette-match"><EscapedText text={segment.text} /></mark>
		{:else}
			<EscapedText text={segment.text} />
		{/if}
	{/each}
{:else}
	<EscapedText {text} />
{/if}

<style>
	.palette-match {
		background: transparent;
		color: var(--accent-text);
		font-weight: var(--weight-strong);
		text-decoration: underline;
		text-underline-offset: 2px;
	}
</style>
