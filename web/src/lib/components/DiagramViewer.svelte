<script lang="ts">
import {
	clampDiagramToBounds,
	computeDiagramPanBounds,
	DIAGRAM_ZOOM_STEP,
	type DiagramBounds,
	type DiagramPoint,
	type DiagramTransform,
	formatDiagramTransform,
	IDENTITY_DIAGRAM_TRANSFORM,
	panDiagram,
	panDiagramWithBounds,
	pinchDiagram,
	projectDiagramTarget,
	zoomDiagramAt,
} from "#lib/diagrams.ts";
import {
	appendVelocitySample,
	prefersReducedMotion,
	releaseVelocity,
	stepSpring,
	type VelocitySample,
} from "#lib/fluid.ts";
import { messageOrTranscript } from "#lib/focus.ts";
import { isImeKey } from "#lib/ime.ts";

interface Props {
	readonly open: boolean;
	readonly svg: string;
	readonly label?: string;
	readonly origin?: string;
	readonly onClose: () => void;
}

let { open, svg, label = "", origin = "center", onClose }: Props = $props();

const titleId = $props.id();
let dialogEl = $state<HTMLDialogElement>();
let stageEl = $state<HTMLDivElement>();
let canvasEl = $state<HTMLDivElement>();
let zoomPercent = $state(100);
let opener: HTMLElement | null = null;
let focusRestored = false;
let composing = false;
let heldEscape = false;

let transform: DiagramTransform = IDENTITY_DIAGRAM_TRANSFORM;
let stageRect = { left: 0, top: 0, width: 0, height: 0 };
let grabOffset: DiagramPoint = { x: 0, y: 0 };
let rafId = 0;
let springRafId = 0;
let springLastMs = 0;
let springVx = 0;
let springVy = 0;
let springTarget: DiagramPoint = { x: 0, y: 0 };
let springDamping = 1;
let velocitySamples: VelocitySample[] = [];
const pointers = new Map<number, DiagramPoint>();

function flushTransform(): void {
	rafId = 0;
	if (canvasEl !== undefined) {
		canvasEl.style.transform = formatDiagramTransform(transform);
	}
	const nextPercent = Math.round(transform.scale * 100);
	if (nextPercent !== zoomPercent) {
		zoomPercent = nextPercent;
	}
}

function scheduleTransform(): void {
	if (rafId !== 0) return;
	rafId = requestAnimationFrame(flushTransform);
}

function cancelSpring(): void {
	if (springRafId !== 0) {
		cancelAnimationFrame(springRafId);
		springRafId = 0;
	}
	springVx = 0;
	springVy = 0;
}

function applyTransformImmediate(next: DiagramTransform): void {
	cancelSpring();
	transform = next;
	if (rafId !== 0) {
		cancelAnimationFrame(rafId);
		rafId = 0;
	}
	flushTransform();
}

function refreshStageRect(): void {
	if (stageEl === undefined) return;
	const rect = stageEl.getBoundingClientRect();
	stageRect = {
		left: rect.left,
		top: rect.top,
		width: rect.width,
		height: rect.height,
	};
}

function measureBounds(): DiagramBounds {
	refreshStageRect();
	const svgNode = canvasEl?.querySelector("svg") ?? canvasEl;
	const rect = svgNode?.getBoundingClientRect();
	const currentScale = transform.scale > 0 ? transform.scale : 1;
	const contentWidth = rect !== undefined ? rect.width / currentScale : 0;
	const contentHeight = rect !== undefined ? rect.height / currentScale : 0;
	return computeDiagramPanBounds(
		stageRect.width,
		stageRect.height,
		contentWidth,
		contentHeight,
		transform.scale,
	);
}

function localOffset(clientX: number, clientY: number): DiagramPoint {
	return {
		x: clientX - stageRect.left,
		y: clientY - stageRect.top,
	};
}

function centerAnchor(clientX: number, clientY: number): DiagramPoint {
	return {
		x: clientX - stageRect.left - stageRect.width / 2,
		y: clientY - stageRect.top - stageRect.height / 2,
	};
}

function restoreFocus(): void {
	if (focusRestored) return;
	focusRestored = true;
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
	opener = null;
}

function resetView(): void {
	pointers.clear();
	velocitySamples = [];
	applyTransformImmediate(IDENTITY_DIAGRAM_TRANSFORM);
}

function zoomBy(factor: number): void {
	const zoomed = zoomDiagramAt(transform, transform.scale * factor, {
		x: 0,
		y: 0,
	});
	applyTransformImmediate(zoomed);
}

function stepMomentumSpring(nowMs: number): void {
	springRafId = 0;
	const dtSec = springLastMs === 0 ? 1 / 60 : (nowMs - springLastMs) / 1000;
	springLastMs = nowMs;
	const nextX = stepSpring(
		transform.x,
		springVx,
		springTarget.x,
		dtSec,
		springDamping,
		0.35,
	);
	const nextY = stepSpring(
		transform.y,
		springVy,
		springTarget.y,
		dtSec,
		springDamping,
		0.35,
	);
	transform = {
		x: nextX.position,
		y: nextY.position,
		scale: transform.scale,
	};
	springVx = nextX.velocity;
	springVy = nextY.velocity;
	flushTransform();
	if (!nextX.settled || !nextY.settled) {
		springRafId = requestAnimationFrame(stepMomentumSpring);
	}
}

function launchMomentum(vx: number, vy: number): void {
	const bounds = measureBounds();
	if (prefersReducedMotion()) {
		applyTransformImmediate(clampDiagramToBounds(transform, bounds));
		return;
	}
	const outOfBounds =
		transform.x < bounds.minX ||
		transform.x > bounds.maxX ||
		transform.y < bounds.minY ||
		transform.y > bounds.maxY;
	const speed = Math.hypot(vx, vy);
	if (!outOfBounds && speed < 10) {
		return;
	}
	springTarget = projectDiagramTarget(transform, { vx, vy }, bounds);
	if (
		Math.abs(springTarget.x - transform.x) < 0.25 &&
		Math.abs(springTarget.y - transform.y) < 0.25 &&
		speed < 10
	) {
		return;
	}
	springVx = vx;
	springVy = vy;
	springDamping = !outOfBounds && speed > 150 ? 0.85 : 1;
	springLastMs = performance.now();
	springRafId = requestAnimationFrame(stepMomentumSpring);
}

function onPointerDown(event: PointerEvent): void {
	if (stageEl === undefined) return;
	if (event.pointerType === "mouse" && event.button !== 0) return;
	cancelSpring();
	refreshStageRect();
	stageEl.setPointerCapture?.(event.pointerId);
	const local = localOffset(event.clientX, event.clientY);
	pointers.set(event.pointerId, centerAnchor(event.clientX, event.clientY));
	if (pointers.size === 1) {
		grabOffset = {
			x: local.x - transform.x,
			y: local.y - transform.y,
		};
		const now = event.timeStamp > 0 ? event.timeStamp : performance.now();
		velocitySamples = [{ x: transform.x, y: transform.y, timeMs: now }];
	} else {
		velocitySamples = [];
	}
}

function onPointerMove(event: PointerEvent): void {
	const previous = pointers.get(event.pointerId);
	if (previous === undefined) return;
	if (pointers.size === 1) {
		const local = localOffset(event.clientX, event.clientY);
		const rawX = local.x - grabOffset.x;
		const rawY = local.y - grabOffset.y;
		const bounds = measureBounds();
		transform = panDiagramWithBounds(rawX, rawY, transform.scale, bounds);
		pointers.set(event.pointerId, centerAnchor(event.clientX, event.clientY));
		const now = event.timeStamp > 0 ? event.timeStamp : performance.now();
		velocitySamples = appendVelocitySample(
			velocitySamples,
			transform.x,
			transform.y,
			now,
		);
		scheduleTransform();
		return;
	}
	if (pointers.size >= 2) {
		const current = centerAnchor(event.clientX, event.clientY);
		const entries = [...pointers.entries()];
		const first = entries[0];
		const second = entries[1];
		if (first === undefined || second === undefined) return;
		const [idA, prevA] = first;
		const [idB, prevB] = second;
		pointers.set(event.pointerId, current);
		const nextA = idA === event.pointerId ? current : prevA;
		const nextB = idB === event.pointerId ? current : prevB;
		transform = pinchDiagram(transform, prevA, prevB, nextA, nextB);
		scheduleTransform();
	}
}

function onPointerEnd(event: PointerEvent): void {
	if (!pointers.has(event.pointerId)) return;
	pointers.delete(event.pointerId);
	if (stageEl?.hasPointerCapture?.(event.pointerId)) {
		stageEl.releasePointerCapture(event.pointerId);
	}
	if (pointers.size === 1) {
		const remaining = [...pointers.values()][0];
		if (remaining !== undefined) {
			const localX = remaining.x + stageRect.width / 2;
			const localY = remaining.y + stageRect.height / 2;
			grabOffset = {
				x: localX - transform.x,
				y: localY - transform.y,
			};
		}
		velocitySamples = [];
		return;
	}
	if (pointers.size === 0) {
		const velocity =
			event.type === "pointercancel"
				? { vx: 0, vy: 0 }
				: releaseVelocity(velocitySamples);
		velocitySamples = [];
		launchMomentum(velocity.vx, velocity.vy);
	}
}

function onWheel(event: WheelEvent): void {
	event.preventDefault();
	cancelSpring();
	refreshStageRect();
	const factor = event.deltaY < 0 ? DIAGRAM_ZOOM_STEP : 1 / DIAGRAM_ZOOM_STEP;
	transform = zoomDiagramAt(
		transform,
		transform.scale * factor,
		centerAnchor(event.clientX, event.clientY),
	);
	scheduleTransform();
}

function onDialogKeydown(event: KeyboardEvent): void {
	if (event.key === "Escape") {
		event.preventDefault();
		if (isImeKey(event)) heldEscape = true;
		if (composing || isImeKey(event)) return;
		onClose();
		return;
	}
	if (composing || isImeKey(event)) return;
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
			applyTransformImmediate(panDiagram(transform, 48, 0));
			return;
		case "ArrowRight":
			event.preventDefault();
			applyTransformImmediate(panDiagram(transform, -48, 0));
			return;
		case "ArrowUp":
			event.preventDefault();
			applyTransformImmediate(panDiagram(transform, 0, 48));
			return;
		case "ArrowDown":
			event.preventDefault();
			applyTransformImmediate(panDiagram(transform, 0, -48));
			return;
		default:
			return;
	}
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
	if (event.target === dialogEl) {
		onClose();
	}
}

$effect(() => {
	const node = dialogEl;
	if (!node) return;
	if (open && !node.open) {
		opener =
			document.activeElement instanceof HTMLElement
				? document.activeElement
				: null;
		focusRestored = false;
		composing = false;
		heldEscape = false;
		node.showModal();
		resetView();
		stageEl?.focus();
	} else if (!open && node.open) {
		cancelSpring();
		if (rafId !== 0) {
			cancelAnimationFrame(rafId);
			rafId = 0;
		}
		pointers.clear();
		velocitySamples = [];
		node.close();
		restoreFocus();
	}
});

$effect(() => () => {
	cancelSpring();
	if (rafId !== 0) {
		cancelAnimationFrame(rafId);
		rafId = 0;
	}
	if (dialogEl?.open) {
		dialogEl.close();
		restoreFocus();
	}
});
</script>

<dialog
	bind:this={dialogEl}
	class="panel diagram-viewer"
	style:--dialog-origin={origin}
	aria-labelledby={titleId}
	onkeydown={onDialogKeydown}
	onkeyup={onDialogKeyup}
	oncancel={onCancel}
	onpointerdown={onBackdropPointerdown}
	oncompositionstart={() => (composing = true)}
	oncompositionend={() => (composing = false)}
>
	<header class="viewer-head">
		<h2 id={titleId}>{label !== "" ? `Diagram · ${label}` : "Diagram"}</h2>
		<div class="viewer-controls" role="group" aria-label="Diagram zoom controls">
			<button
				type="button"
				class="quiet"
				aria-label="Zoom out"
				onclick={() => zoomBy(1 / DIAGRAM_ZOOM_STEP)}
			>−</button>
			<button
				type="button"
				class="quiet zoom-readout"
				aria-label="Reset zoom"
				onclick={resetView}
			>{zoomPercent}%</button>
			<button
				type="button"
				class="quiet"
				aria-label="Zoom in"
				onclick={() => zoomBy(DIAGRAM_ZOOM_STEP)}
			>+</button>
			<button type="button" class="quiet" onclick={onClose}>Close</button>
		</div>
	</header>
	<div
		bind:this={stageEl}
		class="diagram-stage"
		tabindex="-1"
		role="region"
		aria-label="Interactive diagram canvas"
		onpointerdown={onPointerDown}
		onpointermove={onPointerMove}
		onpointerup={onPointerEnd}
		onpointercancel={onPointerEnd}
		onwheel={onWheel}
		ondblclick={resetView}
	>
		<div bind:this={canvasEl} class="diagram-canvas">
			{#if open}
				{@html svg}
			{/if}
		</div>
	</div>
</dialog>

<style>
	.diagram-viewer {
		box-sizing: border-box;
		width: min(76rem, calc(100vw - var(--space-4)));
		height: min(56rem, calc(var(--vvh, 100dvh) - var(--space-4)));
		max-width: 100%;
		max-height: calc(var(--vvh, 100dvh) - var(--space-4));
		padding: 0;
		border: var(--border-width) solid var(--strong);
		border-radius: var(--radius-card);
		background: var(--surface);
		color: var(--text);
		overflow: hidden;
	}

	.diagram-viewer[open] {
		display: flex;
		flex-direction: column;
	}

	.viewer-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		flex-wrap: wrap;
		gap: var(--space-2);
		border-block-end: var(--border-width) solid var(--line);
		padding: calc(var(--space-2) + env(safe-area-inset-top, 0px))
			calc(var(--space-4) + env(safe-area-inset-right, 0px))
			var(--space-2)
			calc(var(--space-4) + env(safe-area-inset-left, 0px));
	}

	.viewer-head h2 {
		margin: 0;
		font-family: var(--face-title);
		font-size: var(--size-heading);
		font-weight: var(--weight-title);
		letter-spacing: var(--tracking-title);
		line-height: var(--leading-card-title);
	}

	.viewer-controls {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		gap: var(--space-1);
	}

	.zoom-readout {
		font-variant-numeric: tabular-nums;
		min-width: var(--elapsed-width);
	}

	.diagram-stage {
		flex: 1 1 auto;
		min-height: 0;
		display: grid;
		place-items: center;
		overflow: hidden;
		background: var(--canvas);
		cursor: grab;
		touch-action: none;
		user-select: none;
		-webkit-user-select: none;
		padding: var(--space-4)
			calc(var(--space-4) + env(safe-area-inset-right, 0px))
			calc(var(--space-4) + env(safe-area-inset-bottom, 0px))
			calc(var(--space-4) + env(safe-area-inset-left, 0px));
	}

	.diagram-stage:active {
		cursor: grabbing;
	}

	.diagram-canvas {
		transform-origin: center center;
	}

	.diagram-canvas :global(svg) {
		display: block;
		max-width: none;
		height: auto;
	}
</style>
