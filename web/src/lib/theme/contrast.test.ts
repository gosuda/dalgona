import { describe, expect, test } from "vitest";
import { contrastRatio } from "./contrast";
import { concreteThemes, huePair, hues, palette } from "./palette";

describe("contrast", () => {
	test("matches WCAG reference ratios", () => {
		expect(contrastRatio("#000000", "#FFFFFF")).toBeCloseTo(21, 5);
		expect(contrastRatio("#FFFFFF", "#FFFFFF")).toBeCloseTo(1, 5);
		const grey = contrastRatio("#767676", "#FFFFFF");
		expect(grey).toBeGreaterThan(4.54);
		expect(grey).toBeLessThan(4.55);
	});

	test("every hue has legible ink on its point in both pairs", () => {
		const failures: string[] = [];
		for (const theme of concreteThemes) {
			const pair = huePair(theme);
			const ground = palette[theme].canvas;
			for (const hue of hues) {
				const colours = hue[pair];
				expect(colours.point).not.toBe(palette[theme].accentText);
				if (contrastRatio(colours.onPoint, colours.point) < 4.5) {
					failures.push(`${theme} ${hue.name} ink on point`);
				}
				if (contrastRatio(colours.point, ground) < 3) {
					failures.push(`${theme} ${hue.name} point on canvas`);
				}
			}
		}
		expect(failures).toEqual([]);
	});
});
