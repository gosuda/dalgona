import { D2 } from "@d2lang/d2";
import { afterAll, afterEach, describe, expect, test, vi } from "vitest";
import { d2ThemeOptions, disposeD2, renderD2 } from "./diagrams";
import { concreteThemes, palette } from "./theme/palette";

afterEach(() => {
	vi.restoreAllMocks();
});

afterAll(async () => {
	await disposeD2();
});

describe("@d2lang/d2 rendering", () => {
	test("reuses a single pooled D2 instance across valid and failing renders until disposed", async () => {
		const dispose = vi.spyOn(D2.prototype, "dispose");
		const renderSpy = vi.spyOn(D2.prototype, "renderSVG");
		const svg = await renderD2("a -> b");
		expect(svg.toLowerCase()).toContain("<svg");
		expect(svg).toContain(">a<");
		expect(svg).toContain(">b<");
		expect(dispose).not.toHaveBeenCalled();

		await expect(renderD2("bad {")).rejects.toThrow(
			"maps must be terminated with }",
		);
		expect(dispose).not.toHaveBeenCalled();

		const second = await renderD2("c -> d");
		expect(second.toLowerCase()).toContain("<svg");
		expect(second).toContain(">c<");
		expect(renderSpy).toHaveBeenCalledTimes(3);

		await disposeD2();
		expect(dispose).toHaveBeenCalledTimes(1);
	});

	test("applies all four concrete DESIGN.md palettes to rendered D2 SVG output", async () => {
		const rendered = new Map<string, string>();
		for (const theme of concreteThemes) {
			const opts = d2ThemeOptions(theme);
			const dark = theme === "night" || theme === "soft-night";
			expect(opts.themeID).toBe(dark ? 200 : 0);
			const colors = palette[theme];
			expect(opts.themeOverrides?.n7).toBe(colors.canvas);
			expect(opts.themeOverrides?.b6).toBe(colors.surface);
			expect(opts.themeOverrides?.n1).toBe(colors.text);
			expect(opts.themeOverrides?.b1).toBe(colors.strong);

			const svg = await renderD2("a -> b: needs", theme);
			const lower = svg.toLowerCase();
			expect(lower).toContain("<svg");
			expect(lower).toContain(colors.canvas.toLowerCase());
			expect(lower).toContain(colors.surface.toLowerCase());
			expect(lower).toContain(colors.text.toLowerCase());
			expect(lower).toContain(colors.strong.toLowerCase());
			rendered.set(theme, svg);
		}
		expect(new Set(rendered.values()).size).toBe(4);
	});
});
