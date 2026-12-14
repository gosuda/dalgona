import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import DiagramViewer from "#lib/components/DiagramViewer.svelte";
import Markdown from "#lib/components/Markdown.svelte";
import { clearDiagramCache } from "#lib/diagrams.ts";

afterEach(() => {
	cleanup();
	clearDiagramCache();
});

async function flushFrame(): Promise<void> {
	const { promise, resolve } = Promise.withResolvers<void>();
	requestAnimationFrame(() => resolve());
	await promise;
}

describe("DiagramViewer pan-zoom modal", () => {
	test("opens from Markdown Inspect diagram button, pans via GPU transform without layout thrash, zooms, and closes on Escape", async () => {
		const source =
			'<svg viewBox="0 0 100 60"><rect width="100" height="60" /></svg>';
		const { container } = render(Markdown, {
			props: { text: ["```svg", source, "```"].join("\n"), streaming: false },
		});
		await vi.waitFor(() => {
			expect(container.querySelector("div.diagram-rendered")).not.toBeNull();
		});

		const trigger = screen.getByRole("button", { name: "Inspect diagram" });
		trigger.focus();
		await fireEvent.click(trigger);
		await tick();

		const dialog = screen.getByRole("dialog", {
			name: "Diagram · svg",
		}) as HTMLDialogElement;
		expect(dialog.open).toBe(true);
		expect(dialog.querySelectorAll("img.mark")).toHaveLength(0);
		expect(
			dialog.querySelector(
				"[role=alert],[role=status],[role=log],[aria-live],output",
			),
		).toBeNull();

		const stage = screen.getByRole("region", {
			name: "Interactive diagram canvas",
		});
		const canvas = dialog.querySelector(".diagram-canvas") as HTMLElement;
		expect(canvas.style.transform).toBe("translate3d(0px, 0px, 0) scale(1)");

		await fireEvent.pointerDown(stage, {
			pointerId: 1,
			pointerType: "mouse",
			button: 0,
			clientX: 100,
			clientY: 100,
		});
		await fireEvent.pointerMove(stage, {
			pointerId: 1,
			pointerType: "mouse",
			clientX: 145,
			clientY: 80,
		});
		await flushFrame();
		expect(canvas.style.transform).toBe("translate3d(45px, -20px, 0) scale(1)");
		await fireEvent.pointerUp(stage, { pointerId: 1 });

		await fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
		expect(canvas.style.transform).toContain("scale(1.25)");
		expect(
			screen.getByRole("button", { name: "125% Reset zoom" }).textContent,
		).toBe("125%");

		await fireEvent.click(
			screen.getByRole("button", { name: "125% Reset zoom" }),
		);
		expect(canvas.style.transform).toBe("translate3d(0px, 0px, 0) scale(1)");
		expect(
			screen.getByRole("button", { name: "100% Reset zoom" }).textContent,
		).toBe("100%");

		await fireEvent.keyDown(dialog, { key: "Escape" });
		await tick();
		expect(dialog.open).toBe(false);
		expect(document.activeElement).toBe(trigger);
	});

	test("supports wheel zoom, two-pointer pinch zoom, and keyboard pan controls", async () => {
		const onClose = vi.fn();
		const { container } = render(DiagramViewer, {
			props: {
				open: true,
				svg: '<svg viewBox="0 0 20 20"><circle cx="10" cy="10" r="8" /></svg>',
				label: "d2",
				onClose,
			},
		});
		await tick();
		const dialog = container.querySelector("dialog") as HTMLDialogElement;
		const stage = screen.getByRole("region", {
			name: "Interactive diagram canvas",
		});
		const canvas = container.querySelector(".diagram-canvas") as HTMLElement;

		await fireEvent.wheel(stage, { deltaY: -120, clientX: 0, clientY: 0 });
		await flushFrame();
		expect(canvas.style.transform).toContain("scale(1.25)");

		await fireEvent.keyDown(dialog, { key: "0" });
		expect(canvas.style.transform).toBe("translate3d(0px, 0px, 0) scale(1)");

		await fireEvent.pointerDown(stage, {
			pointerId: 1,
			pointerType: "touch",
			clientX: -20,
			clientY: 0,
		});
		await fireEvent.pointerDown(stage, {
			pointerId: 2,
			pointerType: "touch",
			clientX: 20,
			clientY: 0,
		});
		await fireEvent.pointerMove(stage, {
			pointerId: 2,
			pointerType: "touch",
			clientX: 60,
			clientY: 0,
		});
		await flushFrame();
		expect(canvas.style.transform).toContain("scale(2)");
		await fireEvent.pointerUp(stage, { pointerId: 1 });
		await fireEvent.pointerUp(stage, { pointerId: 2 });

		await fireEvent.keyDown(dialog, { key: "ArrowRight" });
		expect(canvas.style.transform).toContain("translate3d(-28px, 0px, 0)");
	});

	test("uses pointer capture, preserves exact grab offset, rubber-bands at bounds, and interrupts momentum spring from live transform", async () => {
		const onClose = vi.fn();
		const { container } = render(DiagramViewer, {
			props: {
				open: true,
				svg: '<svg viewBox="0 0 200 150"><rect width="200" height="150" /></svg>',
				label: "mermaid",
				origin: "120px 80px",
				onClose,
			},
		});
		await tick();
		const dialog = container.querySelector("dialog") as HTMLDialogElement;
		expect(dialog.style.getPropertyValue("--dialog-origin")).toBe("120px 80px");
		const stage = screen.getByRole("region", {
			name: "Interactive diagram canvas",
		});
		const canvas = container.querySelector(".diagram-canvas") as HTMLElement;
		const svg = canvas.querySelector("svg") as SVGElement;

		const setCapture = vi.fn();
		const releaseCapture = vi.fn();
		Object.defineProperty(stage, "setPointerCapture", {
			configurable: true,
			value: setCapture,
		});
		Object.defineProperty(stage, "hasPointerCapture", {
			configurable: true,
			value: () => true,
		});
		Object.defineProperty(stage, "releasePointerCapture", {
			configurable: true,
			value: releaseCapture,
		});
		Object.defineProperty(stage, "getBoundingClientRect", {
			configurable: true,
			value: () => ({
				left: 50,
				top: 40,
				width: 400,
				height: 300,
				right: 450,
				bottom: 340,
				x: 50,
				y: 40,
				toJSON: () => ({}),
			}),
		});
		Object.defineProperty(svg, "getBoundingClientRect", {
			configurable: true,
			value: () => ({
				left: 150,
				top: 115,
				width: 200,
				height: 150,
				right: 350,
				bottom: 265,
				x: 150,
				y: 115,
				toJSON: () => ({}),
			}),
		});

		await fireEvent.pointerDown(stage, {
			pointerId: 7,
			pointerType: "touch",
			clientX: 90,
			clientY: 70,
		});
		expect(setCapture).toHaveBeenCalledWith(7);
		expect(canvas.style.transform).toBe("translate3d(0px, 0px, 0) scale(1)");

		await fireEvent.pointerMove(stage, {
			pointerId: 7,
			pointerType: "touch",
			clientX: 190,
			clientY: 70,
		});
		await flushFrame();
		const expectedRubber =
			Math.round(((100 * 400 * 0.55) / (400 + 55)) * 100) / 100;
		expect(canvas.style.transform).toBe(
			`translate3d(${expectedRubber}px, 0px, 0) scale(1)`,
		);

		await fireEvent.pointerUp(stage, { pointerId: 7, pointerType: "touch" });
		expect(releaseCapture).toHaveBeenCalledWith(7);
		await flushFrame();
		const midFlightMatch = canvas.style.transform.match(
			/translate3d\(([-\d.]+)px,/,
		);
		const midFlightX = Number(midFlightMatch?.[1] ?? Number.NaN);
		expect(Number.isFinite(midFlightX)).toBe(true);
		expect(midFlightX).not.toBe(expectedRubber);
		expect(midFlightX).toBeGreaterThan(0);

		await fireEvent.pointerDown(stage, {
			pointerId: 8,
			pointerType: "touch",
			clientX: 250,
			clientY: 120,
		});
		await flushFrame();
		const caughtMatch = canvas.style.transform.match(
			/translate3d\(([-\d.]+)px,/,
		);
		expect(Number(caughtMatch?.[1])).toBeCloseTo(midFlightX, 1);
	});
});
