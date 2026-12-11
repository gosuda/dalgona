<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { BugBundleResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let note = $state("");
let preview = $state<BugBundleResult | null>(null);
let consent = $state(false);
let busy = $state(false);
let error = $state("");

$effect(() => {
	if (!open) return;
	consent = false;
	error = "";
});

async function buildPreview(): Promise<void> {
	if (busy) return;
	busy = true;
	error = "";
	consent = false;
	try {
		preview = await session.createBugBundle({ submit: false, note });
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		busy = false;
	}
}

async function submitBundle(): Promise<void> {
	if (busy || !consent || preview === null) return;
	busy = true;
	error = "";
	try {
		preview = await session.createBugBundle({ submit: true, note });
		session.notify("info", "Diagnostic issue bundle prepared");
	} catch (failure) {
		error = errorMessage(failure);
	} finally {
		busy = false;
	}
}
</script>

<Panel title="Bug report" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<p class="dim">
				Tier 1 writes a redacted bundle locally and uploads nothing. Tier 2 submits only after explicit consent.
			</p>

			<label class="field">
				<span>What went wrong? (optional)</span>
				<textarea
					rows="3"
					bind:value={note}
					placeholder="Describe the steps or symptom…"
				></textarea>
			</label>

			{#if preview !== null}
				<section class="bundle-card" aria-label="Redacted preview">
					<dl class="bundle-facts">
						<div>
							<dt>Local bundle</dt>
							<dd><code>{preview.bundlePath}</code></dd>
						</div>
						<div>
							<dt>Redacted values</dt>
							<dd>{preview.redactedCount}</dd>
						</div>
						{#if preview.issueUrl}
							<div>
								<dt>Issue draft</dt>
								<dd>
									<a href={preview.issueUrl} target="_blank" rel="noreferrer">{preview.issueUrl}</a>
								</dd>
							</div>
						{/if}
					</dl>
					<label class="consent-row">
						<input type="checkbox" bind:checked={consent} />
						<span>I reviewed the redacted bundle and want to submit this report.</span>
					</label>
				</section>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
			{#if preview === null}
				<button
					type="button"
					class="point"
					aria-disabled={busy ? "true" : undefined}
					onclick={() => void buildPreview()}
				>
					{busy ? "Preparing…" : "Build redacted preview"}
				</button>
			{:else}
				<button
					type="button"
					class="quiet"
					aria-disabled={busy ? "true" : undefined}
					onclick={() => void buildPreview()}
				>
					Rebuild preview
				</button>
				<button
					type="button"
					class="point"
					aria-disabled={busy || !consent ? "true" : undefined}
					onclick={() => void submitBundle()}
				>
					{busy ? "Submitting…" : "Submit report"}
				</button>
			{/if}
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
		margin-block-end: var(--space-3);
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

	.bundle-card {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-3);
		margin-block-end: var(--space-2);
	}

	.bundle-facts {
		margin: 0;
		display: grid;
		gap: var(--space-2);
	}

	.bundle-facts dt {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.bundle-facts dd {
		margin: var(--space-1) 0 0;
		overflow-wrap: anywhere;
		font-size: var(--size-small);
	}

	.consent-row {
		font-size: var(--size-small);
		color: var(--text);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
