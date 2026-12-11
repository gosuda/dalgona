<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import TurnList from "#lib/components/panels/TurnList.svelte";
import type { Session } from "#lib/session.svelte.ts";
import type { TreeTurn } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let turns = $state<readonly TreeTurn[]>([]);
let selected = $state<string | null>(null);
let error = $state("");
let busy = $state(false);

$effect(() => {
	if (open) void load();
});

async function load(): Promise<void> {
	error = "";
	try {
		turns = await session.threadTurns();
		selected = turns.find((turn) => turn.active)?.turnId ?? null;
	} catch (failure) {
		error = failure instanceof Error ? failure.message : String(failure);
	}
}

async function move(): Promise<void> {
	if (busy || selected === null) return;
	busy = true;
	error = "";
	const opened = session.openedPanel;
	try {
		await session.setLeaf(selected);
		session.closePanelIf(opened);
	} catch (failure) {
		error = failure instanceof Error ? failure.message : String(failure);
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
				{turns}
				{selected}
				emptyText="This thread has no branches yet."
				onSelect={(turnId) => (selected = turnId)}
			/>
		{/if}
		<p class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" disabled={selected === null} aria-disabled={busy ? "true" : undefined} onclick={() => void move()}>Switch branch</button>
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
