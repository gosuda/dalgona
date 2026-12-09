<script lang="ts">
import { tick } from "svelte";
import { MediaQuery } from "svelte/reactivity";
import DiffCard from "#lib/components/DiffCard.svelte";
import { isImeKey } from "#lib/ime.ts";
import { countLabel } from "#lib/labels.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import {
	type ChangedFileEntry,
	changedFilesTotals,
	filterChangedFiles,
} from "#lib/transcript.ts";

interface Props {
	readonly open: boolean;
	readonly threadId?: string | null;
	readonly files: readonly ChangedFileEntry[];
	readonly onClose: () => void;
}

let { open, threadId = null, files, onClose }: Props = $props();

const narrowSheet = new MediaQuery("(max-width: 60rem)");
let query = $state("");
let diffView = $state<"unified" | "split">("unified");
let selectedPath = $state<string | null>(null);
let drawerEl = $state<HTMLElement>();
let sheetDialog = $state<HTMLDialogElement>();
let filterInput = $state<HTMLInputElement>();
let closeButton = $state<HTMLButtonElement>();
let composing = $state(false);
let heldEscape = false;
let lastThreadId = $state<string | null | undefined>(undefined);

const filtered = $derived(filterChangedFiles(files, query));
const totals = $derived(changedFilesTotals(filtered));
const visibleFiles = $derived(
	selectedPath !== null && filtered.some((entry) => entry.path === selectedPath)
		? filtered.filter((entry) => entry.path === selectedPath)
		: filtered,
);

$effect(() => {
	const current = threadId;
	if (lastThreadId !== undefined && current !== lastThreadId) {
		query = "";
		selectedPath = null;
	}
	lastThreadId = current;
});

$effect(() => {
	if (!open) return;
	if (
		selectedPath !== null &&
		!files.some((entry) => entry.path === selectedPath)
	) {
		selectedPath = null;
	}
});

$effect(() => {
	const node = sheetDialog;
	if (node === undefined) return;
	const modalOpen = open && narrowSheet.current;
	if (modalOpen && !node.open) {
		composing = false;
		heldEscape = false;
		node.showModal();
		void tick().then(() => {
			if (!open || !narrowSheet.current || !node.open) return;
			const target = filterInput ?? closeButton ?? node;
			target.focus();
		});
	} else if (!modalOpen && node.open) {
		composing = false;
		heldEscape = false;
		node.close();
	}
});

$effect(() => {
	const node = sheetDialog;
	return () => {
		if (node?.open) {
			node.close();
		}
	};
});

function basename(path: string): string {
	return path.split(/[\\/]/).findLast((part) => part !== "") ?? path;
}

function toggleFile(path: string): void {
	selectedPath = selectedPath === path ? null : path;
}

function onWindowKeydown(event: KeyboardEvent): void {
	if (!open || narrowSheet.current || event.defaultPrevented || isImeKey(event))
		return;
	if (event.key !== "Escape") return;
	const focused = document.activeElement;
	if (!focused || !drawerEl?.contains(focused)) {
		return;
	}
	event.preventDefault();
	onClose();
}

function onSheetKeydown(event: KeyboardEvent): void {
	if (event.key !== "Escape") return;
	event.preventDefault();
	if (isImeKey(event)) heldEscape = true;
	if (composing || isImeKey(event)) return;
	onClose();
}

function onSheetKeyup(event: KeyboardEvent): void {
	if (event.key === "Escape") heldEscape = false;
}

function onSheetCancel(event: Event): void {
	event.preventDefault();
	if (composing || heldEscape) return;
	onClose();
}

function onSheetPointerdown(event: PointerEvent): void {
	if (event.target === sheetDialog) {
		onClose();
	}
}
</script>

<svelte:window onkeydown={onWindowKeydown} />

{#snippet drawerBody()}
	<header class="drawer-head">
		<div class="drawer-title">
			<h3>Changed files</h3>
			{#if files.length > 0}
				<p class="drawer-summary">
					<span>{countLabel(filtered.length, "file", "files")}</span>
					<span class="added">+{totals.additions}</span>
					<span class="removed">−{totals.deletions}</span>
				</p>
			{/if}
		</div>
		<button
			bind:this={closeButton}
			type="button"
			class="quiet"
			onclick={onClose}
		>Close</button>
	</header>

	{#if files.length === 0}
		<p class="empty">No changed files in this thread yet.</p>
	{:else}
		<div class="drawer-controls">
			<input
				bind:this={filterInput}
				type="search"
				class="file-filter"
				aria-label="Filter changed files"
				placeholder="Filter files…"
				bind:value={query}
				{@attach clusterDeletion}
			/>
			<div class="diff-mode" role="group" aria-label="Diff layout">
				<button
					type="button"
					class={diffView === "unified" ? undefined : "quiet"}
					aria-pressed={diffView === "unified"}
					onclick={() => (diffView = "unified")}
				>Unified</button>
				<button
					type="button"
					class={diffView === "split" ? undefined : "quiet"}
					aria-pressed={diffView === "split"}
					onclick={() => (diffView = "split")}
				>Split</button>
			</div>
		</div>

		{#if filtered.length === 0}
			<p class="empty">No changed files match the filter.</p>
		{:else}
			<div class="file-strip" role="group" aria-label="Changed file list">
				{#if selectedPath !== null}
					<button
						type="button"
						class="quiet"
						onclick={() => (selectedPath = null)}
					>All files</button>
				{/if}
				{#each filtered as entry (entry.path)}
					<button
						type="button"
						class={selectedPath === entry.path ? undefined : "quiet"}
						aria-pressed={selectedPath === entry.path}
						title={entry.path}
						onclick={() => toggleFile(entry.path)}
					>
						<span class="pill-name">{basename(entry.path)}</span>
						{#if entry.change.additions !== undefined}
							<span class="pill-count">
								+{entry.change.additions}{#if entry.change.deletions !== undefined} −{entry.change.deletions}{/if}
							</span>
						{/if}
					</button>
				{/each}
			</div>

			<div class="drawer-diffs">
				{#each visibleFiles as entry (entry.path)}
					<div class="drawer-diff-item">
						<DiffCard
							change={entry.change}
							open
							limit={Number.POSITIVE_INFINITY}
							view={diffView}
						/>
					</div>
				{/each}
			</div>
		{/if}
	{/if}
{/snippet}

{#if narrowSheet.current}
	<dialog
		bind:this={sheetDialog}
		class="files-drawer sheet"
		aria-label="Changed files"
		onkeydown={onSheetKeydown}
		onkeyup={onSheetKeyup}
		oncancel={onSheetCancel}
		onpointerdown={onSheetPointerdown}
		oncompositionstart={() => (composing = true)}
		oncompositionend={() => (composing = false)}
	>
		{#if open}
			<div class="sheet-surface">
				{@render drawerBody()}
			</div>
		{/if}
	</dialog>
{:else if open}
	<aside
		bind:this={drawerEl}
		class="files-drawer"
		aria-label="Changed files"
	>
		{@render drawerBody()}
	</aside>
{/if}

<style>
	.files-drawer {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		border-inline-start: var(--border-width) solid var(--line);
		background: var(--surface);
		color: var(--text);
		overflow: hidden;
	}

	dialog.files-drawer.sheet {
		position: fixed;
		inset-block: 0;
		inset-inline-start: auto;
		inset-inline-end: 0;
		margin: 0;
		padding: 0;
		border: 0;
		border-inline-start: var(--border-width) solid var(--strong);
		width: min(36rem, 100vw);
		max-width: 100vw;
		height: 100dvh;
		max-height: 100dvh;
		box-sizing: border-box;
		display: none;
	}

	dialog.files-drawer.sheet[open] {
		display: flex;
		flex-direction: column;
	}

	dialog.files-drawer.sheet::backdrop {
		background: var(--canvas);
		opacity: var(--scrim-opacity);
	}

	@media (prefers-reduced-transparency: reduce) {
		dialog.files-drawer.sheet::backdrop {
			opacity: 1;
		}
	}

	.sheet-surface {
		display: flex;
		flex-direction: column;
		width: 100%;
		height: 100%;
		min-width: 0;
		min-height: 0;
	}

	.drawer-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		border-block-end: var(--border-width) solid var(--line);
		padding: var(--space-3) var(--space-4);
	}

	.drawer-title {
		display: grid;
		gap: 2px;
		min-width: 0;
	}

	.drawer-title h3 {
		margin: 0;
		font-family: var(--face-title);
		font-size: var(--size-heading);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-title);
		text-wrap-style: stable;
	}

	.drawer-summary {
		display: flex;
		align-items: baseline;
		gap: var(--space-2);
		margin: 0;
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.added {
		color: var(--added-text);
		font-weight: var(--weight-strong);
	}

	.removed {
		color: var(--failed-text);
	}

	.drawer-controls {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-2);
		border-block-end: var(--border-width) solid var(--line);
		padding: var(--space-2) var(--space-4);
	}

	.file-filter {
		flex: 1 1 10rem;
		min-width: 0;
		min-height: var(--control-height);
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-control);
		background: var(--canvas);
		color: var(--text);
		padding: 0 var(--space-3);
		font-size: max(1rem, var(--size-body));
	}

	.diff-mode {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
		flex: none;
	}

	.file-strip {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
		border-block-end: var(--border-width) solid var(--line);
		padding: var(--space-2) var(--space-4);
	}

	.pill-name {
		max-width: 12rem;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.pill-count {
		margin-inline-start: var(--space-2);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.drawer-diffs {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
		padding: var(--space-3) var(--space-4) var(--space-6);
	}

	.drawer-diff-item {
		min-width: 0;
	}

	.drawer-diff-item + .drawer-diff-item {
		margin-block-start: var(--space-4);
		padding-block-start: var(--space-3);
		border-block-start: var(--border-width) solid var(--line);
	}

	.empty {
		margin: 0;
		padding: var(--space-5) var(--space-4);
		color: var(--dim);
		font-size: var(--size-small);
	}
</style>
