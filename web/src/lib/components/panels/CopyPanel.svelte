<script lang="ts">
import Panel from "#lib/components/panels/Panel.svelte";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { ThreadExportResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
let format = $state<"markdown" | "json">("markdown");
let exported = $state<ThreadExportResult | null>(null);
let loading = $state(false);
let error = $state("");

const lastReply = $derived.by(() => {
	for (let i = session.transcript.items.length - 1; i >= 0; i -= 1) {
		const item = session.transcript.items[i];
		if (item?.kind === "agentMessage" && item.text.trim() !== "") {
			return item.text;
		}
	}
	return "";
});

$effect(() => {
	if (!open) return;
	exported = null;
	error = "";
});

async function copyText(text: string, label: string): Promise<void> {
	if (text === "") return;
	error = "";
	try {
		await navigator.clipboard.writeText(text);
		session.notify("info", `Copied ${label}`);
	} catch {
		error = "Unable to copy. Allow clipboard access and try again.";
	}
}

async function runExport(nextFormat: "markdown" | "json"): Promise<void> {
	format = nextFormat;
	loading = true;
	error = "";
	try {
		exported = await session.exportThread(nextFormat);
	} catch (failure) {
		exported = null;
		error = errorMessage(failure);
	} finally {
		loading = false;
	}
}

function downloadExport(): void {
	if (exported === null) return;
	const blob = new Blob([exported.content], {
		type: format === "json" ? "application/json" : "text/markdown",
	});
	const url = URL.createObjectURL(blob);
	const link = document.createElement("a");
	link.href = url;
	link.download =
		exported.filename || `thread.${format === "json" ? "json" : "md"}`;
	link.click();
	URL.revokeObjectURL(url);
}
</script>

<Panel title="Copy and export" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			<div class="copy-actions">
				<button
					type="button"
					class="point"
					aria-disabled={lastReply === "" ? "true" : undefined}
					onclick={() => void copyText(lastReply, "last reply")}
				>
					Copy last reply
				</button>
				<button
					type="button"
					class="quiet"
					aria-disabled={loading ? "true" : undefined}
					onclick={() => void runExport("markdown")}
				>
					Export Markdown
				</button>
				<button
					type="button"
					class="quiet"
					aria-disabled={loading ? "true" : undefined}
					onclick={() => void runExport("json")}
				>
					Export JSON
				</button>
			</div>

			{#if lastReply === ""}
				<p class="dim">No reply to copy yet. Send a message and wait for a reply.</p>
			{/if}

			{#if loading}
				<p class="dim">Exporting thread…</p>
			{:else if exported !== null}
				<div class="export-bar">
					<code>{exported.filename}</code>
					<div class="export-buttons">
						<button
							type="button"
							class="quiet"
							onclick={() => void copyText(exported?.content ?? "", exported?.filename ?? "export")}
						>
							Copy export
						</button>
						<button type="button" class="quiet" onclick={downloadExport}>
							Download
						</button>
					</div>
				</div>
				<pre class="export-preview">{exported.content.slice(0, 4000)}</pre>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button type="button" class="quiet" onclick={() => session.closePanel()}>
				Close
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.copy-actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-block-end: var(--space-3);
	}

	.export-bar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-block-end: var(--space-2);
		font-size: var(--size-caption);
	}

	.export-buttons {
		display: inline-flex;
		gap: var(--space-1);
	}

	.export-preview {
		max-height: 18rem;
		overflow-y: auto;
		overscroll-behavior: contain;
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		font-size: var(--size-caption);
	}

	.dim {
		color: var(--dim);
		margin: 0 0 var(--space-2);
		font-size: var(--size-small);
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}
</style>
