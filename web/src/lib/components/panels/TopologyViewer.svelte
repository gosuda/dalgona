<script lang="ts">
import { MediaQuery } from "svelte/reactivity";
import Panel from "#lib/components/panels/Panel.svelte";
import {
	activeConcreteTheme,
	DIAGRAM_ZOOM_STEP,
	type DiagramPoint,
	type DiagramTransform,
	formatDiagramTransform,
	IDENTITY_DIAGRAM_TRANSFORM,
	panDiagram,
	renderDiagram,
	zoomDiagramAt,
} from "#lib/diagrams.ts";
import { isImeKey } from "#lib/ime.ts";
import { errorMessage } from "#lib/session/connection.svelte.ts";
import type { Session } from "#lib/session.svelte.ts";
import {
	groupTopologyWaves,
	renderUnicodeWaveTree,
} from "#lib/subagent-dock.ts";
import type { ConcreteTheme } from "#lib/theme/palette.ts";
import type { TopologyReadResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

const KEYBOARD_PAN_STEP = 48;

let { session, open }: Props = $props();
const uid = $props.id();
const views = ["cards", "graph"] as const;
const narrowViewport = new MediaQuery("(max-width: 639px)");
let fetchedData = $state<TopologyReadResult | null>(null);
let viewMode = $state<"cards" | "graph">("cards");
let theme = $state<ConcreteTheme>(activeConcreteTheme());
let svg = $state("");
let d2Loading = $state(false);
let d2Failed = $state(false);
let loading = $state(false);
let error = $state("");
let transform = $state<DiagramTransform>(IDENTITY_DIAGRAM_TRANSFORM);
let stageEl = $state<HTMLDivElement>();
let dragPointerId = $state<number | null>(null);
let lastPoint: DiagramPoint = { x: 0, y: 0 };

const data = $derived(session.topology ?? fetchedData);
const waves = $derived(
	data === null ? [] : groupTopologyWaves(data.nodes, data.edges),
);
const unicodeTree = $derived(renderUnicodeWaveTree(waves));
const canShowGraph = $derived(
	!narrowViewport.current &&
		data !== null &&
		data.d2Source.trim() !== "" &&
		!d2Failed,
);
const showGraphCanvas = $derived(
	viewMode === "graph" && canShowGraph && svg !== "",
);
const showUnicodeFallback = $derived(
	viewMode === "graph" &&
		waves.length > 0 &&
		(narrowViewport.current ||
			d2Failed ||
			(data?.d2Source.trim() ?? "") === ""),
);
const zoomPercent = $derived(Math.round(transform.scale * 100));

let loadSeq = 0;
let d2Seq = 0;

async function loadTopology(): Promise<void> {
	const seq = ++loadSeq;
	loading = true;
	error = "";
	try {
		const next = await session.readTopology();
		if (seq !== loadSeq) return;
		fetchedData = next;
	} catch (failure) {
		if (seq === loadSeq) {
			fetchedData = null;
			error = errorMessage(failure);
		}
	} finally {
		if (seq === loadSeq) loading = false;
	}
}

$effect(() => {
	if (!open) return;
	viewMode = "cards";
	transform = IDENTITY_DIAGRAM_TRANSFORM;
	svg = "";
	d2Failed = false;
	theme = activeConcreteTheme();
	void loadTopology();
	return () => {
		loadSeq += 1;
		d2Seq += 1;
	};
});

$effect(() => {
	if (!open || typeof document === "undefined") return;
	const syncTheme = (): void => {
		const next = activeConcreteTheme();
		if (next !== theme) theme = next;
	};
	syncTheme();
	const observer = new MutationObserver(syncTheme);
	observer.observe(document.documentElement, {
		attributes: true,
		attributeFilter: ["data-theme"],
	});
	const media = window.matchMedia?.("(prefers-color-scheme: dark)");
	media?.addEventListener?.("change", syncTheme);
	return () => {
		observer.disconnect();
		media?.removeEventListener?.("change", syncTheme);
	};
});

$effect(() => {
	const active = open && viewMode === "graph" && !narrowViewport.current;
	const source = data?.d2Source ?? "";
	const currentTheme = theme;
	if (!active || source.trim() === "") {
		d2Loading = false;
		if (!active) {
			svg = "";
		}
		return;
	}
	const seq = ++d2Seq;
	d2Loading = true;
	d2Failed = false;
	void renderDiagram("d2", source, currentTheme)
		.then((rendered) => {
			if (seq !== d2Seq) return;
			svg = rendered;
			d2Failed = rendered === "";
		})
		.catch(() => {
			if (seq !== d2Seq) return;
			svg = "";
			d2Failed = true;
		})
		.finally(() => {
			if (seq === d2Seq) d2Loading = false;
		});
});

function stageCenter(): DiagramPoint {
	const rect = stageEl?.getBoundingClientRect();
	if (!rect) return { x: 0, y: 0 };
	return { x: rect.width / 2, y: rect.height / 2 };
}

function zoomBy(factor: number): void {
	transform = zoomDiagramAt(transform, transform.scale * factor, stageCenter());
}

function resetView(): void {
	transform = IDENTITY_DIAGRAM_TRANSFORM;
}

function onPointerDown(event: PointerEvent): void {
	if (event.pointerType === "mouse" && event.button !== 0) return;
	dragPointerId = event.pointerId;
	lastPoint = { x: event.clientX, y: event.clientY };
	stageEl?.setPointerCapture?.(event.pointerId);
}

function onPointerMove(event: PointerEvent): void {
	if (event.pointerId !== dragPointerId) return;
	const dx = event.clientX - lastPoint.x;
	const dy = event.clientY - lastPoint.y;
	lastPoint = { x: event.clientX, y: event.clientY };
	transform = panDiagram(transform, dx, dy);
}

function onPointerEnd(event: PointerEvent): void {
	if (event.pointerId !== dragPointerId) return;
	dragPointerId = null;
	if (stageEl?.hasPointerCapture?.(event.pointerId)) {
		stageEl.releasePointerCapture(event.pointerId);
	}
}

function onWheel(event: WheelEvent): void {
	event.preventDefault();
	const rect = stageEl?.getBoundingClientRect();
	const anchor: DiagramPoint = rect
		? { x: event.clientX - rect.left, y: event.clientY - rect.top }
		: { x: 0, y: 0 };
	const factor = event.deltaY < 0 ? DIAGRAM_ZOOM_STEP : 1 / DIAGRAM_ZOOM_STEP;
	transform = zoomDiagramAt(transform, transform.scale * factor, anchor);
}

function onTabKeydown(event: KeyboardEvent): void {
	if (event.defaultPrevented || isImeKey(event)) return;
	if (event.ctrlKey || event.metaKey || event.altKey) return;
	switch (event.key) {
		case "Home":
			viewMode = "cards";
			break;
		case "End":
			viewMode = "graph";
			break;
		case "ArrowLeft":
		case "ArrowRight":
			viewMode = viewMode === "cards" ? "graph" : "cards";
			break;
		default:
			return;
	}
	event.preventDefault();
	document.getElementById(`${uid}-${viewMode}-tab`)?.focus();
}

function onGraphKeydown(event: KeyboardEvent): void {
	if (!showGraphCanvas) return;
	if (event.defaultPrevented || isImeKey(event)) return;
	if (event.ctrlKey || event.metaKey || event.altKey) return;
	switch (event.key) {
		case "+":
		case "=":
			event.preventDefault();
			zoomBy(DIAGRAM_ZOOM_STEP);
			return;
		case "-":
		case "_":
			event.preventDefault();
			zoomBy(1 / DIAGRAM_ZOOM_STEP);
			return;
		case "0":
			event.preventDefault();
			resetView();
			return;
		case "ArrowLeft":
			event.preventDefault();
			transform = panDiagram(transform, KEYBOARD_PAN_STEP, 0);
			return;
		case "ArrowRight":
			event.preventDefault();
			transform = panDiagram(transform, -KEYBOARD_PAN_STEP, 0);
			return;
		case "ArrowUp":
			event.preventDefault();
			transform = panDiagram(transform, 0, KEYBOARD_PAN_STEP);
			return;
		case "ArrowDown":
			event.preventDefault();
			transform = panDiagram(transform, 0, -KEYBOARD_PAN_STEP);
			return;
		default:
			return;
	}
}

function openNodeThread(nodeId: string): void {
	if (!session.threads.some((entry) => entry.id === nodeId)) return;
	session.closePanel();
	void session.selectThread(nodeId);
}
</script>

<Panel title="Subagent topology" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if open}
			{#if data !== null}
				<div class="topo-head">
					<div class="topo-counts">
						{#if data.recipe}
							<span class="recipe">{data.recipe}</span>
						{/if}
						<span>{data.activeCount} active</span>
						<span>{data.doneCount} done</span>
						<span class:count-failed={data.failedCount > 0}>{data.failedCount} failed</span>
					</div>
					{#if waves.length > 0}
						<div class="topo-controls" role="tablist" aria-label="Topology view">
							{#each views as view (view)}
								<button
									type="button"
									role="tab"
									id="{uid}-{view}-tab"
									aria-controls="{uid}-{view}-panel"
									class={viewMode === view ? undefined : "quiet"}
									aria-selected={viewMode === view}
									tabindex={viewMode === view ? 0 : -1}
									onkeydown={onTabKeydown}
									onclick={() => (viewMode = view)}
								>{view === "cards" ? "Cards" : "Graph"}</button>
							{/each}
						</div>
					{/if}
				</div>

				{#if waves.length === 0}
					<p class="dim">No subagents running. Ask the agent to delegate a task.</p>
				{:else}
					<div
						role="tabpanel"
						id="{uid}-cards-panel"
						aria-labelledby="{uid}-cards-tab"
						tabindex={viewMode === "cards" ? 0 : -1}
						hidden={viewMode !== "cards"}
					>
						{#if viewMode === "cards"}
					<ol class="wave-groups" aria-label="Subagent lanes">
						{#each waves as group (group.wave)}
							<li class="wave-group">
								<h3 class="wave-heading">Wave {group.wave}</h3>
								<div class="wave-grid">
									{#each group.nodes as entry (entry.node.id)}
										{@const hasThread = session.threads.some((thread) => thread.id === entry.node.id)}
										{@const scopeParts = [
											entry.node.writes && entry.node.writes.length > 0
												? `Writes: ${entry.node.writes.join(", ")}`
												: "",
											entry.node.needs && entry.node.needs.length > 0
												? `Needs: ${entry.node.needs.join(", ")}`
												: "",
										].filter((part) => part !== "")}
										{@const summaryText =
											entry.node.summary ||
											(entry.outgoing.length > 0
												? entry.outgoing
														.map((edge) => `${edge.kind} -> ${edge.to}`)
														.join(", ")
												: "")}
										<article class="ledger-card" data-tone={entry.canonical.tone}>
											<div class="card-line card-head">
												<span class="card-title">{entry.node.label || entry.node.id}</span>
												<span class="card-status">
													<span
														class="card-state"
														class:state-failed={entry.canonical.tone === "failed"}
													>{entry.canonical.word}</span>
													{#if entry.formattedDuration !== null}
														<span class="card-duration">{entry.formattedDuration}</span>
													{/if}
												</span>
												{#if hasThread}
													<button
														type="button"
														class="quiet card-open"
														onclick={() => openNodeThread(entry.node.id)}
													>Open</button>
												{/if}
											</div>
											{#if entry.node.role || entry.node.model}
												<div class="card-line card-meta">
													{#if entry.node.role}<span>{entry.node.role}</span>{/if}
													{#if entry.node.role && entry.node.model}<span aria-hidden="true">·</span>{/if}
													{#if entry.node.model}<code>{entry.node.model}</code>{/if}
												</div>
											{/if}
											{#if scopeParts.length > 0}
												<p class="card-line card-scope" title={scopeParts.join(" · ")}>
													{scopeParts.join(" · ")}
												</p>
											{/if}
											{#if summaryText !== ""}
												<p class="card-line card-summary" title={summaryText}>
													{summaryText}
												</p>
											{/if}
										</article>
									{/each}
								</div>
							</li>
						{/each}
					</ol>
						{/if}
					</div>
					<div
						role="tabpanel"
						id="{uid}-graph-panel"
						aria-labelledby="{uid}-graph-tab"
						tabindex={viewMode === "graph" ? 0 : -1}
						hidden={viewMode !== "graph"}
						onkeydown={onGraphKeydown}
					>
						{#if showGraphCanvas}
					<div class="graph-toolbar">
						<button
							type="button"
							class="quiet"
							aria-label="Zoom out"
							onclick={() => zoomBy(1 / DIAGRAM_ZOOM_STEP)}
						>−</button>
						<span class="zoom-readout">{zoomPercent}%</span>
						<button
							type="button"
							class="quiet"
							aria-label="Zoom in"
							onclick={() => zoomBy(DIAGRAM_ZOOM_STEP)}
						>+</button>
						<button type="button" class="quiet" onclick={resetView}>Reset</button>
						<span class="graph-hint">Arrow keys pan · +/- zoom · 0 reset</span>
					</div>
					<div
						bind:this={stageEl}
						class="topo-stage"
						tabindex="-1"
						role="application"
						aria-label="Subagent graph canvas"
						onpointerdown={onPointerDown}
						onpointermove={onPointerMove}
						onpointerup={onPointerEnd}
						onpointercancel={onPointerEnd}
						onwheel={onWheel}
					>
						<div
							class="topo-canvas"
							style:transform={formatDiagramTransform(transform)}
						>
							{@html svg}
						</div>
					</div>
				{:else if d2Loading}
					<p class="dim">Rendering graph…</p>
				{:else if showUnicodeFallback}
					<div class="unicode-fallback">
						{#if narrowViewport.current}
							<p class="dim">Graph view requires at least 640px width. Showing wave lane tree.</p>
						{/if}
						<pre class="unicode-tree" aria-label="Wave-grouped lane tree">{unicodeTree}</pre>
					</div>
						{/if}
					</div>
				{/if}
			{:else if loading}
				<p class="dim">Loading topology…</p>
			{/if}
		{/if}
		<p class="error" role="alert">{open ? error : ""}</p>
	{/snippet}
	{#snippet footer()}
		{#if open}
			<button
				type="button"
				class="quiet"
				aria-disabled={loading ? "true" : undefined}
				onclick={() => { if (!loading) void loadTopology(); }}
			>
				{loading ? "Refreshing…" : "Refresh"}
			</button>
			<button type="button" class="point" onclick={() => session.closePanel()}>
				Close
			</button>
		{/if}
	{/snippet}
</Panel>

<style>
	.topo-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-block-end: var(--space-3);
	}

	.topo-counts {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2) var(--space-3);
		font-size: var(--size-caption);
		color: var(--dim);
		font-variant-numeric: tabular-nums;
	}

	.recipe {
		color: var(--text);
		font-weight: var(--weight-strong);
	}

	.count-failed {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.topo-controls,
	.graph-toolbar {
		display: inline-flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
	}

	.graph-toolbar {
		margin-block-end: var(--space-2);
	}

	.graph-hint {
		margin-inline-start: var(--space-2);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.zoom-readout {
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		color: var(--dim);
		min-width: var(--elapsed-width);
		text-align: center;
	}

	.topo-stage {
		position: relative;
		height: min(26rem, 52dvh);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		overflow: hidden;
		touch-action: none;
		cursor: grab;
	}

	.topo-stage:active {
		cursor: grabbing;
	}

	.topo-canvas {
		width: 100%;
		height: 100%;
		display: grid;
		place-items: center;
		transform-origin: 0 0;
	}

	.topo-canvas :global(svg) {
		max-width: 100%;
		max-height: 100%;
	}

	.wave-groups {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-4);
	}

	.wave-group {
		display: grid;
		gap: var(--space-2);
	}

	.wave-heading {
		margin: 0;
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-caption);
		color: var(--dim);
	}

	.wave-grid {
		display: grid;
		gap: var(--space-2);
		grid-template-columns: repeat(auto-fill, minmax(18rem, 1fr));
	}

	.ledger-card {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.card-line {
		margin: 0;
		min-width: 0;
		font-size: var(--size-caption);
		line-height: var(--leading-code);
	}

	.card-head {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.card-title {
		flex: 1 1 auto;
		min-width: 0;
		font-size: var(--size-small);
		font-weight: var(--weight-title);
		color: var(--text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.card-status {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		flex: none;
		font-variant-numeric: tabular-nums;
	}

	.card-state {
		color: var(--dim);
		font-size: var(--size-caption);
		font-weight: var(--weight-title);
	}

	.card-state.state-failed {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.card-duration {
		color: var(--dim);
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
	}

	.card-open {
		flex: none;
	}

	.card-meta {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		color: var(--dim);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.card-scope {
		color: var(--dim);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.card-summary {
		color: var(--text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.unicode-fallback {
		display: grid;
		gap: var(--space-2);
	}

	.unicode-tree {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-radius: var(--radius-tag);
		background: var(--canvas);
		color: var(--text);
		font-size: var(--size-caption);
		line-height: var(--leading-code);
	}

	.dim {
		color: var(--dim);
		margin: 0;
	}

	.error {
		color: var(--failed-text);
		font-weight: var(--weight-strong);
	}

	.error:empty {
		position: absolute;
	}

	@media (max-width: 639px) {
		.wave-grid {
			grid-template-columns: minmax(0, 1fr);
		}
	}
</style>
