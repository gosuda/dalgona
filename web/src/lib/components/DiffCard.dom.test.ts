import "../../app.css";
import { cleanup, fireEvent, render } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, assert, describe, expect, test } from "vitest";
import DiffCard from "#lib/components/DiffCard.svelte";
import type { FileChange } from "#lib/types.ts";

afterEach(cleanup);

function lineTexts(container: HTMLElement): readonly string[] {
	return Array.from(
		container.querySelectorAll("pre.diff > .line"),
		(line) => line.textContent ?? "",
	);
}

function numbers(line: Element | undefined): readonly string[] {
	return Array.from(
		line?.querySelectorAll(".number") ?? [],
		(cell) => cell.getAttribute("data-number") ?? "",
	);
}

describe("diff card", () => {
	test("no quote buttons without onQuote", async () => {
		const change: FileChange = {
			path: "a.ts",
			kind: "update",
			diff: "@@ -2 +3 @@\n-old\n+new",
			diffOmitted: false,
		};
		const { container, rerender } = render(DiffCard, {
			props: { change, open: true },
		});
		const buttons = () => container.querySelectorAll("button[data-number]");
		expect(buttons()).toHaveLength(0);
		await rerender({ view: "split" });
		expect(buttons()).toHaveLength(0);
		const quotes: string[] = [];
		await rerender({ onQuote: (text: string) => quotes.push(text) });
		expect(buttons()).toHaveLength(2);
	});

	test.each(["unified", "split"] as const)(
		"%s quotes follow the anchor column through edits but not across hunks",
		async (view) => {
			const change: FileChange = {
				path: "a.ts",
				kind: "update",
				diff: "@@ -10,3 +21,3 @@\n keep\n-old\n+new\n tail\n@@ -13 +24 @@\n next",
				diffOmitted: false,
			};
			const quotes: string[] = [];
			const onQuote = (text: string) => quotes.push(text);
			const { container } = render(DiffCard, {
				props: { change, open: true, view, onQuote },
			});
			const insert = () => container.querySelector("button:not([data-number])");
			function line(n: number) {
				const button = container.querySelector(`button[data-number="${n}"]`);
				assert.isNotNull(button);
				return button;
			}

			for (const [anchor, end, range, body] of [
				[10, null, "10-10 (old)", " keep"],
				[21, null, "21-21 (new)", " keep"],
				[12, 21, "10-12 (old)", " keep\n-old\n tail"],
				[23, 10, "21-23 (new)", " keep\n+new\n tail"],
			] as const) {
				await fireEvent.click(line(anchor));
				if (end !== null) await fireEvent.click(line(end), { shiftKey: true });
				const button = insert();
				assert.isNotNull(button);
				await fireEvent.click(button);
				const quote = quotes.pop();
				expect(quote).toContain(`:${range}\n`);
				expect(quote).toContain(`\n${body}\n`);
			}

			await fireEvent.click(line(12));
			await fireEvent.click(line(13), { shiftKey: true });
			expect(insert()).toBeNull();
		},
	);

	test("shows counts as text and marks lines with ins and del", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		expect(container.querySelector("summary")?.textContent).toContain("+1 −1");
		expect(container.querySelector("ins")?.textContent).toBe("+new");
		expect(container.querySelector("del")?.textContent).toBe("-old");
		expect(container.querySelector(".hunk")?.textContent).toBe("@@ -1 +1 @@");
	});

	test("says when the server omitted the diff", () => {
		const change: FileChange = {
			path: "big.bin",
			kind: "update",
			diff: "",
			diffOmitted: true,
		};
		const { container } = render(DiffCard, {
			props: { change, open: false },
		});
		expect(container.textContent).toContain("Diff not shown.");
		expect(container.querySelector("pre")).toBeNull();
	});

	test("shows the added count alone when the server sends no deletions", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "add",
			diff: "@@ -0,0 +1 @@\n+new\n",
			additions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		expect(container.querySelector(".counts")?.textContent).toBe("+1");
	});

	test("shows 24 of 25 diff lines and says that one line is hidden", () => {
		const body = Array.from({ length: 24 }, (_, index) => `+line ${index + 1}`);
		const change: FileChange = {
			path: "long.txt",
			kind: "add",
			diff: `@@ -0,0 +1,24 @@\n${body.join("\n")}\n`,
			additions: 24,
			deletions: 0,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		const rows = lineTexts(container);
		expect(rows).toHaveLength(25);
		expect(rows[0]).toBe("@@ -0,0 +1,24 @@");
		expect(rows[24]).toBe("… 1 more line");
	});

	test("shows old and new numbers from the hunk header beside each sign", () => {
		const change: FileChange = {
			path: "a.go",
			kind: "update",
			diff: "--- a/a.go\n+++ b/a.go\n@@ -8,3 +8,3 @@\n keep\n-old\n+new\n tail\n\\ No newline at end of file\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		const lines = Array.from(container.querySelectorAll("pre.diff > .line"));
		expect(lineTexts(container)).toEqual([
			"--- a/a.go",
			"+++ b/a.go",
			"@@ -8,3 +8,3 @@",
			" keep",
			"-old",
			"+new",
			" tail",
			"\\ No newline at end of file",
		]);
		expect(lines.map(numbers)).toEqual([
			[],
			[],
			[],
			["8", "8"],
			["9", ""],
			["", "9"],
			["10", "10"],
			["", ""],
		]);
		expect(lines[4]?.querySelector(".sign")?.textContent).toBe("-");
		expect(lines[5]?.querySelector("ins .code")?.textContent).toBe("new");
		const diff = container.querySelector("pre.diff") as HTMLElement;
		expect(diff.classList.contains("numbered")).toBe(true);
		expect(diff.style.getPropertyValue("--diff-digits")).toBe("2");
	});

	test("shows no number columns when no hunk header can be read", () => {
		const change: FileChange = {
			path: "a.txt",
			kind: "update",
			diff: "@@\n-old\n+new\n",
			diffOmitted: false,
		};
		const { container } = render(DiffCard, { props: { change, open: true } });
		expect(container.querySelector("pre.diff.numbered")).toBeNull();
		expect(container.querySelectorAll(".number")).toHaveLength(0);
		expect(lineTexts(container)).toEqual(["@@", "-old", "+new"]);
	});

	test("renders side-by-side split rows without an inner scroll container", () => {
		const change: FileChange = {
			path: "a.go",
			kind: "update",
			diff: "@@ -4,2 +4,2 @@\n keep\n-old\n+new\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, {
			props: { change, open: true, view: "split" },
		});
		const diff = container.querySelector("pre.diff.split");
		expect(diff).not.toBeNull();
		const splitRows = container.querySelectorAll(".split-row");
		expect(splitRows).toHaveLength(2);
		expect(splitRows[1]?.querySelector("del .code")?.textContent).toBe("old");
		expect(splitRows[1]?.querySelector("ins .code")?.textContent).toBe("new");
		const style = getComputedStyle(diff as Element);
		expect(style.overflowX).toBe("visible");
		expect(style.overflowY).toBe("visible");
	});

	test("defers rendering diff body until disclosure opens", async () => {
		const change: FileChange = {
			path: "lazy.ts",
			kind: "update",
			diff: "@@ -1 +1 @@\n-before\n+after\n",
			additions: 1,
			deletions: 1,
			diffOmitted: false,
		};
		const { container } = render(DiffCard, {
			props: { change, open: false },
		});
		const details = container.querySelector("details");
		expect(details?.open).toBe(false);
		expect(container.querySelector("pre.diff")).toBeNull();
		const summary = container.querySelector("summary");
		summary?.click();
		await tick();
		expect(details?.open).toBe(true);
		expect(lineTexts(container)).toEqual(["@@ -1 +1 @@", "-before", "+after"]);
	});
});
