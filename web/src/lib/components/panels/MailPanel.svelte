<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { countLabel } from "#lib/labels.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { MailStatus } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let status: MailStatus | null = $state(null);
let error = $state("");
let busy = $state(false);

$effect(() => {
	if (open) void refresh();
});

function message(failure: unknown): string {
	return failure instanceof Error ? failure.message : String(failure);
}

async function refresh(): Promise<void> {
	status = null;
	error = "";
	try {
		status = await session.readMail();
	} catch (failure) {
		error = message(failure);
	}
}

async function toggle(): Promise<void> {
	if (busy || status === null) return;
	busy = true;
	error = "";
	try {
		status = await session.setRunOnMail(!status.runOnMail);
	} catch (failure) {
		error = message(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Mail" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			{#if status !== null}
				<p>{status.runOnMail ? "Run-on-mail is on" : "Run-on-mail is off"}</p>
				<p class="dim mail-counts">
					{countLabel(status.pending, "message pending", "messages pending")} · {countLabel(status.autoTurns, "automatic turn", "automatic turns")}
				</p>
				{#if status.heldReason !== ""}
					<p>{status.heldReason}</p>
				{/if}
			{:else if error === ""}
				<p class="dim">Reading mail status.</p>
			{/if}
			<p class="dim">
				With run-on-mail on, mail from session peers starts a turn while the thread is idle. Your next message always takes the pending mail.
			</p>
		{/if}
		<p class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" aria-disabled={busy || status === null ? "true" : undefined} onclick={() => void toggle()}>
				{status?.runOnMail ? "Turn run-on-mail off" : "Turn run-on-mail on"}
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.dim {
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
