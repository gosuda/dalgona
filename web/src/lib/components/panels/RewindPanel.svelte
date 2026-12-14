<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import TurnList from "#lib/components/panels/TurnList.svelte";
import { TurnSelection } from "#lib/components/panels/turnSelection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
const choice = new TurnSelection();
let busy = $state(false);

$effect(() => {
	if (open) void choice.load(session, "rewind");
});

async function rewind(): Promise<void> {
	if (busy || choice.selected === null) return;
	busy = true;
	choice.error = "";
	const opened = session.openedPanel;
	try {
		await session.rewindTo(choice.selected);
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened === session.openedPanel) {
			choice.error =
				failure instanceof Error ? failure.message : String(failure);
		}
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Rewind to a turn" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<TurnList
				name="rewind-turn"
				turns={choice.turns}
				selected={choice.selected}
				emptyText="No turns to rewind on this branch. Send a message first."
				onSelect={(turnId) => (choice.selected = turnId)}
			/>
			<p class="confirm">
				Rewind to before this turn? Later turns leave the active path. Files changed by later turns are not reverted.
			</p>
		{/if}
		<p class="error" role="alert">{choice.error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" disabled={choice.selected === null} aria-disabled={busy ? "true" : undefined} onclick={() => void rewind()}>Rewind</button>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>Close</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.confirm {
		margin-block: var(--space-4) 0;
		color: var(--dim);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
