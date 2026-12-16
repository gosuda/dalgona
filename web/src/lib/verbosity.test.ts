import { describe, expect, test } from "vitest";
import type { TranscriptItem } from "#lib/types.ts";
import {
	firstDiagnostic,
	lastLines,
	parseVerbosity,
	presentRow,
	tailoredOutput,
	toolArguments,
	toolTarget,
} from "#lib/verbosity.ts";

const evalCall: TranscriptItem = {
	id: "call-1",
	kind: "toolCall",
	name: "eval",
	arguments: {
		code: "tools.todo(items = [])\ntools.web_fetch(url = 'https://example.com')",
	},
	output: "",
	status: "completed",
	durationMs: null,
};
const todoCall: TranscriptItem = {
	id: "run-1/1",
	kind: "toolCall",
	name: "todo",
	arguments: { items: [] },
	output: "",
	status: "completed",
	durationMs: null,
};
const ls: TranscriptItem = {
	id: "run-1/2",
	kind: "commandExecution",
	command: "ls",
	output: "a.txt\nb.txt",
	status: "completed",
	exitCode: 0,
	durationMs: null,
};
const pwd: TranscriptItem = {
	id: "run-1/3",
	kind: "commandExecution",
	command: "pwd",
	output: "/repo",
	status: "completed",
	exitCode: 0,
	durationMs: null,
};
const webFetch: TranscriptItem = {
	id: "run-1/4",
	kind: "toolCall",
	name: "web_fetch",
	arguments: { url: "https://example.com" },
	output: "ok",
	status: "completed",
	durationMs: null,
};
const fixture = [evalCall, todoCall, ls, pwd, webFetch];

describe("verbosity", () => {
	test("reads the setting and defaults to medium", () => {
		expect(parseVerbosity("high")).toBe("high");
		expect(parseVerbosity("low")).toBe("low");
		expect(parseVerbosity("loud")).toBe("medium");
		expect(parseVerbosity(undefined)).toBe("medium");
	});

	test.each(["low", "medium", "high"] as const)(
		"%s does not auto-open or hide tools on any status",
		(level) => {
			for (const item of fixture) {
				for (const status of [
					"inProgress",
					"completed",
					"failed",
					"declined",
				]) {
					expect(
						presentRow({ ...item, status }, level, status === "inProgress")
							.mode,
					).toBe("line");
				}
			}
		},
	);

	test("medium shows a reasoning row as one line, and a streaming one as its tail", () => {
		const reasoning: TranscriptItem = {
			id: "r1",
			kind: "reasoning",
			text: "a\nb\nc",
			complete: true,
		};
		expect(presentRow(reasoning, "medium", false).mode).toBe("line");
		expect(
			presentRow({ ...reasoning, complete: false }, "medium", true),
		).toEqual({
			mode: "tail",
			tailLines: 1,
		});
	});

	test("only a recognized path field can supply a summary target", () => {
		const args = { path: "docs/notes", url: "https://example.invalid" };
		const read = { ...webFetch, name: "read", arguments: args };
		expect(toolTarget(read)).toBe("docs/notes");
		for (const name of [
			"external",
			"constructor",
			"__proto__",
			"custom__read",
			"ask",
		])
			expect(toolTarget({ ...read, name })).toBe("");
		expect(
			toolTarget({ ...read, arguments: { omitted: "Arguments unavailable" } }),
		).toBe("");
		expect(toolArguments({ ...read, name: "ask" })).toBe("");
	});

	test("only dynamic diagnostics skip hash and snapshot anchors before the first error", () => {
		const anchors = [
			"[a.txt#2886]",
			"[a.txt#A6857783]",
			"[a.txt@r2edca789eb3d58601a41d15ddf9aedd4.1]",
		].join("\n");
		const output = `\n${anchors}\n  \n  missing file\nmore`;
		const failed = { ...evalCall, status: "failed", output };
		expect(firstDiagnostic(failed)).toBe("missing file");
		expect(firstDiagnostic({ ...failed, output: anchors })).toBe("");
		expect(firstDiagnostic({ ...ls, status: "failed", output })).toBe(
			"[a.txt#2886]",
		);
	});

	test("a failure summary stops after the first nonblank line without cutting a scalar", () => {
		const first = `${"a".repeat(159)}\u{10000}`;
		const failed = {
			...ls,
			status: "failed",
			output: `\r\n  ${first}more\nsecond line`,
		};
		expect(firstDiagnostic(failed)).toBe(`${first}…`);
		expect(firstDiagnostic({ ...failed, outputTruncated: true })).toBe("");
	});
});

describe("tailoredOutput", () => {
	test("drops bracketed anchor lines and keeps notes", () => {
		const output = [
			"1:hello from a.txt",
			"[a.txt#A6857783]",
			"[a.txt#2886]",
			"[a.txt@r2edca789eb3d58601a41d15ddf9aedd4.1]",
			"[my notes.txt#A6857783]",
			"[Showing lines 1-1 of 1.]",
			"[notes#draft]",
			"[user@example.com]",
		].join("\n");
		expect(tailoredOutput(output)).toBe(
			"1:hello from a.txt\n[Showing lines 1-1 of 1.]\n[notes#draft]\n[user@example.com]",
		);
	});
});

function referenceLastLines(
	text: string,
	count: number,
): { readonly text: string; readonly total: number } {
	const lines = text.replace(/\n$/u, "").split("\n");
	return { text: lines.slice(-count).join("\n"), total: lines.length };
}

describe("lastLines", () => {
	const cases: ReadonlyArray<readonly [string, string, number]> = [
		["empty text", "", 10],
		["one newline", "\n", 10],
		["single line", "alpha", 10],
		["trailing newline", "a\nb\n", 10],
		["more lines than kept", "1\n2\n3\n4\n5", 2],
		["more lines than kept with trailing newline", "1\n2\n3\n4\n5\n", 3],
		["blank leading lines", "\n\nx", 2],
		["blank line at the start boundary", "\nx\ny", 2],
		["blank line just inside the tail", "a\n\nb", 2],
		["only blank lines", "\n\n\n\n", 2],
		["exactly the kept count", "1\n2\n3", 3],
		["one kept line", "1\n2\n3\n", 1],
	];

	test.each(cases)("%s matches the split-based reading", (_, text, count) => {
		expect(lastLines(text, count)).toEqual(referenceLastLines(text, count));
	});

	test("agrees with the split-based reading on generated outputs", () => {
		let seed = 7;
		const next = (limit: number): number => {
			seed = (seed * 1103515245 + 12345) % 2147483648;
			return seed % limit;
		};
		const pieces = ["", "a", "bc", "\n", "\n\n", "tail"];
		for (let round = 0; round < 400; round += 1) {
			let text = "";
			for (let part = next(12); part > 0; part -= 1) {
				text += pieces[next(pieces.length)] ?? "";
			}
			const count = 1 + next(6);
			expect(lastLines(text, count), JSON.stringify([text, count])).toEqual(
				referenceLastLines(text, count),
			);
		}
	});

	test("counts every line of a long output while keeping only the tail", () => {
		const output = Array.from(
			{ length: 50000 },
			(_, index) => `row ${index}`,
		).join("\n");
		const shown = lastLines(output, 10);
		expect(shown.total).toBe(50000);
		expect(shown.text.split("\n")).toEqual(
			Array.from({ length: 10 }, (_, index) => `row ${49990 + index}`),
		);
	});
});
