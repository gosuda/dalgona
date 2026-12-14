import DOMPurify, { type Config, type DOMPurify as Purifier } from "dompurify";
import hljs from "highlight.js/lib/core";
import bash from "highlight.js/lib/languages/bash";
import css from "highlight.js/lib/languages/css";
import diff from "highlight.js/lib/languages/diff";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import go from "highlight.js/lib/languages/go";
import ini from "highlight.js/lib/languages/ini";
import javascript from "highlight.js/lib/languages/javascript";
import json from "highlight.js/lib/languages/json";
import markdownLanguage from "highlight.js/lib/languages/markdown";
import python from "highlight.js/lib/languages/python";
import rust from "highlight.js/lib/languages/rust";
import sql from "highlight.js/lib/languages/sql";
import typescript from "highlight.js/lib/languages/typescript";
import xml from "highlight.js/lib/languages/xml";
import yaml from "highlight.js/lib/languages/yaml";
import {
	type Links,
	Marked,
	type RendererObject,
	type Token,
	Tokenizer,
} from "marked";
import { isDiagramLang } from "#lib/diagrams.ts";

hljs.registerLanguage("bash", bash);
hljs.registerLanguage("css", css);
hljs.registerLanguage("diff", diff);
hljs.registerLanguage("dockerfile", dockerfile);
hljs.registerLanguage("go", go);
hljs.registerLanguage("ini", ini);
hljs.registerLanguage("javascript", javascript);
hljs.registerLanguage("json", json);
hljs.registerLanguage("markdown", markdownLanguage);
hljs.registerLanguage("python", python);
hljs.registerLanguage("rust", rust);
hljs.registerLanguage("sql", sql);
hljs.registerLanguage("typescript", typescript);
hljs.registerLanguage("xml", xml);
hljs.registerLanguage("yaml", yaml);
hljs.registerAliases(["sh", "shell"], { languageName: "bash" });
hljs.registerAliases(["toml"], { languageName: "ini" });
hljs.registerAliases(["html"], { languageName: "xml" });
hljs.registerAliases(["ts"], { languageName: "typescript" });
hljs.registerAliases(["js"], { languageName: "javascript" });

const SAFE_LINK = /^(?:https?:|mailto:)/i;
const SAFE_CLASS =
	/^(hljs(-[a-z]+)*|language-[a-z0-9+#-]+|md-image|diagram(-rendered|-error|-pending)?)$/;

let renderPendingDiagrams = false;

function isClosedCodeFence(raw: string): boolean {
	const open = raw.match(/^[ \t]{0,3}(`{3,}|~{3,})[^\n]*(?:\n|$)/);
	if (!open) return true;
	const fence = open[1] ?? "";
	if (fence === "" || !raw.includes("\n")) return false;
	const rest = raw.slice(open[0].length);
	const closePattern = new RegExp(
		`(?:^|\\n)[ \\t]{0,3}${fence[0]}{${fence.length},}[ \\t]*\\r?\\n?$`,
	);
	return closePattern.test(rest);
}

function escapeHtml(text: string): string {
	return text
		.replaceAll("&", "&amp;")
		.replaceAll("<", "&lt;")
		.replaceAll(">", "&gt;")
		.replaceAll('"', "&quot;")
		.replaceAll("'", "&#39;");
}

const renderer: RendererObject = {
	heading({ tokens, depth }) {
		const level = Math.min(depth + 2, 6);
		return `<h${level}>${this.parser.parseInline(tokens)}</h${level}>\n`;
	},
	code({ text, lang, raw }) {
		const name = (lang ?? "").trim().split(/\s+/, 1)[0]?.toLowerCase() ?? "";
		if (isDiagramLang(name)) {
			const pendingClass =
				renderPendingDiagrams && !isClosedCodeFence(raw)
					? " diagram-pending"
					: "";
			return `<pre class="diagram${pendingClass} language-${escapeHtml(name)}"><code>${escapeHtml(text)}</code></pre>\n`;
		}
		const highlighted = name && hljs.getLanguage(name);
		const body = highlighted
			? hljs.highlight(text, { language: name, ignoreIllegals: true }).value
			: escapeHtml(text);
		const classes = name ? `hljs language-${escapeHtml(name)}` : "hljs";
		return `<pre><code class="${classes}">${body}</code></pre>\n`;
	},
	html({ text }) {
		return escapeHtml(text);
	},
	text(token) {
		return "escaped" in token && token.escaped ? escapeHtml(token.text) : false;
	},
	link({ href, title, tokens }) {
		const label = this.parser.parseInline(tokens);
		if (!SAFE_LINK.test(href)) return label;
		const titleAttr = title ? ` title="${escapeHtml(title)}"` : "";
		return `<a href="${escapeHtml(href)}"${titleAttr}>${label}</a>`;
	},
	image({ text }) {
		return `<span class="md-image">image: ${escapeHtml(text)}</span>`;
	},
};

const cjk =
	/[\p{Script=Hangul}\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Bopomofo}\u3000-\u303f\uff01-\uffef]/u;
const openingCJK = new RegExp(String.raw`^\*+${cjk.source}`, "u");
const closingPunctuation = new RegExp(
	String.raw`(?![*_~])[\p{P}\p{S}](?=\*+${cjk.source})|${cjk.source}(?=\*+)`,
	"gu",
);
const markdown = new Marked({
	gfm: true,
	breaks: false,
	renderer,
	tokenizer: {
		emStrong(source, masked, previous) {
			if (
				!source.startsWith("*") ||
				!previous ||
				previous === "*" ||
				(!cjk.test(previous) && !openingCJK.test(source))
			)
				return false;
			return Tokenizer.prototype.emStrong.call(this, source, masked, "");
		},
		del(source, _masked, previous) {
			if (
				previous === "~" ||
				!source.startsWith("~~") ||
				source.startsWith("~~~")
			)
				return undefined;
			return false;
		},
	},
	hooks: {
		emStrongMask(source) {
			return source.replace(closingPunctuation, (char) =>
				"x".repeat(char.length),
			);
		},
	},
});

const sanitizeConfig: Config = {
	ALLOWED_TAGS: [
		"p",
		"br",
		"hr",
		"h3",
		"h4",
		"h5",
		"h6",
		"strong",
		"em",
		"del",
		"code",
		"pre",
		"blockquote",
		"ul",
		"ol",
		"li",
		"a",
		"table",
		"thead",
		"tbody",
		"tr",
		"th",
		"td",
		"span",
	],
	ALLOWED_ATTR: ["href", "title", "class", "start", "align"],
	ALLOWED_URI_REGEXP: SAFE_LINK,
	ALLOW_DATA_ATTR: false,
};

let purifier: Purifier | null = null;

function getPurifier(): Purifier {
	if (purifier !== null) return purifier;
	const instance = DOMPurify(window);
	instance.addHook("afterSanitizeAttributes", (node) => {
		if (node.localName === "a") {
			node.setAttribute("rel", "noopener noreferrer nofollow");
			node.setAttribute("target", "_blank");
		}
		if (!node.hasAttribute("class")) return;
		const kept = (node.getAttribute("class") ?? "")
			.split(/\s+/)
			.filter((name) => SAFE_CLASS.test(name));
		if (kept.length > 0) {
			node.setAttribute("class", kept.join(" "));
		} else {
			node.removeAttribute("class");
		}
	});
	purifier = instance;
	return instance;
}

export function sanitizeHtml(html: string): string {
	return getPurifier().sanitize(html, sanitizeConfig);
}

const MAX_NESTING = 32;
interface MarkdownContext {
	listIndent: number;
	fence: string;
	prefix: string;
}

function insideFence(line: string, context: MarkdownContext): boolean {
	if (!context.fence) return false;
	if (!line.startsWith(context.prefix)) {
		if (/^[ \t]*$/.test(line) && !context.prefix.includes(">")) return true;
		context.fence = "";
		return false;
	}
	const content = line.slice(context.prefix.length);
	const close = /^ {0,3}(`+|~+)[ \t]*$/.exec(content)?.[1];
	if (close?.startsWith(context.fence)) context.fence = "";
	return true;
}

function openFence(
	line: string,
	offset: number,
	content: number,
	context: MarkdownContext,
): void {
	const open = /^(`{3,}(?=[^`]*$)|~{3,})/.exec(line.slice(content));
	if (open) {
		context.fence = open[0];
		context.prefix = line
			.slice(0, offset)
			.replace(/[-+*]|\d{1,9}[.)]/g, (bullet) => " ".repeat(bullet.length));
		if (offset === 0 || line[offset - 1] !== ">")
			context.prefix = context.prefix.padEnd(context.listIndent);
	}
}

function listContentIndent(
	line: string,
	indent: number,
	previous: number,
): number {
	const item = /^[ \t]*([-+*]|\d{1,9}[.)])([ \t]+|$)/.exec(line);
	if (!item) return indent < previous ? 0 : previous;
	const gap = (item[2] ?? "").replaceAll("\t", "    ").length;
	return indent + (item[1]?.length ?? 0) + (gap > 4 || gap === 0 ? 1 : gap);
}

function excessiveNesting(line: string, context: MarkdownContext): boolean {
	const marker = /([ \t]*)(>|(?:[-+*]|\d{1,9}[.)])(?=[ \t]|$))?/y;
	let depth = 0;
	let offset = 0;
	let padding = context.listIndent;
	for (;;) {
		const match = marker.exec(line);
		const indent = (match?.[1] ?? "").replaceAll("\t", "    ").length;
		if (indent >= padding + 4) return false;
		const token = match?.[2];
		if (offset === 0)
			context.listIndent = listContentIndent(line, indent, padding);
		if (!token) break;
		depth += 1 + Math.floor(indent / 2);
		if (depth > MAX_NESTING) return true;
		offset = marker.lastIndex;
		padding = 1;
	}
	openFence(line, offset, marker.lastIndex, context);
	return false;
}

function* excessiveBlocks(source: string) {
	let start = 0;
	let excessive = false;
	const context = { listIndent: 0, fence: "", prefix: "" };
	for (const { 0: line, index } of source.matchAll(/^[^\n]*/gm)) {
		if (index === source.length) break;
		if (insideFence(line, context)) continue;
		if (/^[ \t]*$/.test(line)) {
			if (excessive) yield { start, end: index - 1 };
			start = index + line.length + 1;
			excessive = false;
		} else if (excessiveNesting(line, context)) {
			excessive = true;
		}
	}
	if (excessive) yield { start, end: source.length };
}

function parseBlock(source: string): string {
	return sanitizeHtml(markdown.parse(source, { async: false }));
}

function renderBounded(
	source: string,
	streaming: boolean,
	parse: (source: string) => string,
	recover?: () => string,
	fullSource = source,
): string {
	const previous = renderPendingDiagrams;
	renderPendingDiagrams = streaming;
	try {
		let html = "";
		let cursor = 0;
		for (const { start, end } of excessiveBlocks(source)) {
			if (cursor === 0) {
				recover?.();
				if (source !== fullSource)
					return renderBounded(fullSource, streaming, parseBlock);
			}
			if (start > cursor) html += parseBlock(source.slice(cursor, start));
			html += `<pre>${escapeHtml(source.slice(start, end))}</pre>`;
			cursor = end;
		}
		if (cursor === 0) return parse(source);
		return html + parseBlock(source.slice(cursor));
	} catch {
		return `${recover?.() ?? ""}<pre>${escapeHtml(source)}</pre>`;
	} finally {
		renderPendingDiagrams = previous;
	}
}

export function renderMarkdown(text: string): string {
	return renderBounded(text.replace(/\r\n?/g, "\n"), false, parseBlock);
}

const BOUNDARY_TOKENS = new Set([
	"def",
	"heading",
	"code",
	"hr",
	"table",
	"paragraph",
	"html",
]);

function lastCommittableIndex(tokens: readonly Token[]): number {
	let lastNonSpace = -1;
	for (let i = tokens.length - 1; i >= 0; i -= 1) {
		if (tokens[i]?.type !== "space" && tokens[i]?.type !== "def") {
			lastNonSpace = i;
			break;
		}
	}
	if (lastNonSpace <= 0) return -1;
	let commitThrough = lastNonSpace - 1;
	while (commitThrough >= 0) {
		const token = tokens[commitThrough];
		if (!token) break;
		if (BOUNDARY_TOKENS.has(token.type)) {
			break;
		}
		commitThrough -= 1;
	}
	return commitThrough;
}

interface ReferenceBlock {
	raw: string;
	index: number;
}

function lexWithLinks(source: string, links: Links) {
	const lexer = new markdown.Lexer(markdown.defaults);
	Object.assign(lexer.tokens.links, links);
	return lexer.lex(source);
}

function plainContinuation(text: string): boolean {
	return (
		/^[\p{L}\p{M}\p{N} .,;?'"\n]+$/u.test(text) &&
		!/www\.|\d\.| {2}\n|\n[ \n]/i.test(text)
	);
}

export function createStreamingMarkdown(): {
	render(text: string, streaming: boolean): string;
} {
	let committedSource = "";
	let committedHtml = "";
	const blocks: string[] = [];
	const references = new Map<string, Set<ReferenceBlock>>();
	let definitions: Links = Object.create(null);
	let previousLinks: Links = Object.create(null);
	let lastInput = "";
	let normalized = "";
	let lastOutput = "";
	let lastStreaming = false;
	let plain = false;

	function reset() {
		committedSource = "";
		committedHtml = "";
		blocks.length = 0;
		references.clear();
		definitions = Object.create(null);
		previousLinks = Object.create(null);
	}

	function indexReferences(raw: string, links: Links) {
		const block = { raw, index: blocks.length };
		const lexer = new markdown.Lexer(markdown.defaults);
		Object.assign(lexer.tokens.links, links);
		lexer.tokens.links = new Proxy(lexer.tokens.links, {
			get(target, label: string) {
				let users = references.get(label);
				if (!users) {
					users = new Set();
					references.set(label, users);
				}
				users.add(block);
				return target[label];
			},
		});
		lexer.lex(raw);
	}

	function refreshReferences(links: Links) {
		const changed = new Set<ReferenceBlock>();
		for (const label of new Set([
			...Object.keys(previousLinks),
			...Object.keys(links),
		])) {
			const old = previousLinks[label];
			const next = links[label];
			if (old?.href === next?.href && old?.title === next?.title) continue;
			for (const block of references.get(label) ?? []) changed.add(block);
		}
		previousLinks = links;
		for (const block of changed) {
			const tokens = lexWithLinks(block.raw, links);
			blocks[block.index] = sanitizeHtml(markdown.parser(tokens));
		}
		if (changed.size) committedHtml = blocks.join("");
	}

	function commit(token: Token, html: string, links: Links) {
		if (token.raw.includes("[") && token.type !== "code") {
			markdown.walkTokens([token], (part) => {
				if (part.type === "def")
					definitions[part.tag] ??= { href: part.href, title: part.title };
			});
			if (token.type !== "def") indexReferences(token.raw, links);
		}
		blocks.push(html);
		committedSource += token.raw;
		committedHtml += html;
	}

	function renderTail(tail: string): string {
		const tokens = lexWithLinks(tail, definitions);
		refreshReferences(tokens.links);
		const through = lastCommittableIndex(tokens);
		let html = "";
		plain = false;
		for (const [index, token] of tokens.entries()) {
			const rendered = sanitizeHtml(markdown.parser([token]));
			if (index <= through) {
				commit(token, rendered, tokens.links);
			} else {
				html += rendered;
				if (index === tokens.length - 1) {
					plain = token.type === "paragraph" && plainContinuation(token.raw);
				}
			}
		}
		return committedHtml + html;
	}

	function extendParagraph(delta: string): string | undefined {
		if (!plain || !lastOutput.endsWith("</p>\n")) return;
		if (!delta) return lastOutput;
		if (!plainContinuation(normalized.slice(-8) + delta)) return;
		const join = normalized.endsWith("\n") ? "\n" : "";
		const suffix = sanitizeHtml(`<p>${join}${delta.replace(/\n$/, "")}</p>\n`);
		return lastOutput.slice(0, -5) + suffix.slice(3);
	}

	return {
		render(text: string, streaming: boolean): string {
			if (text === lastInput && streaming === lastStreaming) return lastOutput;
			const append = text.startsWith(lastInput);
			let suffix = append ? text.slice(lastInput.length) : text;
			if (append && lastInput.endsWith("\r") && suffix.startsWith("\n")) {
				suffix = suffix.slice(1);
			}
			const delta = suffix.replace(/\r\n?/g, "\n");
			const extended = append ? extendParagraph(delta) : undefined;
			normalized = append ? normalized + delta : delta;
			if (!normalized.startsWith(committedSource)) reset();
			const prefix = committedHtml;
			lastOutput =
				extended ??
				renderBounded(
					normalized.slice(committedSource.length),
					streaming,
					renderTail,
					() => {
						plain = false;
						reset();
						return prefix;
					},
					normalized,
				);
			lastInput = text;
			lastStreaming = streaming;
			return lastOutput;
		},
	};
}
