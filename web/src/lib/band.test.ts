import { describe, expect, test } from "vitest";
import { contextFraction, effortGlyph } from "#lib/band.ts";
import type { TokenBreakdown, TokenUsage } from "#lib/types.ts";

describe("effortGlyph", () => {
	test("scales ranks monotonically from empty to full gauge across level counts", () => {
		const scale = [0, 1, 2, 3].map((rank) => effortGlyph(rank, 4));
		for (const glyph of scale) {
			expect([...glyph]).toHaveLength(1);
		}
		expect(new Set(scale).size).toBe(4);

		for (const levels of [2, 3, 4, 5]) {
			const glyphs = Array.from({ length: levels }, (_, rank) =>
				effortGlyph(rank, levels),
			);
			const indices = glyphs.map((glyph) => scale.indexOf(glyph));
			for (const glyph of glyphs) {
				expect([...glyph]).toHaveLength(1);
			}
			expect(glyphs[0]).toBe(scale[0]);
			expect(glyphs[levels - 1]).toBe(scale[3]);
			for (let i = 0; i < indices.length; i += 1) {
				const current = indices[i] ?? -1;
				expect(current).toBeGreaterThanOrEqual(0);
				if (i > 0) {
					expect(current).toBeGreaterThanOrEqual(indices[i - 1] ?? 0);
				}
			}
		}

		expect(scale.indexOf(effortGlyph(1, 3))).toBeGreaterThan(0);
		expect(scale.indexOf(effortGlyph(1, 3))).toBeLessThan(3);
		expect(scale.indexOf(effortGlyph(1, 5))).toBeGreaterThan(0);
		expect(scale.indexOf(effortGlyph(3, 5))).toBeLessThan(3);
		expect(effortGlyph(-1, 4)).toBe("");
		expect(effortGlyph(4, 4)).toBe("");
	});
});

describe("context fraction", () => {
	const breakdown: TokenBreakdown = {
		totalTokens: 7032,
		inputTokens: 7032,
		cachedInputTokens: 0,
		cacheWriteInputTokens: 0,
		outputTokens: 0,
		reasoningOutputTokens: 0,
	};

	function usage(overrides: Partial<TokenUsage> = {}): TokenUsage {
		return {
			last: breakdown,
			total: breakdown,
			contextWindow: 32000,
			estimatedContextTokens: null,
			...overrides,
		};
	}

	test("prefers the journal estimate over the last provider usage", () => {
		expect(contextFraction(usage({ estimatedContextTokens: 2179 }))).toBe(
			2179 / 32000,
		);
	});

	test("uses an estimate of zero instead of the last provider usage", () => {
		const fraction = contextFraction(usage({ estimatedContextTokens: 0 }));
		expect(fraction).toBe(0);
		expect(fraction).not.toBe(7032 / 32000);
	});

	test("falls back to the last provider usage without an estimate", () => {
		expect(contextFraction(usage())).toBe(7032 / 32000);
	});

	test("clamps an over-window estimate to one", () => {
		expect(contextFraction(usage({ estimatedContextTokens: 40000 }))).toBe(1);
	});

	test("returns null without a positive context window", () => {
		expect(contextFraction(usage({ contextWindow: null }))).toBeNull();
		expect(contextFraction(usage({ contextWindow: 0 }))).toBeNull();
		expect(contextFraction(usage({ contextWindow: -32000 }))).toBeNull();
	});
});
