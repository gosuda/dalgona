import { describe, expect, test } from "vitest";
import { contrastRatio } from "./contrast";
import {
	concreteThemes,
	contrastRules,
	type Hex,
	huePair,
	hues,
	palette,
} from "./palette";
import { scale } from "./scale";
import { tokenCss } from "./theme";

const css = tokenCss();

function measureWithUnit(token: string, unit: string): number {
	expect(token.endsWith(unit), `${token} should end with ${unit}`).toBe(true);
	const value = Number(token.slice(0, -unit.length));
	expect(Number.isFinite(value), `${token} numeric value`).toBe(true);
	return value;
}

function mediaBlock(source: string, condition: string): string {
	const needle = `@media ${condition}{`;
	const start = source.indexOf(needle);
	if (start === -1) {
		throw new Error(`missing media rule: ${needle}`);
	}
	let depth = 0;
	const bodyStart = start + needle.length;
	for (
		let index = start + needle.length - 1;
		index < source.length;
		index += 1
	) {
		const char = source[index];
		if (char === "{") depth += 1;
		if (char === "}") {
			depth -= 1;
			if (depth === 0) {
				return source.slice(bodyStart, index);
			}
		}
	}
	throw new Error(`unterminated media rule: ${needle}`);
}

function blendHex(fg: Hex, bg: Hex, alpha: number): Hex {
	const channel = (offset: number): string => {
		const f = Number.parseInt(fg.slice(offset, offset + 2), 16);
		const b = Number.parseInt(bg.slice(offset, offset + 2), 16);
		return Math.round(alpha * f + (1 - alpha) * b)
			.toString(16)
			.padStart(2, "0");
	};
	return `#${channel(1)}${channel(3)}${channel(5)}`;
}

describe("design contract: motion, tracking, and accessibility tokens", () => {
	test("scale invariants and accessibility media overrides hold in tokenCss", () => {
		const display = measureWithUnit(scale.trackingDisplay, "em");
		const title = measureWithUnit(scale.trackingTitle, "em");
		const body = measureWithUnit(scale.trackingBody, "em");
		const caption = measureWithUnit(scale.trackingCaption, "em");
		expect(display).toBeLessThan(title);
		expect(title).toBeLessThan(body);
		expect(body).toBeLessThan(0);
		expect(caption).toBeGreaterThan(0);

		const press = Number(scale.pressScale);
		const enter = Number(scale.enterScale);
		expect(press).toBeGreaterThan(0);
		expect(press).toBeLessThan(1);
		expect(enter).toBeGreaterThan(0);
		expect(enter).toBeLessThan(1);

		const blur = measureWithUnit(scale.chromeBlur, "px");
		expect(blur).toBeGreaterThan(0);
		expect(blur).toBeLessThan(20);

		const reducedMotion = mediaBlock(css, "(prefers-reduced-motion: reduce)");
		expect(reducedMotion).toContain(":root{");
		for (const reset of [
			"--motion-breath:0s",
			"--motion-quick:0s",
			"--motion-enter:0s",
			"--press-scale:1",
			"--enter-scale:1",
		]) {
			expect(reducedMotion).toContain(reset);
		}

		const reducedTransparency = mediaBlock(
			css,
			"(prefers-reduced-transparency: reduce)",
		);
		expect(reducedTransparency).toContain(":root{");
		for (const reset of [
			"--chrome-opacity:1",
			"--chrome-blur:0px",
			"--scrim-opacity:1",
		]) {
			expect(reducedTransparency).toContain(reset);
		}

		const moreContrast = mediaBlock(css, "(prefers-contrast: more)");
		expect(moreContrast).toContain(":root,:root[data-theme]{");
		for (const rule of [
			"--line:var(--text)",
			"--strong:var(--text)",
			"--chrome-opacity:1",
			"--chrome-blur:0px",
			"--scrim-opacity:1",
		]) {
			expect(moreContrast).toContain(rule);
		}

		const forcedColors = mediaBlock(css, "(forced-colors: active)");
		expect(forcedColors).toContain(":root,:root[data-theme]{");
		for (const rule of [
			"--chrome-opacity:1",
			"--chrome-blur:0px",
			"--scrim-opacity:1",
		]) {
			expect(forcedColors).toContain(rule);
		}
	});

	test("all four concrete themes satisfy WCAG AA body text and boundary contrast over opaque and translucent chrome", () => {
		const chromeAlpha = Number(scale.chromeOpacity);
		expect(chromeAlpha).toBeGreaterThan(0);
		expect(chromeAlpha).toBeLessThan(1);

		const textRoles = [
			"text",
			"dim",
			"accentText",
			"failedText",
			"addedText",
			"warningText",
		] as const;

		for (const theme of concreteThemes) {
			const themePalette = palette[theme];
			for (const rule of contrastRules) {
				expect(
					contrastRatio(themePalette[rule.fg], themePalette[rule.bg]),
					`${theme} ${rule.fg} on ${rule.bg}`,
				).toBeGreaterThanOrEqual(rule.min);
			}
			const pair = huePair(theme);
			const underlying: Hex[] = [
				themePalette.canvas,
				themePalette.surface,
				themePalette.tone,
				themePalette.text,
				...hues.map((hue) => hue[pair].point),
			];
			for (const under of underlying) {
				const composited = blendHex(themePalette.surface, under, chromeAlpha);
				for (const role of textRoles) {
					expect(
						contrastRatio(themePalette[role], composited),
						`${theme} ${role} over translucent chrome on ${under}`,
					).toBeGreaterThanOrEqual(4.5);
				}
				expect(
					contrastRatio(themePalette.strong, composited),
					`${theme} strong over translucent chrome on ${under}`,
				).toBeGreaterThanOrEqual(3);
			}
			for (const ground of [
				themePalette.canvas,
				themePalette.surface,
				themePalette.tone,
			]) {
				expect(
					contrastRatio(themePalette.text, ground),
					`${theme} high-contrast edge on ${ground}`,
				).toBeGreaterThanOrEqual(3);
			}
		}

		const softNightDim = palette["soft-night"].dim;
		const unsafeSurface = blendHex(
			palette["soft-night"].surface,
			palette["soft-night"].text,
			0.85,
		);
		expect(contrastRatio(softNightDim, unsafeSurface)).toBeLessThan(4.5);
	});
});
