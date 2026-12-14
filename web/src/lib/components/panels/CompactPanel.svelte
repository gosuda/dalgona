<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly session: Session;
	readonly method: "clear" | "compact";
}

let { session, method }: Props = $props();
const open = $derived(session.panel === method);
const clearing = $derived(method === "clear");
let error = $state("");
let busy = $state(false);

$effect(() => {
	if (!open) error = "";
});

async function confirm(): Promise<void> {
	if (busy) return;
	busy = true;
	error = "";
	const opened = session.openedPanel;
	try {
		if (clearing) await session.clearContext();
		else await session.compactThread();
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened === session.openedPanel) error = errorMessage(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title={clearing ? "Clear the model context?" : "Compact the context"} {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open && clearing}
			<p>The model will start fresh without a summary. Earlier messages stay visible and this thread keeps its settings.</p>
		{:else if open}
			<p>Compact this thread? Earlier turns stay in the journal.</p>
		{/if}
		<p class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" aria-disabled={busy ? "true" : undefined} onclick={() => void confirm()}>{clearing ? "Clear context" : "Compact"}</button>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>Cancel</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
