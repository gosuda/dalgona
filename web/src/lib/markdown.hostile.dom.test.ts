import { Lexer } from "marked";
import { describe, expect, test, vi } from "vitest";
import { createStreamingMarkdown, renderMarkdown } from "#lib/markdown.ts";

const ALLOWED_TAGS = new Set([
	"P",
	"BR",
	"HR",
	"H3",
	"H4",
	"H5",
	"H6",
	"STRONG",
	"EM",
	"DEL",
	"CODE",
	"PRE",
	"BLOCKQUOTE",
	"UL",
	"OL",
	"LI",
	"A",
	"TABLE",
	"THEAD",
	"TBODY",
	"TR",
	"TH",
	"TD",
	"SPAN",
]);
const ALLOWED_ATTRS = new Set([
	"href",
	"title",
	"class",
	"start",
	"align",
	"rel",
	"target",
]);

function dom(html: string): HTMLElement {
	const root = document.createElement("div");
	root.innerHTML = html;
	return root;
}

function assertInert(root: HTMLElement): void {
	for (const el of Array.from(root.querySelectorAll("*"))) {
		expect(ALLOWED_TAGS.has(el.tagName), `tag ${el.tagName}`).toBe(true);
		for (const attr of Array.from(el.attributes)) {
			expect(ALLOWED_ATTRS.has(attr.name), `attr ${attr.name}`).toBe(true);
		}
	}
	for (const a of Array.from(root.querySelectorAll("a"))) {
		if (a.hasAttribute("href")) {
			expect(a.getAttribute("href")).toMatch(/^(https?:|mailto:)/i);
		}
		expect(a.getAttribute("target")).toBe("_blank");
		expect(a.getAttribute("rel")).toBe("noopener noreferrer nofollow");
	}
}

function render(source: string): HTMLElement {
	const root = dom(renderMarkdown(source));
	assertInert(root);
	return root;
}

const hostileLinks = [
	"javascript:alert(1)",
	"JaVaScRiPt:alert(1)",
	" javascript:alert(1)",
	"java\tscript:alert(1)",
	"java&#x0A;script:alert(1)",
	"&#106;avascript:alert(1)",
	"data:text/html,<script>alert(1)</script>",
	"vbscript:msgbox(1)",
	"//evil.example",
	"\u0001javascript:alert(1)",
	"file:///etc/passwd",
	"blob:https://x/y",
];

describe("hostile links", () => {
	test.each(hostileLinks)(
		"inline link %j never becomes an executable href",
		(href) => {
			const root = render(
				`[click](<${href}>) and [ref][r]\n\n[r]: ${href}\n\n<${href}>`,
			);
			for (const a of Array.from(root.querySelectorAll("a"))) {
				expect(a.getAttribute("href")).toMatch(/^(https?:|mailto:)/i);
			}
		},
	);

	test("quote in href cannot break out into an attribute", () => {
		const root = render(
			'[x](https://a.example/" onmouseover="alert(1) "t" onclick="x")',
		);
		expect(root.querySelector("[onmouseover], [onclick]")).toBeNull();
	});

	test("quote in title cannot break out into an attribute", () => {
		const root = render(
			'[x](https://a.example "t\\" onmouseover=\\"alert(1)")',
		);
		expect(root.querySelector("[onmouseover]")).toBeNull();
	});
});

describe("hostile raw html", () => {
	const payloads = [
		"<script>alert(1)</script>",
		"<img src=x onerror=alert(1)>",
		"<svg><script>alert(1)</script></svg>",
		"<svg onload=alert(1)>",
		"<style>*{background:url(javascript:alert(1))}</style>",
		'<p style="background:url(//e)">x</p>',
		"<iframe src=javascript:alert(1)></iframe>",
		"<a href=javascript:alert(1)>x</a>",
		"<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>",
		'<noscript><p title="</noscript><img src=x onerror=alert(1)>">',
		"<form action=javascript:alert(1)><button>x</button></form>",
		"<base href=javascript:alert(1)>",
		"<meta http-equiv=refresh content='0;url=javascript:alert(1)'>",
		"<object data=javascript:alert(1)>",
		"<details open ontoggle=alert(1)>",
		"<!--><script>alert(1)</script>-->",
		"<![CDATA[<script>alert(1)</script>]]>",
		"<p/onclick=alert(1)>x",
	];
	test.each(payloads)("payload %j yields no active node", (payload) => {
		for (const wrap of [
			payload,
			`> ${payload}`,
			`- ${payload}`,
			`| a |\n|---|\n| ${payload} |`,
			`**${payload}**`,
			`\`\`\`html\n${payload}\n\`\`\``,
		]) {
			render(wrap);
		}
	});

	test("code fence language cannot inject attributes or classes", () => {
		const root = render(
			'```x" onmouseover="alert(1) language-"><script>alert(1)</script>\ncode\n```',
		);
		expect(root.querySelector("script, [onmouseover]")).toBeNull();
		for (const el of Array.from(root.querySelectorAll("[class]"))) {
			for (const name of (el.getAttribute("class") ?? "").split(/\s+/)) {
				expect(name).toMatch(
					/^(hljs(-[a-z]+)*|language-[a-z0-9+#-]+|md-image|diagram(-rendered|-error|-pending)?)$/,
				);
			}
		}
	});

	test("image syntax never produces an img element", () => {
		const root = render(
			'![x" onerror="alert(1)](https://e.example/a.png "t")\n\n![a](javascript:alert(1))',
		);
		expect(root.querySelector("img")).toBeNull();
	});

	test("rendered text keeps hostile html visible as text", () => {
		const root = render("<script>alert(1)</script>");
		expect(root.textContent).toContain("alert(1)");
	});
});

describe("hostile unicode and control bytes", () => {
	const samples = [
		"\u202e<script>alert(1)</script>\u202c",
		"\ud800 lone surrogate [a](javascript:alert(1))",
		"\u0000<img src=x onerror=alert(1)>",
		"a\u200b<\u200bscript>alert(1)</script>",
		`e${"\u0301".repeat(20000)}<script>alert(1)</script>`,
		"\u001b[31m<img src=x onerror=alert(1)>\u001b[0m",
		"\ufeff[x](\u2028javascript:alert(1))",
	];
	test.each(samples)("sample %#", (s) => {
		render(s);
		render(`# ${s}\n\n> ${s}\n\n1. ${s}`);
	});
});

function xorshift(seed: number): () => number {
	let x = seed;
	return () => {
		x ^= x << 13;
		x ^= x >>> 17;
		x ^= x << 5;
		return (x >>> 0) / 4294967296;
	};
}

describe("generated soup", () => {
	const atoms = [
		"<",
		">",
		"<script>",
		"</script>",
		"<img src=x onerror=a()>",
		"[",
		"]",
		"(",
		")",
		"](javascript:a())",
		"](https://ok.example)",
		"`",
		"```",
		"~~~",
		"*",
		"**",
		"_",
		"#",
		"> ",
		"- ",
		"1. ",
		"|",
		"---",
		"\n",
		"\n\n",
		"&lt;",
		"&#60;",
		'"',
		"'",
		" onload=",
		"<svg>",
		"<style>",
		'<a href="javascript:x">',
		"![",
		"<!--",
		"-->",
		"\\",
	];
	const rnd = xorshift(0x9e3779b9);
	for (let i = 0; i < 400; i += 1) {
		let source = "";
		const n = 5 + Math.floor(rnd() * 60);
		for (let j = 0; j < n; j += 1)
			source += atoms[Math.floor(rnd() * atoms.length)];
		const cut = Math.floor(rnd() * source.length);
		test(`random concatenations stay inert: case ${i}, split ${cut}`, () => {
			render(source);
			const streaming = createStreamingMarkdown();
			expect(render("# Test").querySelector("h3")?.textContent).toBe("Test");
			assertInert(dom(streaming.render(source.slice(0, cut), true)));
			assertInert(dom(streaming.render(source, false)));
		});
	}
});

describe("bounded rendering time", () => {
	const budgetMs = 3000;
	function timed(source: string): void {
		const start = performance.now();
		const html = renderMarkdown(source);
		const elapsed = performance.now() - start;
		assertInert(dom(html));
		expect(elapsed).toBeLessThan(budgetMs);
	}
	test("parser failures show literal text and do not poison the stream", () => {
		const stream = createStreamingMarkdown();
		const source = "<img src=x> & **text**";
		const lex = vi.spyOn(Lexer.prototype, "lex").mockImplementation(() => {
			throw new RangeError("parser exhausted");
		});
		try {
			for (const html of [
				renderMarkdown(source),
				stream.render(source, true),
			]) {
				const root = dom(html);
				assertInert(root);
				expect(root.textContent).toBe(source);
			}
		} finally {
			lex.mockRestore();
		}
		expect(stream.render("**next**", false)).toContain("<strong>next</strong>");
	});
	test("moderate blockquote nesting", () => timed(`${"> ".repeat(200)}x`));
	test("deep blockquote nesting must not throw RangeError", () =>
		timed(`${"> ".repeat(5000)}x`));
	test("unclosed raw block leaves no foreign element after sanitising", () => {
		const html = renderMarkdown(
			"[|**<svg><<script>#<`></script>&#60;---</script>\n`<img src=x onerror=a()>)''|<svg><sv",
		);
		assertInert(dom(html));
		expect(dom(html).textContent).toContain("<sv");
	});
	test("only the over-nested block loses formatting", () => {
		const bad = `${"> ".repeat(33)}tail`;
		const source = `**before**\n\n${bad}\n\n**after**`;
		for (const html of [
			renderMarkdown(source),
			createStreamingMarkdown().render(source, true),
		]) {
			const root = dom(html);
			expect(root.querySelector("pre")?.textContent).toBe(bad);
			expect(
				Array.from(root.querySelectorAll("strong"), (node) => node.textContent),
			).toEqual(["before", "after"]);
		}
	});
	test("fallback preserves fenced neighbors at every stream split", () => {
		const code = "const a = 1;\n\n**literal**";
		const fence = `\`\`\`js\n${code}\n\`\`\``;
		const bad = `${">".repeat(33)}tail`;
		for (const source of [
			`${fence}\n\n${bad}`,
			`${fence}\r\n\r\n${">\t".repeat(16)}> tail\r\n\r\n**after**`,
			`${bad}\n \t\n${fence}`,
			`**start**\n${bad}\nlazy\n\n${fence}`,
		]) {
			const html = renderMarkdown(source);
			expect(dom(html).querySelector("code.language-js")?.textContent).toBe(
				code,
			);
			expect(html).toContain(renderMarkdown(fence));
			for (let cut = 0; cut <= source.length; cut++) {
				const stream = createStreamingMarkdown();
				stream.render(source.slice(0, cut), true);
				expect(stream.render(source, true), `cut ${cut}`).toBe(html);
				expect(stream.render(source, false)).toBe(html);
			}
		}
	});
	test("marker whitespace counts through lazy continuations at levels 32 and 33", () => {
		const attacks = [`${">\t".repeat(16)}> tail`, `   ${">".repeat(32)} tail`];
		for (const marker of [">", "-", "+", "*", "1.", "999999999)"]) {
			for (const prefix of [
				`${marker}\t`.repeat(10),
				`${marker}  `.repeat(15),
			]) {
				const safe = `${prefix}>> tail`;
				expect(dom(renderMarkdown(safe)).querySelector("pre")).toBeNull();
				attacks.push(`${prefix}>>> tail\nlazy`);
			}
		}
		for (const source of attacks) {
			for (const html of [
				renderMarkdown(source),
				createStreamingMarkdown().render(source, true),
			]) {
				expect(dom(html).querySelector("pre")?.textContent).toBe(source);
			}
		}
	});
	test("code contents cannot trigger nesting fallback", () => {
		const bad = `${">".repeat(33)}tail`;
		for (const source of [
			`~~~~\n~~~\n${bad}\n~~~~`,
			`\`\`\`\n\n${bad}`,
			`    ${bad}`,
			`\t${bad}`,
			`> \`\`\`\n> ${bad}\n> \`\`\``,
			`- ~~~\n  ${bad}\n  ~~~`,
			`>     ${bad}`,
		]) {
			for (const html of [
				renderMarkdown(source),
				createStreamingMarkdown().render(source, true),
			]) {
				expect(dom(html).querySelector("pre code")?.textContent).toContain(bad);
			}
		}
	});
	test("deep list nesting", () => {
		let s = "";
		for (let i = 0; i < 300; i += 1) s += `${"  ".repeat(i)}- x\n`;
		timed(s);
		expect(dom(renderMarkdown(s)).textContent === s).toBe(true);
	});
	test.each([">", "- ", "1. ", "> - "])(
		"preserves excessive %s nesting in linear time",
		(marker) => {
			const stream = createStreamingMarkdown();
			for (const depth of [33, 100, 500, 2000, 5000, 20000]) {
				const source = `${marker.repeat(depth)}<b>&tail`;
				const start = performance.now();
				const html = [
					renderMarkdown(source),
					stream.render(source, true),
					stream.render(source, false),
				];
				expect(performance.now() - start).toBeLessThan(
					250 + source.length / 100,
				);
				for (const fragment of html) {
					const root = dom(fragment);
					assertInert(root);
					expect(root.textContent === source).toBe(true);
				}
			}
		},
	);
	test("deep emphasis and bracket nesting", () => {
		timed(`${"*a ".repeat(20000)}`);
		timed(`${"[".repeat(20000)}x${"]".repeat(20000)}`);
		timed(`${"[a](".repeat(5000)}`);
		timed(`${"_a ".repeat(20000)}`);
	});
	test("very long single line", () => timed("a".repeat(2_000_000)));
	test("long unterminated constructs", () => {
		timed(`\`${"a".repeat(500000)}`);
		timed(`<${"a".repeat(500000)}`);
		timed(`[${"a".repeat(500000)}`);
		timed(`${"<!--".repeat(50000)}`);
	});
	test("wide table", () => {
		const cols = 2000;
		timed(
			`${"|a".repeat(cols)}|\n${"|-".repeat(cols)}|\n${"|b".repeat(cols)}|`,
		);
	});
	test("many reference definitions", () => {
		let s = "";
		for (let i = 0; i < 20000; i += 1) s += `[r${i}]: https://e.example/${i}\n`;
		timed(`${s}[r5]`);
	});
	test("streaming repeated growth stays bounded", () => {
		const streaming = createStreamingMarkdown();
		let text = "";
		let elapsed = 0;
		for (let i = 0; i < 400; i += 1) {
			text += `line ${i} with **bold** and [l](https://e.example)\n\n`;
			const start = performance.now();
			const html = streaming.render(text, true);
			elapsed += performance.now() - start;
			if (i % 50 === 0) assertInert(dom(html));
		}
		expect(elapsed).toBeLessThan(budgetMs);
	});
});
