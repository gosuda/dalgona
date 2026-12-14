import { expect, test } from "vitest";
import { rank } from "#lib/completion.ts";

test("a repeated prefix missing its final scalar matches only by trigram overlap", () => {
	for (const scalar of ["a", "𐐀", "한", "\u0301"]) {
		for (const size of [6, 100, 1000]) {
			const query = `${scalar.repeat(size / 2)}b`;
			const fields = [scalar.repeat(size)];
			expect(rank(query, [{ fields }], 1)).toEqual([
				{ index: 0, score: 10500, field: 0, spans: [{ start: 0, end: size }] },
			]);
		}
	}
});
