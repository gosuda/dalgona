import { describe, expect, test } from "vitest";
import type { TranscriptItem } from "#lib/types.ts";
import {
	groupTools,
	lastLines,
	lineSummary,
	parseVerbosity,
	presentRow,
	tailoredOutput,
	toolGroupSummary,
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

	test("high shows every row in full", () => {
		for (const item of fixture) {
			expect(presentRow(item, "high", false)).toEqual({
				mode: "full",
				tailLines: 0,
			});
		}
	});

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

	test("medium keeps the last 10 command lines and 60 diff lines per file", () => {
		expect(presentRow(ls, "medium", false)).toEqual({
			mode: "tail",
			tailLines: 10,
		});
		const diff: TranscriptItem = {
			id: "f1",
			kind: "fileChange",
			changes: [],
			status: "completed",
			review: null,
		};
		expect(presentRow(diff, "medium", false)).toEqual({
			mode: "tail",
			tailLines: 60,
		});
	});

	test("a failed tool row keeps its last 10 lines at every level", () => {
		const failed: TranscriptItem = { ...webFetch, status: "failed" };
		expect(presentRow(failed, "low", false)).toEqual({
			mode: "tail",
			tailLines: 10,
		});
		expect(presentRow(failed, "medium", false)).toEqual({
			mode: "tail",
			tailLines: 10,
		});
	});

	test("a failed row keeps its last 10 lines at high too", () => {
		const failed: TranscriptItem = { ...ls, status: "failed" };
		expect(presentRow(failed, "high", false)).toEqual({
			mode: "tail",
			tailLines: 10,
		});
	});

	test("low hides tool rows and groups consecutive tool calls", () => {
		for (const item of fixture) {
			expect(presentRow(item, "low", false).mode).toBe("hidden");
		}
		const entries = groupTools(fixture, "low");
		expect(entries).toHaveLength(1);
		const [group] = entries;
		expect(group && "items" in group ? group.items : []).toHaveLength(5);
		expect(group && "items" in group ? toolGroupSummary(group) : "").toBe(
			"Ran 2 commands · called 3 tools",
		);
	});

	test("low ends a group at a failed tool row", () => {
		const failedLs: TranscriptItem = {
			...ls,
			id: "run-1/9",
			status: "failed",
			exitCode: 1,
		};
		const entries = groupTools([ls, failedLs, pwd], "low");
		expect(entries).toHaveLength(3);
		const [before, failedRow, after] = entries;
		expect(before && "items" in before ? before.items : []).toEqual([ls]);
		expect(failedRow).toEqual(failedLs);
		expect(after && "items" in after ? after.items : []).toEqual([pwd]);
	});

	test("the medium summaries name the eval code and the reasoning lines", () => {
		expect(lineSummary(evalCall)).toBe("Eval · 2 lines of code · Done");
		for (const [code, summary] of [
			["x\n", "Eval · 1 line of code · Done"],
			["x\ny\n", "Eval · 2 lines of code · Done"],
			["", "Eval · 0 lines of code · Done"],
		] as const) {
			expect(lineSummary({ ...evalCall, arguments: { code } })).toBe(summary);
		}
		expect(
			lineSummary({
				id: "r1",
				kind: "reasoning",
				text: "a\nb\nc",
				complete: true,
			}),
		).toBe("Thinking · 3 lines · ctrl+o");
	});

	test("medium and high leave rows ungrouped", () => {
		expect(groupTools(fixture, "medium")).toEqual(fixture);
		expect(groupTools(fixture, "high")).toEqual(fixture);
	});

	test("shows an eval call and its nested calls at each level", () => {
		expect(fixture.map((item) => presentRow(item, "high", false).mode)).toEqual(
			["full", "full", "full", "full", "full"],
		);
		expect(fixture.map((item) => presentRow(item, "medium", false))).toEqual([
			{ mode: "line", tailLines: 0 },
			{ mode: "full", tailLines: 0 },
			{ mode: "tail", tailLines: 10 },
			{ mode: "tail", tailLines: 10 },
			{ mode: "full", tailLines: 0 },
		]);
		expect(fixture.map((item) => presentRow(item, "low", false).mode)).toEqual([
			"hidden",
			"hidden",
			"hidden",
			"hidden",
			"hidden",
		]);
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
