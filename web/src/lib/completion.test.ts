import { describe, expect, test } from "vitest";
import { rank } from "#lib/completion.ts";
import vectors from "../../../internal/dal/completion/testdata/rank.json";
import repeated from "../../../internal/dal/completion/testdata/rank-repeated.json";

describe("rank", () => {
	const cases = [...vectors, ...repeated];
	test.each(cases)("$name", ({ query, candidates, limit, expected }) => {
		const matches = rank(query, candidates, limit);
		expect(
			matches.map(({ index, score, field, spans }) => ({
				id: candidates[index]?.id,
				score,
				field,
				spans,
			})),
		).toEqual(expected);
	});
});

const queries = ["q", "qz", "abc", "zzzzz", "abcdefghi", "가ナ", "𐐁a\u0301λ"];

describe.each(queries)("ranking %s", (query) => {
	test("exact beats every one-scalar extension", () => {
		const scalars = [...query];
		const candidates = Array.from({ length: scalars.length + 1 }, (_, i) => {
			const field = scalars.toSpliced(i, 0, "_").join("");
			return { id: String(i), fields: [field] };
		});
		candidates.push({ id: "exact", fields: ["", query] });
		const matches = rank(query, candidates, 0);
		expect(matches).toHaveLength(candidates.length);
		expect(matches[0]?.index).toBe(candidates.length - 1);
		for (const match of matches.slice(1)) {
			expect(matches[0]?.score).toBeGreaterThan(match.score);
		}
	});

	test("ties preserve input order before clipping", () => {
		const candidates = ["z", "a", "m"].map((id) => ({
			id,
			fields: [query + id],
		}));
		for (let limit = 1; limit <= candidates.length; limit++) {
			candidates.reverse();
			const matches = rank(query, candidates, limit);
			expect(matches.map((match) => match.index)).toEqual(
				Array.from({ length: limit }, (_, i) => i),
			);
		}
	});

	test("highlights are merged inside the winning scalar field", () => {
		for (const gap of ["", "𐐁", "_".repeat(1001)]) {
			const candidates = [
				{ id: "split", fields: ["", `𐐀${[...query].join(gap)}`, "?"] },
				{ id: "exact", fields: [query] },
				{ id: "extended", fields: [query + gap] },
			];
			const matches = rank(query, candidates, 0);
			expect(matches).toHaveLength(candidates.length);
			for (const { index, field, spans } of matches) {
				const text = candidates[index]?.fields[field] ?? "";
				const size = [...text].length;
				expect(spans.length).toBeGreaterThan(0);
				let previous = -1;
				for (const { start, end } of spans) {
					expect(start).toBeGreaterThan(previous);
					expect(end).toBeGreaterThan(start);
					expect(end).toBeLessThanOrEqual(size);
					previous = end;
				}
			}
		}
	});

	test("disjoint alphabets never match", () => {
		const candidates = [
			{ id: "empty", fields: [] },
			{ id: "other", fields: ["", "123456", "!".repeat([...query].length)] },
		];
		expect(rank(query, candidates, 0)).toEqual([]);
	});
});
