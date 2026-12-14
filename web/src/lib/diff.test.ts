import { describe, expect, it } from "vitest";
import {
	type DiffLine,
	numberDigits,
	parseDiff,
	quoteRange,
	toSplitDiff,
} from "./diff.js";

it("quoteRange never spans two hunks", () => {
	let seed = 173;
	const draw = (n: number) => {
		seed = (seed * 16807) % 2147483647;
		return seed % n;
	};
	for (let trial = 0; trial < 150; trial++) {
		const raw: string[] = [];
		const count = 2 + draw(5);
		let next = 1;
		for (let i = 0; i < count; i++) {
			const size = 1 + draw(8);
			raw.push(`@@ -0,0 +${next},${size} @@`);
			next += size + draw(2);
			for (let j = 0; j < size; j++) raw.push(`+${i}:${j}`);
		}
		const from = draw(raw.length);
		const to = draw(raw.length);
		const span = raw.slice(Math.min(from, to), Math.max(from, to) + 1);
		const quote = quoteRange(parseDiff(raw.join("\n")), from, to, "new");
		expect(quote === null).toBe(span.some((text) => text.startsWith("@@")));
	}
});

it("quoted numbers are contiguous on one side", () => {
	const body = [" a", "-b", "-c", "+d", "+e", " f", "-g", "+h"];
	const lines = parseDiff(["@@ -11,5 +37,5 @@", ...body].join("\n"));
	for (const side of ["old", "new"] as const) {
		let number = side === "old" ? 11 : 37;
		const numbered = body.map((line) => {
			if (line.startsWith(side === "old" ? "+" : "-")) return null;
			return { text: line, number: number++ };
		});
		for (const [anchor, start] of numbered.entries()) {
			for (const end of body.keys()) {
				const quote = quoteRange(lines, anchor + 1, end + 1, side);
				if (start === null) {
					expect(quote).toBeNull();
					continue;
				}
				const expected = numbered
					.slice(Math.min(anchor, end), Math.max(anchor, end) + 1)
					.filter((line) => line !== null);
				expect(quote?.side).toBe(side);
				expect(
					quote?.lines.map((line) => ({
						text: line.text,
						number: line[side],
					})),
				).toEqual(expected);
			}
		}
	}
});

it("rejects a gap only in the selected column", () => {
	const lines = [row("context", " a", 10, 21), row("context", " b", 12, 22)];
	expect(quoteRange(lines, 1, 0, "old")).toBeNull();
	expect(quoteRange(lines, 1, 0, "new")).toEqual({ side: "new", lines });
});

it("skips an unnumbered no-newline note between contiguous new lines", () => {
	const lines = parseDiff(
		"@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+c\n",
	);
	const quote = quoteRange(lines, 1, 4, "new");
	expect(quote?.side).toBe("new");
	expect(quote?.lines).toEqual([
		{ text: " a", kind: "context", old: 1, new: 1 },
		{ text: "+c", kind: "add", old: null, new: 2 },
	]);
});

function row(
	kind: DiffLine["kind"],
	text: string,
	old: number | null = null,
	fresh: number | null = null,
): DiffLine {
	return { kind, text, old, new: fresh };
}

describe("parseDiff", () => {
	it("classifies header lines only before the first hunk", () => {
		expect(
			parseDiff("--- a/x.txt\n+++ b/x.txt\n@@ -1 +1 @@\n--- old\n+++ new\n"),
		).toEqual([
			row("meta", "--- a/x.txt"),
			row("meta", "+++ b/x.txt"),
			row("hunk", "@@ -1 +1 @@"),
			row("del", "--- old", 1),
			row("add", "+++ new", null, 1),
		]);
	});

	it("numbers lines of several hunks from their headers", () => {
		expect(
			parseDiff(
				"@@ -8,3 +8,3 @@ func A()\n keep\n-old\n+new\n tail\n@@ -20,2 +20,3 @@\n x\n+y\n z\n",
			),
		).toEqual([
			row("hunk", "@@ -8,3 +8,3 @@ func A()"),
			row("context", " keep", 8, 8),
			row("del", "-old", 9),
			row("add", "+new", null, 9),
			row("context", " tail", 10, 10),
			row("hunk", "@@ -20,2 +20,3 @@"),
			row("context", " x", 20, 20),
			row("add", "+y", null, 21),
			row("context", " z", 21, 22),
		]);
	});

	it("gives the no-newline marker no numbers", () => {
		expect(
			parseDiff(
				"@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file\n",
			),
		).toEqual([
			row("hunk", "@@ -1 +1 @@"),
			row("del", "-old", 1),
			row("note", "\\ No newline at end of file"),
			row("add", "+new", null, 1),
			row("note", "\\ No newline at end of file"),
		]);
	});

	it("numbers an added file and a deleted file", () => {
		expect(parseDiff("@@ -0,0 +1,2 @@\n+one\n+two\n")).toEqual([
			row("hunk", "@@ -0,0 +1,2 @@"),
			row("add", "+one", null, 1),
			row("add", "+two", null, 2),
		]);
		expect(parseDiff("@@ -1,2 +0,0 @@\n-one\n-two\n")).toEqual([
			row("hunk", "@@ -1,2 +0,0 @@"),
			row("del", "-one", 1),
			row("del", "-two", 2),
		]);
	});

	it("ends a hunk when its counts are used", () => {
		expect(parseDiff("@@ -1 +1 @@\n-a\n+b\n--- a/next\n+++ b/next\n")).toEqual([
			row("hunk", "@@ -1 +1 @@"),
			row("del", "-a", 1),
			row("add", "+b", null, 1),
			row("meta", "--- a/next"),
			row("meta", "+++ b/next"),
		]);
	});

	it.each([
		"@@",
		"@@ -1 +1",
		"@@ -x +1 @@",
		"@@ -1,+2 +1 @@",
		"@@ -+1 +1 @@",
		"@@ -1, +1 @@",
		"@@ -0,1 +1 @@",
		"@@ -1 +9007199254740991,2 @@",
		"@@@ -1 -1 +1 @@@",
	])("keeps signs without numbers under the malformed header %s", (header) => {
		const lines = parseDiff(`${header}\n ctx\n-old\n+new\n`);
		expect(lines).toEqual([
			row("hunk", header),
			row("context", " ctx"),
			row("del", "-old"),
			row("add", "+new"),
		]);
		expect(numberDigits(lines)).toBe(0);
	});

	it("sizes the number column to the largest number", () => {
		expect(numberDigits(parseDiff("@@ -9,1 +99998,3 @@\n x\n+y\n+z\n"))).toBe(
			6,
		);
		expect(numberDigits(parseDiff("@@ -1 +1 @@\n-a\n+b\n"))).toBe(1);
	});

	it("gives no lines for an empty diff", () => {
		expect(parseDiff("")).toEqual([]);
	});

	it("pairs consecutive deletions and additions into split diff rows", () => {
		const lines = parseDiff(
			"@@ -1,4 +1,5 @@\n ctx\n-old1\n-old2\n+new1\n+new2\n+new3\n end\n",
		);
		expect(toSplitDiff(lines)).toEqual([
			{ kind: "wide", lineKind: "hunk", text: "@@ -1,4 +1,5 @@" },
			{
				kind: "pair",
				left: row("context", " ctx", 1, 1),
				right: row("context", " ctx", 1, 1),
			},
			{
				kind: "pair",
				left: row("del", "-old1", 2, null),
				right: row("add", "+new1", null, 2),
			},
			{
				kind: "pair",
				left: row("del", "-old2", 3, null),
				right: row("add", "+new2", null, 3),
			},
			{
				kind: "pair",
				left: null,
				right: row("add", "+new3", null, 4),
			},
			{
				kind: "pair",
				left: row("context", " end", 4, 5),
				right: row("context", " end", 4, 5),
			},
		]);
	});
});
