import { expect, test } from "vitest";
import { createStreamingMarkdown } from "./markdown";

test("streaming markdown revokes a committed reference when its replacement scheme is disallowed and restores a permitted target", () => {
	const stream = createStreamingMarkdown();
	const root = document.createElement("div");
	const prefix = "Read [guide].\n\nTail.\n\n[guide]: ";
	for (const [target, expected] of [
		["https://example.org", "https://example.org"],
		["file:///guide", null],
		["mailto:guide@example.org", "mailto:guide@example.org"],
	] as const) {
		root.innerHTML = stream.render(prefix + target, true);
		expect(root.textContent).toContain("Read guide.");
		expect(root.querySelector("a[href]")?.getAttribute("href") ?? null).toBe(
			expected,
		);
	}
});
