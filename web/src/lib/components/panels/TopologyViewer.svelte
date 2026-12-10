<script lang="ts">
import { MediaQuery } from "svelte/reactivity";
import Panel from "#lib/components/panels/Panel.svelte";
import {
	DIAGRAM_ZOOM_STEP,
	type DiagramPoint,
	type DiagramTransform,
	formatDiagramTransform,
	IDENTITY_DIAGRAM_TRANSFORM,
	panDiagram,
	renderDiagram,
	zoomDiagramAt,
} from "#lib/diagrams.ts";
import type { Session } from "#lib/session.svelte.ts";
import type { TopologyReadResult } from "#lib/types.ts";

interface Props {
	readonly session: Session;
	readonly open: boolean;
}

let { session, open }: Props = $props();
const narrowViewport = new MediaQuery("(max-width: 639px)");
let data = $state<TopologyReadResult | null>(null);
let svg = $state("");
let d2Failed = $state(false);
let preferTree = $state(false);
let loading = $state(false);
let error = $state("");
let transform = $state<DiagramTransform>(IDENTITY_DIAGRAM_TRANSFORM);
let stageEl = $state<HTMLDivElement>();
let dragPointerId = $state<number | null>(null);
let lastPoint: DiagramPoint = { x: 0, y: 0 };

const showGraph = $derived(
	!narrowViewport.current && !preferTree && !d2Failed && svg !== "",
);
const zoomPercent = $derived(Math.round(transform.scale * 100));

function message(failure: unknown): string {
	return failure instanceof Error ? failure.message : String(failure);
}

async function loadTopology(): Promise<void> {
	loading = true;
	error = "";
	d2Failed = false;
	svg = "";
	transform = IDENTITY_DIAGRAM_TRANSFORM;
	try {
		const next = await session.readTopology();
		data = next;
		if (next.d2Source.trim() !== "") {
			try {
				svg = await renderDiagram("d2", next.d2Source);
			} catch {
				d2Failed = true;
			}
		}
	} catch (failure) {
		data = null;
		error = message(failure);
	} finally {
		loading = false;
	}
}

$effect(() => {
	if (!open) return;
	let cancelled = false;
	loading = true;
	error = "";
	d2Failed = false;
	svg = "";
	transform = IDENTITY_DIAGRAM_TRANSFORM;
	session
		.readTopology()
		.then(async (next) => {
			if (cancelled) return;
			data = next;
			if (next.d2Source.trim() !== "") {
				try {
					const rendered = await renderDiagram("d2", next.d2Source);
					if (!cancelled) svg = rendered;
				} catch {
					if (!cancelled) d2Failed = true;
				}
			}
		})
		.catch((failure: unknown) => {
			if (!cancelled) {
				data = null;
				error = message(failure);
			}
		})
		.finally(() => {
			if (!cancelled) loading = false;
		});
	return () => {
		cancelled = true;
	};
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

function openNodeThread(nodeId: string): void {
	if (!session.threads.some((entry) => entry.id === nodeId)) return;
	session.closePanel();
	void session.selectThread(nodeId);
}
</script>

<Panel title="Subagent topology" {open} onClose={() => session.closePanel()}>
	{#snippet children()}
		{#if data !== null}
			<div class="topo-head">
				<div class="topo-counts">
					{#if data.recipe}
						<span class="recipe">{data.recipe}</span>
					{/if}
					<span>{data.activeCount} active</span>
					<span>{data.doneCount} done</span>
					<span>{data.failedCount} failed</span>
				</div>
				{#if !narrowViewport.current && svg !== "" && !d2Failed}
					<div class="topo-controls" role="group" aria-label="Topology view">
						<button
							type="button"
							class={!preferTree ? undefined : "quiet"}
							aria-pressed={!preferTree}
							onclick={() => (preferTree = false)}
						>Graph</button>
						<button
							type="button"
							class={preferTree ? undefined : "quiet"}
							aria-pressed={preferTree}
							onclick={() => (preferTree = true)}
						>Lane tree</button>
					</div>
				{/if}
			</div>

			{#if showGraph}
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
				</div>
				<div
					bind:this={stageEl}
					class="topo-stage"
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
			{:else if data.nodes.length === 0}
				<p class="dim">No subagents are running for this thread.</p>
			{:else}
				<ul class="lane-tree" aria-label="Subagent lanes">
					{#each data.nodes as node (node.id)}
						{@const hasThread = session.threads.some((entry) => entry.id === node.id)}
						{@const outgoing = data.edges.filter((edge) => edge.from === node.id)}
						<li class="lane-node" data-state={node.state}>
							<div class="lane-row">
								<span class="lane-title">{node.label}</span>
								<span class="lane-state">{node.state}</span>
								{#if hasThread}
									<button
										type="button"
										class="quiet lane-open"
										onclick={() => openNodeThread(node.id)}
									>Open</button>
								{/if}
							</div>
							<div class="lane-meta">
								{#if node.role}<span>Role: {node.role}</span>{/if}
								{#if node.model}<span>Model: <code>{node.model}</code></span>{/if}
								{#if node.durationMs}<span>{Math.round(node.durationMs / 1000)}s</span>{/if}
							</div>
							{#if node.summary}
								<p class="lane-summary">{node.summary}</p>
							{/if}
							{#if node.needs && node.needs.length > 0}
								<p class="lane-detail">Needs: {node.needs.join(", ")}</p>
							{/if}
							{#if node.writes && node.writes.length > 0}
								<p class="lane-detail">Writes: {node.writes.join(", ")}</p>
							{/if}
							{#if outgoing.length > 0}
								<p class="lane-detail">
									Edges: {outgoing.map((edge) => `${edge.kind} -> ${edge.to}`).join(", ")}
								</p>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		{:else if loading}
			<p class="dim">Loading topology…</p>
		{/if}
		<p class="error" role="alert">{error}</p>
	{/snippet}
	{#snippet footer()}
		<button
			type="button"
			class="quiet"
			aria-disabled={loading ? "true" : undefined}
			onclick={() => void loadTopology()}
		>
			{loading ? "Refreshing…" : "Refresh"}
		</button>
		<button type="button" class="point" onclick={() => session.closePanel()}>
			Done
		</button>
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

	.topo-controls,
	.graph-toolbar {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
	}

	.graph-toolbar {
		margin-block-end: var(--space-2);
	}

	.zoom-readout {
		font-size: var(--size-caption);
		font-variant-numeric: tabular-nums;
		color: var(--dim);
		min-width: 3rem;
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

	.lane-tree {
		list-style: none;
		margin: 0;
		padding: 0;
		display: grid;
		gap: var(--space-2);
	}

	.lane-node {
		padding: var(--space-3);
		border: var(--border-width) solid var(--line);
		border-inline-start-width: 3px;
		border-radius: var(--radius-tag);
		background: var(--canvas);
		display: grid;
		gap: var(--space-1);
	}

	.lane-node[data-state="working"],
	.lane-node[data-state="running"],
	.lane-node[data-state="active"] {
		border-inline-start-color: var(--accent-text);
	}

	.lane-node[data-state="waiting"] {
		border-inline-start-color: var(--warning-text);
	}

	.lane-node[data-state="failed"] {
		border-inline-start-color: var(--failed-text);
	}

	.lane-node[data-state="done"],
	.lane-node[data-state="completed"] {
		border-inline-start-color: var(--added-text);
	}

	.lane-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.lane-title {
		font-weight: var(--weight-strong);
		overflow-wrap: anywhere;
	}

	.lane-state {
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.lane-meta {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1) var(--space-3);
		font-size: var(--size-caption);
		color: var(--dim);
	}

	.lane-summary,
	.lane-detail {
		margin: 0;
		font-size: var(--size-caption);
		color: var(--dim);
		overflow-wrap: anywhere;
	}

	.lane-summary {
		color: var(--text);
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
</style>
