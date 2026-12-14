<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import type { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();

function start(): void {
	if (session.startingThread) return;
	void session.createThread();
	session.closePanel();
}
</script>

<Panel title="Start a new thread?" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p>The new thread uses the selected model.</p>
		{/if}
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" aria-disabled={session.startingThread} onclick={start}>Start thread</button>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>Cancel</button>
		{/if}
	{/snippet}
</Panel>
