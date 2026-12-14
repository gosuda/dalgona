import { describe, expect, test } from "vitest";
import {
	approvalText,
	distinctLines,
	exposed,
	projectBlock,
	projectLine,
} from "#lib/text/display.ts";

for (const hex of [
	"001B",
	"007F",
	"0085",
	"200B",
	"200E",
	"202E",
	"2066",
	"2069",
	"FEFF",
]) {
	test(`approval exposes U+${hex} in the command`, () => {
		const control = String.fromCodePoint(Number.parseInt(hex, 16));
		expect(approvalText(`echo ${control}tail`)).toBe(`echo <U+${hex}>tail`);
	});
}

describe("text display", () => {
	test("a line turns breaks and tabs into spaces and keeps controls for the marks", () => {
		const cases: [string, string][] = [
			["  a\tb\nc  ", "a b c"],
			["a\r\nb", "a b"],
			["a\u2028b\u0085c", "a b c"],
			["A\u202eB\u202cC", "A\u202eB\u202cC"],
			["\u0000\u007f\u009b", "\u0000\u007f\u009b"],
			["\u{F0001}\ufdd0\ufffd", "\u{F0001}\ufdd0\ufffd"],
			["e\u0301 \u1100\u1161", "e\u0301 \u1100\u1161"],
			["\u3000x\u3000", "x"],
		];
		for (const [text, want] of cases) expect(projectLine(text)).toBe(want);
	});

	test("a line drops each complete escape sequence and keeps the ESC of an incomplete one", () => {
		const cases: [string, string][] = [
			["\u001b[31mred\u001b[0m", "red"],
			["\u001b[1mBold", "Bold"],
			["\u001b]0;title\u0007x", "x"],
			["\u001b\ud55c", "\u001b\ud55c"],
			["\u001b]0;title text", "\u001b]0;title text"],
			["\u001b[1\ud55c", "\u001b[1\ud55c"],
			["\u001bPq\u001b[1mtext\u001b\\", "\u001bPqtext"],
			["\u001b]\ud55c\u0007x", "\u001b]\ud55c\u0007x"],
			["\u001bPab\u0007\u001b\\x", "\u001bPab\u0007x"],
		];
		for (const [text, want] of cases) {
			expect(projectLine(text), JSON.stringify(text)).toBe(want);
		}
	});

	test("a block keeps lines, expands tabs, and drops leading blank lines", () => {
		expect(projectBlock("\n \n\tcode\r\n\u001b[1mnext\u2028end  ")).toBe(
			"    code\nnext\nend",
		);
	});

	test("an exposed label escapes every scalar but printable ASCII", () => {
		expect(exposed("Yes\u200b")).toBe("Yes<U+200B>");
		expect(exposed("<U+00E9>")).toBe("<U+003C>U+00E9>");
		expect(exposed("a b\u00e9")).toBe("a<U+0020>b<U+00E9>");
		expect(exposed("\u{1F468}\u200d")).toBe("<U+1F468><U+200D>");
	});

	test("labels that differ only in hidden scalars show their escapes", () => {
		expect(
			distinctLines([
				"Yes",
				"Yes\u200b",
				"No",
				" No ",
				"Maybe",
				"\u001b[1mMaybe",
				"Go",
				"Go\u202e",
			]),
		).toEqual([
			"Yes",
			"Yes<U+200B>",
			"No",
			"<U+0020>No<U+0020>",
			"Maybe",
			"<U+001B>[1mMaybe",
			"Go",
			"Go<U+202E>",
		]);
		expect(distinctLines(["Same", "Same"])).toEqual(["Same", "Same"]);
		expect(distinctLines(["Stop\u0001", "Stop"])).toEqual([
			"Stop\u0001",
			"Stop",
		]);
	});
});
