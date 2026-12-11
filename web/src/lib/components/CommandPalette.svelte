<script lang="ts">
import { messageOrTranscript } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";
import { oneLine } from "#lib/oneLine.ts";
import {
	buildPaletteGroups,
	highlightSegments,
	type PaletteAction,
	type PaletteEntry,
} from "#lib/palette.ts";
import { clusterDeletion } from "#lib/text/editing.ts";
import type { ThreadSummary } from "#lib/types.ts";

interface Props {
	readonly open: boolean;
	readonly connected: boolean;
	readonly activeThreadId: string | null;
	readonly running: boolean;
	readonly threads: readonly ThreadSummary[];
	readonly waitingThreadIds: ReadonlySet<string>;
	readonly completedThreadIds: ReadonlySet<string>;
	readonly onClose: () => void;
	readonly onAction: (action: PaletteAction) => void;
	readonly onSelectThread: (threadId: string) => void;
}

let {
	open,
	connected,
	activeThreadId,
	running,
	threads,
	waitingThreadIds,
	completedThreadIds,
	onClose,
	onAction,
	onSelectThread,
}: Props = $props();

const uid = $props.id();
const listId = `${uid}-list`;
let dialog = $state<HTMLDialogElement>();
let searchInput = $state<HTMLInputElement>();
let query = $state("");
let pasteError = $state("");
let activeIndex = $state(0);
let composing = $state(false);
let heldEscape = false;
let opener: HTMLElement | null = null;
let skipRestoreFocus = false;

const groups = $derived(
	open
		? buildPaletteGroups(query, {
				connected,
				activeThreadId,
				running,
				threads,
				waitingThreadIds,
				completedThreadIds,
			})
		: [],
);

const flatEntries = $derived(groups.flatMap((group) => group.entries));
const flatIndexByEntry = $derived(
	new Map(flatEntries.map((entry, index) => [entry, index])),
);
const clampedIndex = $derived(
	flatEntries.length === 0 ? 0 : Math.min(activeIndex, flatEntries.length - 1),
);
const activeOptionId = $derived(
	flatEntries.length === 0 ? undefined : `${listId}-${clampedIndex}`,
);

$effect(() => {
	void query;
	activeIndex = 0;
});

$effect(() => {
	const node = dialog;
	if (node === undefined) return;
	if (open && !node.open) {
		opener =
			document.activeElement instanceof HTMLElement
				? document.activeElement
				: null;
		skipRestoreFocus = false;
		query = "";
		pasteError = "";
		activeIndex = 0;
		node.showModal();
		searchInput?.focus();
	} else if (!open && node.open) {
		node.close();
		if (!skipRestoreFocus) {
			if (
				opener !== null &&
				opener !== document.body &&
				opener.isConnected &&
				!opener.matches(":disabled")
			) {
				opener.focus();
			} else {
				const fallback = messageOrTranscript();
				fallback?.focus({ preventScroll: fallback.id === "transcript" });
			}
		}
		opener = null;
		skipRestoreFocus = false;
	}
});

function move(step: number): void {
	const count = flatEntries.length;
	if (count === 0) return;
	activeIndex = (clampedIndex + step + count) % count;
	const option = dialog?.querySelector<HTMLElement>(
		`#${CSS.escape(`${listId}-${activeIndex}`)}`,
	);
	option?.scrollIntoView?.({ block: "nearest" });
}

function activate(entry: PaletteEntry | undefined): void {
	if (entry === undefined) return;
	if (entry.kind === "command") {
		if (entry.precondition !== null) return;
		skipRestoreFocus =
			entry.action.kind === "panel" ||
			entry.action.kind === "searchTranscript" ||
			entry.action.kind === "toggleFilesDrawer";
		onClose();
		onAction(entry.action);
		return;
	}
	onClose();
	onSelectThread(entry.threadId);
}

function onInputKeydown(event: KeyboardEvent): void {
	if (composing || isImeKey(event)) return;
	if (event.key === "ArrowDown" || event.key === "ArrowUp") {
		event.preventDefault();
		move(event.key === "ArrowDown" ? 1 : -1);
		return;
	}
	if (event.key === "Enter" && !event.shiftKey && !event.altKey) {
		event.preventDefault();
		activate(flatEntries[clampedIndex]);
	}
}

function onDialogKeydown(event: KeyboardEvent): void {
	if (event.key !== "Escape") return;
	event.preventDefault();
	if (isImeKey(event)) heldEscape = true;
	if (composing || isImeKey(event)) return;
	onClose();
}

function onDialogKeyup(event: KeyboardEvent): void {
	if (event.key === "Escape") heldEscape = false;
}

function onCancel(event: Event): void {
	event.preventDefault();
	if (composing || heldEscape) return;
	onClose();
}

function onBackdropPointerdown(event: PointerEvent): void {
	if (event.target === dialog) {
		onClose();
	}
}
</script>

<dialog
	bind:this={dialog}
	class="panel palette-dialog instant"
	aria-label="Command palette"
	onkeydown={onDialogKeydown}
	onkeyup={onDialogKeyup}
	oncancel={onCancel}
	onpointerdown={onBackdropPointerdown}
	oncompositionstart={() => (composing = true)}
	oncompositionend={() => (composing = false)}
>
	<div class="palette-search">
		<input
			bind:this={searchInput}
			type="search"
			class="palette-input"
			bind:value={query}
			placeholder="Type a command or switch thread…"
			aria-label="Command palette"
			role="combobox"
			aria-expanded="true"
			aria-controls={listId}
			aria-activedescendant={activeOptionId}
			aria-invalid={pasteError === "" ? undefined : "true"}
			onkeydown={onInputKeydown}
			oninput={() => (pasteError = "")}
			{@attach oneLine((message) => (pasteError = message))}
			{@attach clusterDeletion}
		/>
		<button type="button" class="quiet" onclick={onClose}>Close</button>
	</div>

	{#if pasteError !== ""}
		<p class="palette-error">{pasteError}</p>
	{/if}

	<div
		id={listId}
		class="palette-results"
		role="listbox"
		aria-label="Command palette results"
	>
		{#if groups.length === 0}
			<p class="palette-empty">No matching commands or threads.</p>
		{:else}
			{#each groups as group (group.id)}
				<div class="palette-group" role="group" aria-labelledby="{uid}-{group.id}">
					<p id="{uid}-{group.id}" class="palette-group-title">{group.label}</p>
					{#each group.entries as entry (entry.id)}
						{@const flatIndex = flatIndexByEntry.get(entry) ?? -1}
						{@const selected = flatIndex === clampedIndex}
						{@const blocked = entry.kind === "command" && entry.precondition !== null}
						<div
							id="{listId}-{flatIndex}"
							role="option"
							tabindex={-1}
							class="palette-option"
							class:active={selected}
							class:blocked
							aria-selected={selected ? "true" : "false"}
							aria-disabled={blocked ? "true" : undefined}
							onpointerenter={() => (activeIndex = flatIndex)}
							onpointerdown={(event) => {
								event.preventDefault();
								activate(entry);
							}}
						>
							<div class="option-main">
								<span class="option-title">
									{#each highlightSegments(entry.title, entry.indices) as segment, segmentIndex (`${entry.id}-${segmentIndex}`)}
										{#if segment.matched}
											<mark class="palette-match">{segment.text}</mark>
										{:else}
											{segment.text}
										{/if}
									{/each}
								</span>
								<span class="option-sub">
									{#if entry.kind === "command"}
										{entry.summary}
									{:else}
										{entry.project}
									{/if}
								</span>
							</div>
							<div class="option-meta">
								{#if entry.kind === "command"}
									{#if entry.precondition !== null}
										<span class="precondition">{entry.precondition}</span>
									{/if}
									{#if entry.shortcut !== null}
										<kbd class="keycap">{entry.shortcut}</kbd>
									{/if}
								{:else}
									{#if entry.open}
										<span class="open-badge">Open</span>
									{/if}
									<span class="thread-state" class:waiting={entry.waiting}>
										{entry.stateWord}
									</span>
								{/if}
							</div>
						</div>
					{/each}
				</div>
			{/each}
		{/if}
	</div>
</dialog>

<style>
	.palette-dialog {
		box-sizing: border-box;
		width: min(40rem, calc(100vw - var(--space-8)));
		max-width: 100%;
		max-height: min(36rem, calc(100dvh - var(--space-8)));
		margin-block-start: min(12dvh, 5rem);
		padding: 0;
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-card);
		background: var(--surface);
		color: var(--text);
		overflow: hidden;
	}

	.palette-dialog[open] {
		display: flex;
		flex-direction: column;
	}

	.palette-search {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-4);
		border-block-end: var(--border-width) solid var(--line);
	}

	.palette-input {
		flex: 1 1 0;
		min-width: 0;
		min-height: var(--control-height);
		border: 0;
		background: transparent;
		color: var(--text);
		padding: var(--space-1) 0;
	}

	.palette-error {
		margin: 0;
		padding: var(--space-2) var(--space-4) 0;
		color: var(--failed-text);
		font-size: var(--size-caption);
	}

	.palette-results {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		overscroll-behavior: contain;
		padding: var(--space-2);
	}

	.palette-group + .palette-group {
		margin-block-start: var(--space-2);
		padding-block-start: var(--space-2);
		border-block-start: var(--border-width) solid var(--line);
	}

	.palette-group-title {
		margin: 0 0 var(--space-1);
		padding: var(--space-1) var(--space-3);
		color: var(--dim);
		font-family: var(--face-title);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		text-transform: uppercase;
	}

	.palette-option {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-height: var(--control-height);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-tag);
		cursor: pointer;
	}

	.palette-option.active {
		background: var(--tone);
		box-shadow: inset var(--selection-bar-width) 0 0 var(--text);
	}

	.palette-option.blocked {
		cursor: not-allowed;
	}

	.palette-option.blocked .option-title,
	.palette-option.blocked .option-sub {
		color: var(--dim);
	}

	.option-main {
		display: grid;
		min-width: 0;
		gap: 2px;
	}

	.option-title {
		font-family: var(--face-title);
		font-size: var(--size-small);
		font-weight: var(--weight-title);
		overflow-wrap: anywhere;
	}

	.option-sub {
		color: var(--dim);
		font-size: var(--size-caption);
		overflow-wrap: anywhere;
	}

	.palette-match {
		background: transparent;
		color: var(--accent-text);
		font-weight: var(--weight-strong);
		text-decoration: underline;
		text-underline-offset: 2px;
	}

	.option-meta {
		display: flex;
		align-items: center;
		flex: none;
		gap: var(--space-2);
	}

	.precondition {
		color: var(--warning-text);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		white-space: nowrap;
	}

	.open-badge {
		padding: 2px var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-edit);
		color: var(--text);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
	}

	.thread-state {
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		white-space: nowrap;
	}

	.thread-state.waiting {
		color: var(--accent-text);
	}

	.keycap {
		padding: 2px var(--space-2);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-edit);
		background: var(--canvas);
		color: var(--dim);
		font-family: var(--face-mono);
		font-size: var(--size-caption);
		white-space: nowrap;
	}

	.palette-empty {
		margin: 0;
		padding: var(--space-6) var(--space-4);
		color: var(--dim);
		font-size: var(--size-small);
		text-align: center;
	}

	@media (pointer: coarse) {
		.palette-input,
		.palette-option {
			min-height: var(--control-height-coarse);
			min-width: var(--control-height-coarse);
		}
	}
</style>
