import DOMPurify from "dompurify";

const diagramLangs: Set<string> = new Set(["mermaid", "d2", "nomnoml", "svg"]);

export function isDiagramLang(lang: string): boolean {
	return diagramLangs.has(lang);
}

const forbidElements = new Set([
	"style",
	"image",
	"feimage",
	"img",
	"picture",
	"source",
	"track",
	"iframe",
	"object",
	"embed",
	"audio",
	"video",
	"link",
	"base",
	"meta",
	"form",
	"input",
]);

function sanitizeSvg(svg: string): string {
	const fragment = DOMPurify.sanitize(svg, {
		USE_PROFILES: { svg: true, svgFilters: true, html: true },
		FORBID_ATTR: ["style"],
		RETURN_DOM_FRAGMENT: true,
	});
	if (!fragment) return "";
	for (const node of fragment.querySelectorAll("*")) {
		if (forbidElements.has(node.localName.toLowerCase())) node.remove();
	}
	const host = document.createElement("div");
	host.append(fragment);
	return host.innerHTML;
}

async function renderMermaid(source: string): Promise<string> {
	const { renderMermaidSVGAsync } = await import("beautiful-mermaid");
	return renderMermaidSVGAsync(source);
}

export async function renderD2(source: string): Promise<string> {
	const { D2 } = await import("@d2lang/d2");
	const d2 = new D2();
	try {
		return await d2.renderSVG(source);
	} finally {
		await d2.dispose();
	}
}

async function renderNomnoml(source: string): Promise<string> {
	const nomnoml = await import("nomnoml");
	return nomnoml.renderSvg(source);
}

const renderers: Record<string, (source: string) => Promise<string>> = {
	mermaid: renderMermaid,
	d2: renderD2,
	nomnoml: renderNomnoml,
	svg: async (source) => source,
};

export async function renderDiagram(
	lang: string,
	source: string,
): Promise<string> {
	const render = renderers[lang];
	if (!render) throw new Error(`no diagram renderer for ${lang}`);
	return sanitizeSvg(await render(source));
}
