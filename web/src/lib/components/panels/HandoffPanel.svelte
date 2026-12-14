<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let goal = $state("");
let busy = $state(false);
let error = $state("");

$effect(() => {
	if (!open) return;
	goal = "";
	error = "";
});

async function startHandoff(): Promise<void> {
	if (busy) return;
	const opened = session.openedPanel;
	busy = true;
	error = "";
	try {
		await session.handoffThread(goal);
		session.notify("info", "Started handoff thread");
		session.closePanelIf(opened);
	} catch (failure) {
		if (opened === session.openedPanel) error = errorMessage(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Hand off thread" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p class="dim">
				Summarize the current thread into a clean brief and open a fresh thread with full context room.
			</p>
			<label class="field">
				<span>Next goal (optional)</span>
				<textarea
					rows="3"
					bind:value={goal}
					placeholder="What should the new thread focus on next?"
				></textarea>
			</label>
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Cancel
			</button>
			<button
				type="button"
				class="point"
				aria-disabled={busy ? "true" : undefined}
				onclick={() => void startHandoff()}
			>
				{busy ? "Creating…" : "Create handoff thread"}
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.dim {
		margin: 0 0 var(--space-3);
		color: var(--dim);
		font-size: var(--size-small);
	}

	.field {
		display: grid;
		gap: var(--space-1);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.field textarea {
		min-width: 0;
		width: 100%;
		padding: var(--space-2) var(--space-3);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
		resize: vertical;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
