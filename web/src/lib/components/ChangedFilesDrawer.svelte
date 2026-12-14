<script lang="ts">
import { tick } from "svelte";
import { MediaQuery } from "svelte/reactivity";
import DiffCard from "#lib/components/DiffCard.svelte";
import {
	appendVelocitySample,
	clampWithRubberband,
	decideSheetDismiss,
	prefersReducedMotion,
	releaseVelocity,
	sheetOpacity,
	stepSpring,
	type VelocitySample,
} from "#lib/fluid.ts";
import { isImeKey } from "#lib/ime.ts";
import { countLabel } from "#lib/labels.ts";
import { approvalText } from "#lib/text/display.ts";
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
	readonly onInspectFlow?: (symbol?: string, path?: string) => void;
}

let { open, threadId = null, files, onClose, onInspectFlow }: Props = $props();

const narrowSheet = new MediaQuery("(max-width: 70rem)");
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

let sheetOffsetX = 0;
let sheetWidth = 360;
let sheetRestLeft = 0;
let grabOffsetX = 0;
let dragStartX = 0;
let dragStartY = 0;
let dragPointerId: number | null = null;
let dragging = false;
let dragRafId = 0;
let springRafId = 0;
let springLastMs = 0;
let springVx = 0;
let springTarget = 0;
let springDismiss = false;
let velocitySamples: VelocitySample[] = [];

const filtered = $derived(filterChangedFiles(files, query));
const totals = $derived(changedFilesTotals(filtered));
const visibleFiles = $derived(
	selectedPath !== null && filtered.some((entry) => entry.path === selectedPath)
		? filtered.filter((entry) => entry.path === selectedPath)
		: filtered,
);

function flushSheetStyle(): void {
	dragRafId = 0;
	if (!sheetDialog) return;
	const rounded = Math.round(sheetOffsetX * 100) / 100;
	sheetDialog.style.transition = "none";
	sheetDialog.style.transform = `translate3d(${rounded}px, 0px, 0)`;
	sheetDialog.style.opacity = String(sheetOpacity(sheetOffsetX, sheetWidth));
}

function scheduleSheetStyle(): void {
	if (dragRafId !== 0) return;
	dragRafId = requestAnimationFrame(flushSheetStyle);
}

function cancelSheetSpring(): void {
	if (springRafId !== 0) {
		cancelAnimationFrame(springRafId);
		springRafId = 0;
	}
	springVx = 0;
	springDismiss = false;
}

function resetSheetMotion(): void {
	cancelSheetSpring();
	if (dragRafId !== 0) {
		cancelAnimationFrame(dragRafId);
		dragRafId = 0;
	}
	dragPointerId = null;
	dragging = false;
	sheetOffsetX = 0;
	velocitySamples = [];
	if (sheetDialog) {
		sheetDialog.style.transform = "";
		sheetDialog.style.opacity = "";
		sheetDialog.style.transition = "";
	}
}

function stepSheetSpring(nowMs: number): void {
	springRafId = 0;
	const dtSec = springLastMs === 0 ? 1 / 60 : (nowMs - springLastMs) / 1000;
	springLastMs = nowMs;
	const next = stepSpring(sheetOffsetX, springVx, springTarget, dtSec, 0.3);
	sheetOffsetX = next.position;
	springVx = next.velocity;
	flushSheetStyle();
	if (!next.settled && !prefersReducedMotion()) {
		springRafId = requestAnimationFrame(stepSheetSpring);
		return;
	}
	const shouldClose = springDismiss;
	resetSheetMotion();
	if (shouldClose) {
		onClose();
	}
}

function isInteractiveTarget(target: EventTarget | null): boolean {
	return (
		target instanceof Element &&
		target.closest("button, input, textarea, select, a, summary") !== null
	);
}

function onSurfacePointerdown(event: PointerEvent): void {
	if (!sheetDialog) return;
	if (event.pointerType === "mouse" && event.button !== 0) return;
	if (isInteractiveTarget(event.target)) return;
	const interrupted = springRafId !== 0;
	cancelSheetSpring();
	const rect = sheetDialog.getBoundingClientRect();
	sheetWidth = rect.width > 0 ? rect.width : 360;
	grabOffsetX = event.clientX - rect.left;
	sheetRestLeft = rect.left - sheetOffsetX;
	dragPointerId = event.pointerId;
	dragStartX = event.clientX;
	dragStartY = event.clientY;
	const insideScrollBody =
		event.target instanceof Element &&
		event.target.closest(".drawer-diffs") !== null;
	dragging = interrupted || !insideScrollBody;
	if (dragging) {
		sheetDialog.setPointerCapture?.(event.pointerId);
	}
	const now = event.timeStamp > 0 ? event.timeStamp : performance.now();
	velocitySamples = [{ x: sheetOffsetX, y: 0, timeMs: now }];
}

function onSurfacePointermove(event: PointerEvent): void {
	if (event.pointerId !== dragPointerId || !sheetDialog) {
		return;
	}
	if (!dragging) {
		const dx = event.clientX - dragStartX;
		const dy = event.clientY - dragStartY;
		if (Math.abs(dy) >= 8 && Math.abs(dy) >= Math.abs(dx)) {
			dragPointerId = null;
			return;
		}
		if (Math.abs(dx) < 8) return;
		const rect = sheetDialog.getBoundingClientRect();
		sheetWidth = rect.width > 0 ? rect.width : 360;
		grabOffsetX = event.clientX - rect.left;
		sheetRestLeft = rect.left - sheetOffsetX;
		dragging = true;
		sheetDialog.setPointerCapture?.(event.pointerId);
	}
	const rawOffset = event.clientX - grabOffsetX - sheetRestLeft;
	sheetOffsetX = clampWithRubberband(rawOffset, 0, sheetWidth, sheetWidth);
	const now = event.timeStamp > 0 ? event.timeStamp : performance.now();
	velocitySamples = appendVelocitySample(velocitySamples, sheetOffsetX, 0, now);
	scheduleSheetStyle();
}

function onSurfacePointerend(event: PointerEvent): void {
	if (event.pointerId !== dragPointerId) return;
	dragPointerId = null;
	if (sheetDialog?.hasPointerCapture?.(event.pointerId)) {
		sheetDialog.releasePointerCapture(event.pointerId);
	}
	if (!dragging) return;
	dragging = false;
	const velocity =
		event.type === "pointercancel"
			? { vx: 0, vy: 0 }
			: releaseVelocity(velocitySamples);
	velocitySamples = [];
	const shouldDismiss =
		event.type !== "pointercancel" &&
		decideSheetDismiss(sheetOffsetX, velocity.vx, sheetWidth);
	if (prefersReducedMotion()) {
		resetSheetMotion();
		if (shouldDismiss) {
			onClose();
		}
		return;
	}
	springTarget = shouldDismiss ? sheetWidth : 0;
	springDismiss = shouldDismiss;
	springVx = velocity.vx;
	springLastMs = performance.now();
	springRafId = requestAnimationFrame(stepSheetSpring);
}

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
	if (!node) return;
	const modalOpen = open && narrowSheet.current;
	if (modalOpen && !node.open) {
		composing = false;
		heldEscape = false;
		resetSheetMotion();
		node.showModal();
		void tick().then(() => {
			if (!open || !narrowSheet.current || !node.open) return;
			const target = filterInput ?? closeButton ?? node;
			target.focus();
		});
	} else if (!modalOpen && node.open) {
		composing = false;
		heldEscape = false;
		resetSheetMotion();
		node.close();
	}
});

$effect(() => {
	const node = sheetDialog;
	return () => {
		resetSheetMotion();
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
		return;
	}
	onSurfacePointerdown(event);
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
		<p class="empty">No files changed yet. Ask the agent to edit a file.</p>
	{:else}
		<div class="drawer-controls">
			<input
				bind:this={filterInput}
				type="search"
				class="file-filter"
				aria-label="Filter changed files"
				placeholder="src/main.ts"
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
			<p class="empty">No files match “{query}”. Clear the filter to see all changed files.</p>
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
					{@const label = approvalText(entry.path)}
					<button
						type="button"
						class={selectedPath === entry.path ? undefined : "quiet"}
						aria-pressed={selectedPath === entry.path}
						title={label}
						onclick={() => toggleFile(entry.path)}
					>
						<span class="pill-name">{basename(label)}</span>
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
							{onInspectFlow}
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
		onpointermove={onSurfacePointermove}
		onpointerup={onSurfacePointerend}
		onpointercancel={onSurfacePointerend}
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
		class="files-drawer frosted-chrome"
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
		transform-origin: right center;
	}

	aside.files-drawer {
		background-color: color-mix(
			in srgb,
			var(--surface) calc(var(--chrome-opacity) * 100%),
			transparent
		);
		-webkit-backdrop-filter: blur(var(--chrome-blur));
		backdrop-filter: blur(var(--chrome-blur));
		transition-property: transform, opacity;
		transition-duration: var(--motion-enter);
		transition-timing-function: var(--ease-out-curve);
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
		height: var(--vvh, 100dvh);
		max-height: var(--vvh, 100dvh);
		box-sizing: border-box;
		display: none;
		transform-origin: right center;
	}

	dialog.files-drawer.sheet[open] {
		display: flex;
		flex-direction: column;
		opacity: 1;
		transform: translate3d(0, 0, 0);
		transition-property: transform, opacity;
		transition-duration: var(--motion-enter);
		transition-timing-function: var(--ease-out-curve);
	}

	dialog.files-drawer.sheet::backdrop {
		background: var(--canvas);
		opacity: var(--scrim-opacity);
		transition-property: opacity;
		transition-duration: var(--motion-enter);
		transition-timing-function: var(--ease-out-curve);
	}

	@starting-style {
		aside.files-drawer {
			opacity: 0;
			transform: translate3d(var(--space-6), 0, 0);
		}

		dialog.files-drawer.sheet[open] {
			opacity: 0;
			transform: translate3d(100%, 0, 0);
		}

		dialog.files-drawer.sheet[open]::backdrop {
			opacity: 0;
		}
	}

	@media (prefers-reduced-motion: reduce) {
		aside.files-drawer,
		dialog.files-drawer.sheet[open],
		dialog.files-drawer.sheet::backdrop {
			transition: opacity var(--motion-fade) var(--ease);
			transform: none;
		}
	}

	@media (prefers-reduced-transparency: reduce),
		(prefers-contrast: more),
		(forced-colors: active) {
		aside.files-drawer {
			background-color: var(--surface);
			-webkit-backdrop-filter: none;
			backdrop-filter: none;
		}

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
		touch-action: pan-y;
		padding-block-start: env(safe-area-inset-top, 0px);
		padding-right: env(safe-area-inset-right, 0px);
		padding-block-end: env(safe-area-inset-bottom, 0px);
		padding-left: env(safe-area-inset-left, 0px);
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
		gap: var(--space-1);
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
		letter-spacing: var(--tracking-caption);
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
		letter-spacing: var(--tracking-caption);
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

	@media (pointer: coarse) {
		.file-filter {
			min-height: var(--control-height-coarse);
		}
	}
</style>
