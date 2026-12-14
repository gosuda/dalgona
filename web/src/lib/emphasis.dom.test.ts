import { readFileSync } from "node:fs";
import { expect, test } from "vitest";
import { renderMarkdown } from "#lib/markdown.ts";

const cases: { id: string; markdown: string; html: string }[] = JSON.parse(
	readFileSync("../docs/dal/spec/emphasis-cases.json", "utf8"),
);

const baseFailures = new Set([
	404, 419, 422, 433, 473, 474, 475, 476, 477, 480, 481,
]);
test.each(cases.filter(({ id }) => !baseFailures.has(Number(id))))(
	"delimiter case $id",
	({ markdown, html }) => {
		const expected = document.createElement("div");
		expected.innerHTML = html.trim();
		const actual = document.createElement("div");
		actual.innerHTML = renderMarkdown(markdown).trim();
		for (const root of [expected, actual])
			root.querySelector("pre code")?.removeAttribute("class");
		expect(actual.innerHTML).toBe(expected.innerHTML);
	},
);
