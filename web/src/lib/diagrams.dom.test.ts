import { describe, expect, test, vi } from "vitest";
import { isDiagramLang, renderDiagram } from "./diagrams";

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

describe("d2 diagram integration", () => {
	test("recognizes supported diagram languages and rejects unknown ones", async () => {
		expect(isDiagramLang("d2")).toBe(true);
		expect(isDiagramLang("plain")).toBe(false);
		await expect(renderDiagram("plain", "a -> b")).rejects.toThrow(
			"no diagram renderer for plain",
		);
	});

	test("renders d2 via @d2lang/d2, sanitizes svg, and disposes on success and error", async () => {
		const renderSVG = vi
			.fn<(input: string) => Promise<string>>()
			.mockResolvedValueOnce(
				`<svg><rect width="2" height="2" onclick="x()"></rect><style>.bad{}</style></svg>`,
			)
			.mockRejectedValueOnce(new Error("syntax error"));
		const dispose = vi.fn<() => Promise<void>>().mockResolvedValue(undefined);
		vi.resetModules();
		vi.doMock("@d2lang/d2", () => ({
			D2: class MockD2 {
				renderSVG = renderSVG;
				dispose = dispose;
			},
		}));
		try {
			const { renderDiagram: renderFresh } = await import("./diagrams");
			const svg = await renderFresh("d2", "a -> b");
			expect(renderSVG).toHaveBeenCalledWith("a -> b");
			expect(svg.toLowerCase()).toContain("<svg");
			expect(svg.toLowerCase()).toContain("<rect");
			expect(svg.toLowerCase()).not.toContain("<style");
			expect(svg.toLowerCase()).not.toContain("onclick");
			expect(dispose).toHaveBeenCalledTimes(1);

			await expect(renderFresh("d2", "bad {")).rejects.toThrow("syntax error");
			expect(dispose).toHaveBeenCalledTimes(2);
		} finally {
			vi.doUnmock("@d2lang/d2");
			vi.resetModules();
		}
	});
});
