import { afterEach, describe, expect, test, vi } from "vitest";
import { renderMarkdown } from "#lib/markdown.ts";
import {
	activeConcreteTheme,
	clampDiagramScale,
	clearDiagramCache,
	createDiagramCache,
	DIAGRAM_MAX_SCALE,
	DIAGRAM_MIN_SCALE,
	d2ThemeOptions,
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
import { concreteThemes, palette } from "./theme/palette";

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
		"foreignObject",
		"mpath",
		"animate",
		"set",
		"a",
	])("drops the %s element", async (tag) => {
		const svg = (
			await renderDiagram(
				"svg",
				`x<svg><rect></rect></svg><${tag} href="https://evil.test/y"></${tag}>`,
			)
		).toLowerCase();
		expect(svg.includes(`<${tag.toLowerCase()}`)).toBe(false);
		expect(svg.includes("<rect")).toBe(true);
	});

	test("drops foreignObject HTML payloads, animated hrefs, and SVG anchor links", async () => {
		const svg = (
			await renderDiagram(
				"svg",
				`<svg viewBox="0 0 10 10"><foreignObject><div xmlns="http://www.w3.org/1999/xhtml"><button>trap</button></div></foreignObject><animate attributeName="href" to="https://evil.test/a"/><set attributeName="xlink:href" to="javascript:alert(1)"/><mpath href="#p"/><a href="javascript:alert(1)"><text>click</text></a><rect width="4" height="4"/></svg>`,
			)
		).toLowerCase();
		expect(svg.includes("foreignobject")).toBe(false);
		expect(svg.includes("<button")).toBe(false);
		expect(svg.includes("trap")).toBe(false);
		expect(svg.includes("<animate")).toBe(false);
		expect(svg.includes("<set")).toBe(false);
		expect(svg.includes("<mpath")).toBe(false);
		expect(svg.includes("<a")).toBe(false);
		expect(svg.includes("evil.test")).toBe(false);
		expect(svg.includes("javascript:")).toBe(false);
		expect(svg.includes('<rect width="4" height="4"')).toBe(true);
	});

	test("allows local #fragment references on <use> and blocks external, relative, data, and script URIs", async () => {
		const safe = await renderDiagram(
			"svg",
			`<svg viewBox="0 0 10 10"><defs><rect id="node" width="4" height="4"/></defs><use href="#node"></use><use xlink:href="#node"></use></svg>`,
		);
		expect(safe).toContain('<use href="#node"');
		expect(safe.toLowerCase()).toContain('xlink:href="#node"');

		for (const bad of [
			`<svg><use href="https://evil.test/sprite.svg#a"></use><rect width="2" height="2"/></svg>`,
			`<svg><use xlink:href="https://evil.test/sprite.svg#a"></use><rect width="2" height="2"/></svg>`,
			`<svg><use href="https://evil.test/a"><use xlink:href="https://evil.test/b"></use></use><rect width="2" height="2"/></svg>`,
			`<svg><use href="http://evil.test/sprite.svg#a"></use><rect width="2" height="2"/></svg>`,
			`<svg><use href="//evil.test/sprite.svg#a"></use><rect width="2" height="2"/></svg>`,
			`<svg><use href="/api/secret#a"></use><rect width="2" height="2"/></svg>`,
			`<svg><use href="data:image/svg+xml,<svg/>"></use><rect width="2" height="2"/></svg>`,
			`<svg><use href="javascript:alert(1)"></use><rect width="2" height="2"/></svg>`,
		]) {
			const sanitized = (await renderDiagram("svg", bad)).toLowerCase();
			expect(sanitized.includes("<use"), bad).toBe(false);
			expect(sanitized.includes("evil.test"), bad).toBe(false);
			expect(sanitized.includes("/api/secret"), bad).toBe(false);
			expect(sanitized.includes("javascript:"), bad).toBe(false);
			expect(sanitized.includes("data:"), bad).toBe(false);
			expect(sanitized.includes("<rect"), bad).toBe(true);
		}
	});

	test("isolates markdown DOMPurify attribute hooks from SVG sanitization", async () => {
		renderMarkdown("[site](https://example.com)");
		const svg = await renderDiagram(
			"svg",
			`<svg viewBox="0 0 10 10"><rect class="d2-svg fill-N7" width="10" height="10"/></svg>`,
		);
		expect(svg).toContain('class="d2-svg fill-N7"');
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

describe("D2 four-palette theme resolution", () => {
	afterEach(() => {
		document.documentElement.removeAttribute("data-theme");
		vi.unstubAllGlobals();
	});

	test("resolves all four concrete themes and auto modes from document data-theme", () => {
		let prefersDark = false;
		vi.stubGlobal("matchMedia", (query: string) => ({
			matches: query.includes("dark") ? prefersDark : false,
			media: query,
			addEventListener: () => undefined,
			removeEventListener: () => undefined,
		}));

		for (const theme of concreteThemes) {
			document.documentElement.setAttribute("data-theme", theme);
			expect(activeConcreteTheme(document)).toBe(theme);
			const opts = d2ThemeOptions(theme);
			expect(opts.themeOverrides?.n7).toBe(palette[theme].canvas);
			expect(opts.themeOverrides?.b6).toBe(palette[theme].surface);
		}

		document.documentElement.setAttribute("data-theme", "auto");
		prefersDark = false;
		expect(activeConcreteTheme(document)).toBe("day");
		prefersDark = true;
		expect(activeConcreteTheme(document)).toBe("night");

		document.documentElement.setAttribute("data-theme", "auto-soft");
		prefersDark = false;
		expect(activeConcreteTheme(document)).toBe("soft-day");
		prefersDark = true;
		expect(activeConcreteTheme(document)).toBe("soft-night");
	});
});
