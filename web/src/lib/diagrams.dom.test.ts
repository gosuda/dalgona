import { afterEach, describe, expect, test } from "vitest";
import {
	clampDiagramScale,
	clearDiagramCache,
	createDiagramCache,
	DIAGRAM_MAX_SCALE,
	DIAGRAM_MIN_SCALE,
	diagramCacheKey,
	diagramCacheSize,
	formatDiagramTransform,
	getCachedDiagram,
	IDENTITY_DIAGRAM_TRANSFORM,
	isDiagramLang,
	panDiagram,
	pinchDiagram,
	renderDiagram,
	zoomDiagramAt,
} from "./diagrams";

afterEach(() => {
	clearDiagramCache();
});

describe("renderDiagram svg sanitization", () => {
	test("drops style elements and style attributes", async () => {
		const svg = await renderDiagram(
			"svg",
			`<svg><style>body{display:none}</style><rect width="1" height="1" style="position:fixed;top:0"/></svg>`,
		);
		expect(svg.includes("<style")).toBe(false);
		expect(svg.includes("style=")).toBe(false);
	});

	test("drops elements that load remote resources", async () => {
		const svg = await renderDiagram(
			"svg",
			`<svg><image href="https://evil.test/x.png"/><feImage href="https://evil.test/y.png"/><rect/></svg>`,
		);
		expect(svg.toLowerCase().includes("<image")).toBe(false);
		expect(svg.toLowerCase().includes("<feimage")).toBe(false);
		expect(svg.includes("<rect")).toBe(true);
	});

	test.each([
		[
			"a style element before the root",
			`x<style>body{display:none}</style><svg><rect></rect></svg>`,
		],
		[
			"a style element after the root",
			`<svg><rect></rect></svg><style>body{display:none}</style>`,
		],
		[
			"an img element and text before the root",
			`x<img src="https://evil.test/x.png"><svg><rect></rect></svg>`,
		],
		[
			"an entity that XML does not define",
			`<svg><rect></rect><style>body{display:none}</style><image href="https://evil.test/x.png"></image><text>a&nbsp;b</text></svg>`,
		],
		[
			"two roots",
			`<svg><rect></rect></svg><svg><filter><feImage href="https://evil.test/y.png"></feImage></filter></svg>`,
		],
	])("drops style and resource elements with %s", async (_name, source) => {
		const svg = (await renderDiagram("svg", source)).toLowerCase();
		expect(svg.includes("<style")).toBe(false);
		expect(svg.includes("display:none")).toBe(false);
		expect(svg.includes("<img")).toBe(false);
		expect(svg.includes("<image")).toBe(false);
		expect(svg.includes("<feimage")).toBe(false);
		expect(svg.includes("evil.test")).toBe(false);
		expect(svg.includes("<rect")).toBe(true);
	});

	test.each([
		"iframe",
		"object",
		"embed",
		"audio",
		"video",
		"link",
		"base",
		"meta",
		"form",
		"input",
		"img",
		"picture",
		"source",
		"track",
	])("drops the %s element", async (tag) => {
		const svg = (
			await renderDiagram(
				"svg",
				`x<svg><rect></rect></svg><${tag} href="https://evil.test/y"></${tag}>`,
			)
		).toLowerCase();
		expect(svg.includes(`<${tag}`)).toBe(false);
		expect(svg.includes("<rect")).toBe(true);
	});
});

describe("diagram language guards", () => {
	test("recognizes supported diagram languages and rejects unknown ones", async () => {
		expect(isDiagramLang("d2")).toBe(true);
		expect(isDiagramLang("plain")).toBe(false);
		await expect(renderDiagram("plain", "a -> b")).rejects.toThrow(
			"no diagram renderer for plain",
		);
	});
});

describe("diagram LRU cache", () => {
	test("evicts least recently used entries and respects entry and byte bounds", () => {
		const cache = createDiagramCache(2, 1024);
		cache.set("svg", "one", "<svg>1</svg>");
		cache.set("svg", "two", "<svg>2</svg>");
		expect(cache.size).toBe(2);
		expect(cache.get("svg", "one")).toBe("<svg>1</svg>");

		cache.set("svg", "three", "<svg>3</svg>");
		expect(cache.size).toBe(2);
		expect(cache.get("svg", "two")).toBeNull();
		expect(cache.get("svg", "one")).toBe("<svg>1</svg>");
		expect(cache.get("svg", "three")).toBe("<svg>3</svg>");

		const byteBounded = createDiagramCache(10, 40);
		byteBounded.set("svg", "a", "<svg>12345</svg>");
		byteBounded.set("svg", "b", "<svg>67890</svg>");
		expect(byteBounded.size).toBe(1);
		expect(byteBounded.get("svg", "a")).toBeNull();
		expect(byteBounded.get("svg", "b")).toBe("<svg>67890</svg>");
	});

	test("caches sanitized renderDiagram output by content hash and never caches errors", async () => {
		const source =
			'<svg viewBox="0 0 10 10"><rect width="10" height="10"/></svg>';
		expect(diagramCacheKey("svg", source)).toBe(diagramCacheKey("svg", source));
		expect(diagramCacheKey("svg", source)).not.toBe(
			diagramCacheKey("mermaid", source),
		);
		expect(getCachedDiagram("svg", source)).toBeNull();
		const first = await renderDiagram("svg", source);
		expect(diagramCacheSize()).toBe(1);
		expect(getCachedDiagram("svg", source)).toBe(first);
		const second = await renderDiagram("svg", source);
		expect(second).toBe(first);
		await expect(renderDiagram("plain", source)).rejects.toThrow();
		expect(diagramCacheSize()).toBe(1);
	});
});

describe("diagram pan-zoom math", () => {
	test("clamps scale, pans 1:1, preserves anchor point during zoom, and handles two-finger pinch", () => {
		expect(clampDiagramScale(0.01)).toBe(DIAGRAM_MIN_SCALE);
		expect(clampDiagramScale(100)).toBe(DIAGRAM_MAX_SCALE);
		expect(clampDiagramScale(Number.NaN)).toBe(1);

		const panned = panDiagram(IDENTITY_DIAGRAM_TRANSFORM, 24, -12);
		expect(panned).toEqual({ x: 24, y: -12, scale: 1 });
		expect(formatDiagramTransform(panned)).toBe(
			"translate3d(24px, -12px, 0) scale(1)",
		);

		const anchor = { x: 40, y: -20 };
		const zoomed = zoomDiagramAt(panned, 2, anchor);
		expect(zoomed.scale).toBe(2);
		const beforeLocalX = (anchor.x - panned.x) / panned.scale;
		const afterLocalX = (anchor.x - zoomed.x) / zoomed.scale;
		const beforeLocalY = (anchor.y - panned.y) / panned.scale;
		const afterLocalY = (anchor.y - zoomed.y) / zoomed.scale;
		expect(afterLocalX).toBeCloseTo(beforeLocalX, 6);
		expect(afterLocalY).toBeCloseTo(beforeLocalY, 6);

		const pinched = pinchDiagram(
			IDENTITY_DIAGRAM_TRANSFORM,
			{ x: -20, y: 0 },
			{ x: 20, y: 0 },
			{ x: -30, y: 10 },
			{ x: 50, y: 10 },
		);
		expect(pinched.scale).toBeCloseTo(2, 6);
		expect(pinched.x).toBeCloseTo(10, 6);
		expect(pinched.y).toBeCloseTo(10, 6);
	});
});
