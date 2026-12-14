import hljs from "highlight.js/lib/core";
import { Lexer } from "marked";
import { describe, expect, test, vi } from "vitest";
import {
	createStreamingMarkdown,
	renderMarkdown,
	sanitizeHtml,
} from "#lib/markdown.ts";

function parse(source: string): HTMLElement {
	const root = document.createElement("div");
	root.innerHTML = renderMarkdown(source);
	return root;
}

test.each([
	["한글", "는"],
	["한글", ":"],
	["〈인용〉", "가"],
	["word", "s"],
	["word", ":"],
	["(quote)", "s"],
])("adjacent emphasis %s%s", (text, suffix) => {
	for (const [mark, tag] of [
		["*", "em"],
		["**", "strong"],
	] as const) {
		for (const prefix of ["", "앞"]) {
			const root = parse(prefix + mark + text + mark + suffix);
			expect.soft(root.textContent?.trim()).toBe(prefix + text + suffix);
			expect.soft(root.querySelector(tag)?.textContent).toBe(text);
		}
	}
});

function assertNoActiveContent(root: HTMLElement): void {
	expect(root.querySelector("script, img, svg, iframe")).toBeNull();
	for (const element of Array.from(root.querySelectorAll("*"))) {
		for (const attribute of Array.from(element.attributes)) {
			expect(attribute.name.startsWith("on")).toBe(false);
		}
	}
	for (const link of Array.from(root.querySelectorAll("a[href]"))) {
		expect(link.getAttribute("href")).toMatch(/^(https?:|mailto:)/);
	}
}

describe("sanitising rule", () => {
	test.each([
		["ok <script>alert(1)</script>", "ok"],
		["ok <img src=x onerror=alert(1)>", "ok"],
		["[x](javascript:alert(1))", "x"],
		["ok <svg onload=alert(1)>", "ok"],
		['<a href="data:text/html,x">x</a>', "x"],
		["ok <iframe src=//x>", "ok"],
		["![a](http://x/y.png)", "image: a"],
	])("drops active content from %s and keeps %s", (source, safe) => {
		const root = parse(source);
		assertNoActiveContent(root);
		expect(root.textContent).toContain(safe);
	});

	test("renders fenced go code with highlight classes", () => {
		const root = parse("```go\nfunc main() {}\n```\n");
		const code = root.querySelector("pre > code.hljs");
		expect(code).not.toBeNull();
		expect(code?.querySelector("span.hljs-keyword")).not.toBeNull();
		expect(code?.textContent).toContain("func main() {}");
	});

	test("shifts headings down two levels", () => {
		const root = parse("# T\n");
		expect(root.querySelector("h3")?.textContent).toBe("T");
		expect(root.querySelector("h1")).toBeNull();
	});

	test("gives each safe link a rel and a target", () => {
		const root = parse("[site](https://example.com)\n");
		const link = root.querySelector("a");
		expect(link?.getAttribute("href")).toBe("https://example.com");
		expect(link?.getAttribute("rel")).toBe("noopener noreferrer nofollow");
		expect(link?.getAttribute("target")).toBe("_blank");
		expect(link?.textContent).toBe("site");
	});

	test("shows raw html as escaped text", () => {
		const root = parse("<b>bold</b>\n");
		expect(root.querySelector("b")).toBeNull();
		expect(root.textContent).toContain("<b>bold</b>");
	});
});

describe("sanitiser seam", () => {
	function sanitized(html: string): HTMLElement {
		const root = document.createElement("div");
		root.innerHTML = sanitizeHtml(html);
		return root;
	}

	test.each([
		["<p>ok</p><script>alert(1)</script>", "script"],
		['<p>ok <img src="x" onerror="alert(1)"></p>', "img"],
		['<p>ok <svg onload="alert(1)"></svg></p>', "svg"],
		['<p>ok <iframe src="//x"></iframe></p>', "iframe"],
	])("removes the element of %s and keeps its text", (html, element) => {
		const root = sanitized(html);
		expect(root.querySelector(element)).toBeNull();
		expect(root.textContent).toContain("ok");
	});

	test.each([
		['<p><a href="javascript:alert(1)">ok</a></p>'],
		['<p><a href="data:text/html,x">ok</a></p>'],
	])("drops the unsafe href of %s and keeps the link text", (html) => {
		const link = sanitized(html).querySelector("a");
		expect(link).not.toBeNull();
		expect(link?.hasAttribute("href")).toBe(false);
		expect(link?.textContent).toBe("ok");
	});

	test.each([
		['<span class="hljs-keyword evil">if</span>', "hljs-keyword"],
		['<code class="hljs language-go evil">x</code>', "hljs language-go"],
		['<span class="evil">y</span>', null],
	])("keeps only the highlight classes of %s", (html, kept) => {
		const element = sanitized(html).firstElementChild;
		expect(element?.getAttribute("class")).toBe(kept);
	});
});

describe("streaming work", () => {
	test.each([
		[
			"references",
			"[guide]: https://example.com\n\n",
			"See [guide] for more information.\n\n".repeat(6),
		],
		["paragraph", "", "one line of text\n".repeat(10)],
		["prose", "", "A sentence. Another sentence, with a space. ".repeat(4)],
		[
			"split CRLF",
			"first\r",
			"\nmore text for this paragraph\r\n\r\nanother line\r",
		],
	])(
		"bounds lexer, normalization and sanitizer bytes per frame for %s",
		(_, prefix, delta) => {
			const stream = createStreamingMarkdown();
			let text = prefix;
			for (let frame = 0; frame < 8; frame += 1) {
				text += delta;
				const expected = renderMarkdown(text);
				const lex = vi.spyOn(Lexer.prototype, "lex");
				const parse = vi.spyOn(DOMParser.prototype, "parseFromString");
				const replace = vi.spyOn(RegExp.prototype, Symbol.replace);
				try {
					const actual = stream.render(text, true);
					const normalized = replace.mock.calls
						.filter(([input]) => input.includes("\r"))
						.reduce((sum, [input]) => sum + input.length, 0);
					const lexed = lex.mock.calls.reduce(
						(sum, [input]) => sum + input.length,
						0,
					);
					const sanitized = parse.mock.calls.reduce(
						(sum, [input]) => sum + String(input).length,
						0,
					);
					expect(actual).toBe(expected);
					expect(normalized, "normalized bytes").toBeLessThanOrEqual(
						prefix.length + delta.length,
					);
					expect(lexed, "lexed bytes").toBeLessThanOrEqual(
						prefix.length + delta.length * 2,
					);
					expect(sanitized, "sanitized bytes").toBeLessThan(delta.length * 6);
				} finally {
					replace.mockRestore();
					parse.mockRestore();
					lex.mockRestore();
				}
			}
		},
	);

	test.each([
		["one ", "two ", "three", "  \n", "four", "\n---"],
		["first\r", "\n", "next\r", "\n\r", "\n", "<script>alert(1)</script>"],
		["a sentence.", " Text", "\n1", ". item", "\n2. item"],
		["visit w", "ww.", "example.com", " now"],
		[
			"plain",
			" more",
			" *italic",
			" text*",
			"\n\n[link]",
			"\n\n[link]: https://example.com",
		],
	])("matches a fresh render across changing syntax after %s", (...parts) => {
		const stream = createStreamingMarkdown();
		let text = "";
		for (const part of parts) {
			text += part;
			expect(stream.render(text, true)).toBe(renderMarkdown(text));
		}
	});

	test("a late definition leaves unrelated references and code committed", () => {
		const prefix = "[guide]\n\n[other]\n\n```go\nfunc main() {}\n```\n\ntail";
		const stream = createStreamingMarkdown();
		stream.render(prefix, true);
		const lex = vi.spyOn(Lexer.prototype, "lex");
		const highlight = vi.spyOn(hljs, "highlight");
		try {
			const text = `${prefix}\n\n[guide]: https://example.com`;
			const actual = stream.render(text, true);
			expect(
				lex.mock.calls.some(([source]) => source.includes("[other]")),
			).toBe(false);
			expect(highlight).not.toHaveBeenCalled();
			expect(actual).toBe(renderMarkdown(text));
		} finally {
			lex.mockRestore();
			highlight.mockRestore();
		}
	});
});

describe("diagram fences", () => {
	test.each(["mermaid", "d2", "nomnoml", "svg"])(
		"emits a sanitized placeholder for %s",
		(lang) => {
			const root = parse(`\`\`\`${lang}\na --> b\n\`\`\``);
			const block = root.querySelector("pre.diagram");
			expect(block).not.toBeNull();
			expect(block?.className).toContain(`language-${lang}`);
			expect(block?.textContent?.includes("a --> b")).toBe(true);
		},
	);

	test("keeps other fences as highlighted code", () => {
		const root = parse("```go\nx := 1\n```");
		expect(root.querySelector("pre.diagram")).toBeNull();
		expect(root.querySelector("code.language-go")).not.toBeNull();
	});

	test("memoizes completed blocks during streaming and resolves late reference links", () => {
		const highlightSpy = vi.spyOn(hljs, "highlight");
		try {
			const stream = createStreamingMarkdown();
			const prefix = "# Title\n\n```go\nfunc main() {}\n```\n\n";
			const first = stream.render(`${prefix}Start`, true);
			expect(highlightSpy).toHaveBeenCalledTimes(1);

			const second = stream.render(`${prefix}Start more words`, true);
			expect(highlightSpy).toHaveBeenCalledTimes(1);
			expect(second).toBe(renderMarkdown(`${prefix}Start more words`));
			expect(first).not.toBe(second);

			const withRef = `${prefix}See [guide].\n\n[guide]: https://example.com`;
			expect(stream.render(withRef, false)).toBe(renderMarkdown(withRef));
		} finally {
			highlightSpy.mockRestore();
		}
	});

	test("bounds sanitizer work while streaming text that carries a link definition", () => {
		const parseSpy = vi.spyOn(DOMParser.prototype, "parseFromString");
		try {
			const stream = createStreamingMarkdown();
			const body = Array.from(
				{ length: 12 },
				(_, i) => `line ${i} of the streaming message body`,
			).join("\n\n");
			for (let frame = 0; frame < 8; frame += 1) {
				const text = `${body.slice(0, (body.length * (frame + 1)) / 8)}\n\n[guide]: https://example.com`;
				expect(stream.render(text, true)).toBe(stream.render(text, false));
			}
			const bytes = parseSpy.mock.calls.reduce(
				(total, call) => total + String(call[0]).length,
				0,
			);
			expect(bytes).toBeLessThan(body.length * 4);
		} finally {
			parseSpy.mockRestore();
		}
	});

	test("a changed reference target updates an unchanged committed paragraph", () => {
		const stream = createStreamingMarkdown();
		const prefix = "See [guide].\n\n";
		expect(stream.render(prefix, true)).not.toContain("<a ");
		for (const host of ["example.com", "other.example"]) {
			const frame = `${prefix}[guide]: https://${host}`;
			expect(stream.render(frame, true)).toBe(renderMarkdown(frame));
		}
	});

	test("resolves a reference link committed before its definition arrives", () => {
		const stream = createStreamingMarkdown();
		const first = "Committed paragraph with [guide].\n\n";
		expect(stream.render(first, true)).not.toContain("<a ");
		const second = `${first}Tail text.\n\n[guide]: https://example.com`;
		expect(stream.render(second, true)).toBe(renderMarkdown(second));
		expect(stream.render(second, false)).toBe(renderMarkdown(second));
	});
});
