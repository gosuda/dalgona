import { cleanup, render } from "@testing-library/svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import Markdown from "#lib/components/Markdown.svelte";

const failure = vi.hoisted(() => ({ message: null as string | null }));
const calls = vi.hoisted(() => ({
	rendered: [] as Array<{ lang: string; source: string }>,
}));

vi.mock("#lib/diagrams.ts", async (importOriginal) => {
	const real = await importOriginal<typeof import("#lib/diagrams.ts")>();
	return {
		...real,
		renderDiagram: (lang: string, source: string): Promise<string> => {
			calls.rendered.push({ lang, source });
			return failure.message === null
				? real.renderDiagram(lang, source)
				: Promise.reject(new Error(failure.message));
		},
	};
});

afterEach(() => {
	cleanup();
	failure.message = null;
	calls.rendered = [];
});

function fence(lang: string, source: string): string {
	return [`\`\`\`${lang}`, source, "```"].join("\n");
}

describe("diagram fences in a message", () => {
	test("an svg fence becomes a sanitized figure in place of its source block", async () => {
		const source =
			'<svg viewBox="0 0 4 4"><rect width="4" height="4" onclick="alert(2)"></rect><script>alert(1)</script></svg>';
		const { container } = render(Markdown, {
			props: { text: fence("svg", source), streaming: false },
		});
		expect(container.querySelector("pre.diagram.language-svg")).not.toBeNull();
		await vi.waitFor(() => {
			expect(container.querySelector("div.diagram-rendered")).not.toBeNull();
		});
		const figure = container.querySelector("div.diagram-rendered");
		expect(figure?.classList.contains("diagram")).toBe(true);
		expect(figure?.querySelector("svg rect")?.getAttribute("width")).toBe("4");
		expect(figure?.querySelector("script")).toBeNull();
		expect(figure?.querySelector("[onclick]")).toBeNull();
		expect(container.querySelector("pre.diagram")).toBeNull();
		expect(container.querySelector(".diagram-error")).toBeNull();
	});

	test.each(["mermaid", "d2", "nomnoml", "svg"])(
		"a failed %s render marks the block diagram-error and keeps the source text",
		async (lang) => {
			failure.message = "boom";
			const { container } = render(Markdown, {
				props: { text: fence(lang, "a --> b"), streaming: false },
			});
			await vi.waitFor(() => {
				expect(container.querySelector("pre.diagram-error")).not.toBeNull();
			});
			const block = container.querySelector<HTMLElement>("pre.diagram-error");
			expect(block?.classList.contains(`language-${lang}`)).toBe(true);
			expect(block?.textContent?.trim()).toBe("a --> b");
			expect(block?.title).toBe(
				"Unable to render the diagram: boom. Open the source to read it.",
			);
			expect(container.querySelector(".diagram-rendered")).toBeNull();
		},
	);

	test("skips diagram rendering while a diagram fence is unclosed and streaming", async () => {
		const { container, rerender } = render(Markdown, {
			props: {
				text: "```svg\n<svg><rect width='4' height='4'/></svg>\n",
				streaming: true,
			},
		});
		expect(
			container.querySelector("pre.diagram.diagram-pending.language-svg"),
		).not.toBeNull();
		await Promise.resolve();
		expect(calls.rendered).toEqual([]);

		await rerender({
			text: fence("svg", "<svg><rect width='4' height='4'/></svg>"),
			streaming: true,
		});
		await vi.waitFor(() => {
			expect(container.querySelector("div.diagram-rendered")).not.toBeNull();
		});
		expect(calls.rendered).toHaveLength(1);
	});
});
