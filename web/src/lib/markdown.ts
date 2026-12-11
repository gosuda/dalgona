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
	Marked,
	type RendererObject,
	type Token,
	type TokensList,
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

const markdown = new Marked({ gfm: true, breaks: false, renderer });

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

function renderMarkdownWithState(text: string, streaming: boolean): string {
	const previous = renderPendingDiagrams;
	renderPendingDiagrams = streaming;
	try {
		const html = markdown.parse(text, { async: false });
		return sanitizeHtml(html);
	} finally {
		renderPendingDiagrams = previous;
	}
}

export function renderMarkdown(text: string): string {
	return renderMarkdownWithState(text, false);
}

const BOUNDARY_TOKENS = new Set([
	"heading",
	"code",
	"hr",
	"table",
	"paragraph",
	"html",
]);
const BLOCK_CACHE_LIMIT = 256;

function lastCommittableIndex(tokens: readonly Token[]): number {
	let lastNonSpace = -1;
	for (let i = tokens.length - 1; i >= 0; i -= 1) {
		if (tokens[i]?.type !== "space") {
			lastNonSpace = i;
			break;
		}
	}
	if (lastNonSpace <= 0) return -1;
	let commitThrough = lastNonSpace - 1;
	while (commitThrough >= 0) {
		const token = tokens[commitThrough];
		if (!token) break;
		if (token.type === "space") {
			commitThrough -= 1;
			continue;
		}
		if (BOUNDARY_TOKENS.has(token.type)) {
			break;
		}
		commitThrough -= 1;
	}
	return commitThrough;
}

function renderTokenHtml(
	token: Token,
	links: TokensList["links"],
	streaming: boolean,
): string {
	const previous = renderPendingDiagrams;
	renderPendingDiagrams = streaming;
	try {
		const sub = Object.assign([token], { links }) as unknown as TokensList;
		return sanitizeHtml(markdown.parser(sub));
	} finally {
		renderPendingDiagrams = previous;
	}
}

export interface StreamingMarkdown {
	render(text: string, streaming: boolean): string;
}

export function createStreamingMarkdown(): StreamingMarkdown {
	let committedSource = "";
	let committedHtml = "";
	const blockCache = new Map<string, string>();

	function cachedBlockHtml(
		token: Token,
		links: TokensList["links"],
		streaming: boolean,
		cacheable: boolean,
	): string {
		if (!cacheable) {
			return renderTokenHtml(token, links, streaming);
		}
		const key = `${token.type}\0${token.raw}`;
		const hit = blockCache.get(key);
		if (hit !== undefined) return hit;
		const html = renderTokenHtml(token, links, false);
		if (blockCache.size >= BLOCK_CACHE_LIMIT) {
			const oldest = blockCache.keys().next().value;
			if (oldest !== undefined) blockCache.delete(oldest);
		}
		blockCache.set(key, html);
		return html;
	}

	return {
		render(text: string, streaming: boolean): string {
			const normalized = text.replace(/\r\n?/g, "\n");
			if (!normalized.startsWith(committedSource)) {
				committedSource = "";
				committedHtml = "";
			}
			const tail = normalized.slice(committedSource.length);
			if (tail === "") return committedHtml;
			const tokens = markdown.lexer(tail);
			if (Object.keys(tokens.links).length > 0) {
				committedSource = "";
				committedHtml = "";
				return renderMarkdownWithState(normalized, streaming);
			}
			const commitThrough = lastCommittableIndex(tokens);
			if (commitThrough >= 0) {
				let appendedSource = "";
				let appendedHtml = "";
				for (let i = 0; i <= commitThrough; i += 1) {
					const token = tokens[i];
					if (!token) continue;
					appendedSource += token.raw;
					appendedHtml += cachedBlockHtml(token, tokens.links, false, true);
				}
				committedSource += appendedSource;
				committedHtml += appendedHtml;
			}
			let tailHtml = "";
			const tailStart = commitThrough + 1;
			for (let i = tailStart; i < tokens.length; i += 1) {
				const token = tokens[i];
				if (!token) continue;
				const isLast = i === tokens.length - 1;
				const cacheable = !isLast || !streaming;
				tailHtml += cachedBlockHtml(token, tokens.links, streaming, cacheable);
			}
			return committedHtml + tailHtml;
		},
	};
}
