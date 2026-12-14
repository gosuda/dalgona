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
	if (open) void choice.load(session, "tree");
});

async function move(): Promise<void> {
	if (busy || choice.selected === null) return;
	busy = true;
	choice.error = "";
	const opened = session.openedPanel;
	try {
		await session.setLeaf(choice.selected);
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened === session.openedPanel)
			choice.error =
				failure instanceof Error ? failure.message : String(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Move to another branch" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p>Choose the turn that the thread continues from.</p>
			<TurnList
				name="tree-turn"
				turns={choice.turns}
				selected={choice.selected}
				emptyText="No branches yet. Rewind a turn and send a new message to branch."
				onSelect={(turnId) => (choice.selected = turnId)}
			/>
		{/if}
		<p class="error" role="alert">{choice.error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" disabled={choice.selected === null} aria-disabled={busy ? "true" : undefined} onclick={() => void move()}>Switch branch</button>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>Close</button>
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
