<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { oneLine } from "#lib/oneLine.ts";
import type { Session } from "#lib/session.svelte.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import { faultNotices, textFault } from "#lib/text/fields.ts";
import { isBlank } from "#lib/text/validate.ts";
import type { ReviewTarget } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
const uid = $props.id();
let kind = $state<ReviewTarget["type"]>("uncommittedChanges");
let branch = $state("");
let sha = $state("");
let instructions = $state("");
let error = $state("");
let busy = $state(false);

function typed(text: string, blank: string): string | null {
	if (isBlank(text)) return blank;
	const fault = textFault(text);
	return fault === null ? null : faultNotices[fault];
}

function target(): ReviewTarget | string {
	if (kind === "baseBranch") {
		return typed(branch, "Enter a base branch.") ?? { type: kind, branch };
	}
	if (kind === "commit") {
		return typed(sha, "Enter a commit id.") ?? { type: kind, sha };
	}
	if (kind === "custom") {
		return (
			typed(instructions, "Enter review instructions.") ?? {
				type: kind,
				instructions,
			}
		);
	}
	return { type: kind };
}

async function start(): Promise<void> {
	if (busy) return;
	error = "";
	const choice = target();
	if (typeof choice === "string") {
		error = choice;
		return;
	}
	const opened = session.openedPanel;
	busy = true;
	try {
		await session.startReview(choice);
		session.closePanelIf(opened);
	} catch (failure) {
		error = failure instanceof Error ? failure.message : String(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Review changes" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<fieldset
				onchange={(event) => {
					if (event.target instanceof HTMLInputElement && event.target.type === "radio") error = "";
				}}
			>
				<legend>Review target</legend>
				<label><input type="radio" name="review-target" value="uncommittedChanges" bind:group={kind} /> Uncommitted changes</label>
				<label><input type="radio" name="review-target" value="baseBranch" bind:group={kind} /> Base branch</label>
				{#if kind === "baseBranch"}
					<input type="text" bind:value={branch} aria-label="Base branch name" aria-invalid={error === "" ? undefined : "true"} aria-describedby="{uid}-error" oninput={() => (error = "")} {@attach oneLine((message) => (error = message))} {@attach clusterDeletion} />
				{/if}
				<label><input type="radio" name="review-target" value="commit" bind:group={kind} /> Commit</label>
				{#if kind === "commit"}
					<input type="text" bind:value={sha} aria-label="Commit id" aria-invalid={error === "" ? undefined : "true"} aria-describedby="{uid}-error" oninput={() => (error = "")} {@attach oneLine((message) => (error = message))} {@attach clusterDeletion} />
				{/if}
				<label><input type="radio" name="review-target" value="custom" bind:group={kind} /> Custom</label>
				{#if kind === "custom"}
					<textarea bind:value={instructions} aria-label="Review instructions" aria-invalid={error === "" ? undefined : "true"} aria-describedby="{uid}-error" oninput={() => (error = "")} {@attach clusterDeletion}></textarea>
				{/if}
			</fieldset>
		{/if}
		<p id="{uid}-error" class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="point" aria-disabled={busy ? "true" : undefined} onclick={() => void start()}>Start review</button>
			<button type="button" class="quiet" onclick={() => session.closePanel()}>Cancel</button>
		{/if}
	{/snippet}
</Panel>

<style>
	fieldset {
		display: grid;
		gap: var(--space-2);
		margin: 0;
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-control);
		padding: var(--space-3);
	}

	legend {
		padding-inline: var(--space-2);
		color: var(--dim);
	}

	label {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control-height);
	}

	@media (pointer: coarse) {
		label {
			min-height: var(--control-height-coarse);
			min-width: var(--control-height-coarse);
		}
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
