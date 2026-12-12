import type { CompileOptions, ThemeOverrides } from "@d2lang/d2";
import DOMPurify, { type DOMPurify as Purifier } from "dompurify";
import { clampWithRubberband, projectVelocity, type Velocity2D } from "./fluid";
import { type ConcreteTheme, palette } from "./theme/palette";
import { parseThemeSetting, resolveTheme } from "./theme/theme";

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
	"foreignobject",
	"mpath",
	"animate",
	"animatecolor",
	"animatemotion",
	"animatetransform",
	"set",
	"a",
]);

const forbidTagList = Array.from(forbidElements);
const forbidContentsList = [
	"foreignobject",
	"mpath",
	"animate",
	"animatecolor",
	"animatemotion",
	"animatetransform",
	"set",
	"a",
];
const LOCAL_FRAGMENT_URI = /^#[A-Za-z0-9_.:-]+$/;
const SVG_ALLOWED_URI = /^(?!\/\/)(?:[^a-z:]|[a-z+.-]+(?:[^a-z+.-:]|$))/i;
const URI_ATTRS = new Set([
	"href",
	"xlink:href",
	"src",
	"action",
	"formaction",
	"poster",
	"data",
	"cite",
	"background",
]);

let svgPurifier: Purifier | null = null;

function getSvgPurifier(): Purifier {
	if (svgPurifier !== null) return svgPurifier;
	const instance = DOMPurify(window);
	instance.addHook("uponSanitizeAttribute", (_node, data) => {
		if (!URI_ATTRS.has(data.attrName.toLowerCase())) return;
		if (!LOCAL_FRAGMENT_URI.test(data.attrValue.trim())) {
			data.keepAttr = false;
		}
	});
	svgPurifier = instance;
	return instance;
}

function sanitizeSvg(svg: string): string {
	const fragment = getSvgPurifier().sanitize(svg, {
		USE_PROFILES: { svg: true, svgFilters: true },
		ADD_TAGS: ["use"],
		FORBID_TAGS: forbidTagList,
		ADD_FORBID_CONTENTS: forbidContentsList,
		FORBID_ATTR: ["style"],
		ALLOWED_URI_REGEXP: SVG_ALLOWED_URI,
		RETURN_DOM_FRAGMENT: true,
	});
	if (!fragment) return "";
	for (const node of fragment.querySelectorAll("*")) {
		const tag = node.localName.toLowerCase();
		if (forbidElements.has(tag)) {
			node.remove();
			continue;
		}
		if (tag === "use") {
			const href =
				node.getAttribute("href") ?? node.getAttribute("xlink:href") ?? "";
			if (!LOCAL_FRAGMENT_URI.test(href.trim())) {
				node.remove();
			}
		}
	}
	const host = document.createElement("div");
	host.append(fragment);
	return host.innerHTML;
}

const FNV_OFFSET_BASIS = 2166136261;
const FNV_PRIME = 16777619;
const REVERSE_SEED = 0x9e3779b9;

function hashForward(text: string): number {
	let hash = FNV_OFFSET_BASIS;
	for (let index = 0; index < text.length; index += 1) {
		hash ^= text.charCodeAt(index);
		hash = Math.imul(hash, FNV_PRIME);
	}
	return hash >>> 0;
}

function hashReverse(text: string): number {
	let hash = REVERSE_SEED;
	for (let index = text.length - 1; index >= 0; index -= 1) {
		hash ^= text.charCodeAt(index);
		hash = Math.imul(hash, FNV_PRIME);
	}
	return hash >>> 0;
}

export function diagramCacheKey(lang: string, source: string): string {
	const forward = hashForward(source).toString(16).padStart(8, "0");
	const reverse = hashReverse(source).toString(16).padStart(8, "0");
	return `${lang}:${forward}${reverse}:${source.length}`;
}

export const DEFAULT_DIAGRAM_CACHE_ENTRIES: number = 64;
export const DEFAULT_DIAGRAM_CACHE_BYTES: number = 4 * 1024 * 1024;

interface CacheEntry {
	readonly lang: string;
	readonly source: string;
	readonly svg: string;
	readonly bytes: number;
}

export interface DiagramCache {
	get(lang: string, source: string): string | null;
	set(lang: string, source: string, svg: string): void;
	clear(): void;
	readonly size: number;
	readonly bytes: number;
}

export function createDiagramCache(
	maxEntries: number = DEFAULT_DIAGRAM_CACHE_ENTRIES,
	maxBytes: number = DEFAULT_DIAGRAM_CACHE_BYTES,
): DiagramCache {
	const entries = new Map<string, CacheEntry>();
	let totalBytes = 0;

	function evictOldest(): void {
		const oldestKey = entries.keys().next().value;
		if (oldestKey === undefined) return;
		const oldest = entries.get(oldestKey);
		entries.delete(oldestKey);
		if (oldest !== undefined) {
			totalBytes -= oldest.bytes;
		}
	}

	return {
		get(lang: string, source: string): string | null {
			const key = diagramCacheKey(lang, source);
			const hit = entries.get(key);
			if (hit === undefined || hit.lang !== lang || hit.source !== source) {
				return null;
			}
			entries.delete(key);
			entries.set(key, hit);
			return hit.svg;
		},
		set(lang: string, source: string, svg: string): void {
			if (maxEntries <= 0 || maxBytes <= 0) return;
			const bytes = svg.length * 2;
			if (bytes > maxBytes) return;
			const key = diagramCacheKey(lang, source);
			const existing = entries.get(key);
			if (existing !== undefined) {
				totalBytes -= existing.bytes;
				entries.delete(key);
			}
			while (
				entries.size > 0 &&
				(entries.size >= maxEntries || totalBytes + bytes > maxBytes)
			) {
				evictOldest();
			}
			entries.set(key, { lang, source, svg, bytes });
			totalBytes += bytes;
		},
		clear(): void {
			entries.clear();
			totalBytes = 0;
		},
		get size(): number {
			return entries.size;
		},
		get bytes(): number {
			return totalBytes;
		},
	};
}

const defaultCache: DiagramCache = createDiagramCache();
const inFlight = new Map<string, Promise<string>>();

export function getCachedDiagram(lang: string, source: string): string | null {
	return defaultCache.get(lang, source);
}

export function clearDiagramCache(): void {
	defaultCache.clear();
	inFlight.clear();
}

export function diagramCacheSize(): number {
	return defaultCache.size;
}

async function renderMermaid(source: string): Promise<string> {
	const { renderMermaidSVGAsync } = await import("beautiful-mermaid");
	return renderMermaidSVGAsync(source);
}

type D2Instance = InstanceType<typeof import("@d2lang/d2").D2>;

let d2Pool: Promise<D2Instance> | null = null;

async function acquireD2(): Promise<D2Instance> {
	if (d2Pool === null) {
		d2Pool = import("@d2lang/d2")
			.then(({ D2 }) => new D2())
			.catch((error: unknown) => {
				d2Pool = null;
				throw error;
			});
	}
	return d2Pool;
}

export async function disposeD2(): Promise<void> {
	const current = d2Pool;
	d2Pool = null;
	if (current === null) return;
	const instance = await current.catch(() => null);
	if (instance !== null) {
		await instance.dispose();
	}
}

export function d2ThemeOptions(theme: ConcreteTheme): CompileOptions {
	const colors = palette[theme];
	const dark = theme === "night" || theme === "soft-night";
	const overrides: ThemeOverrides = {
		n1: colors.text,
		n2: colors.dim,
		n3: colors.faint,
		n4: colors.strong,
		n5: colors.line,
		n6: colors.tone,
		n7: colors.canvas,
		b1: colors.strong,
		b2: colors.strong,
		b3: colors.tone,
		b4: colors.tone,
		b5: colors.tone,
		b6: colors.surface,
		aa2: colors.accentText,
		aa4: colors.tone,
		aa5: colors.surface,
		ab4: colors.tone,
		ab5: colors.surface,
	};
	return {
		themeID: dark ? 200 : 0,
		noXMLTag: true,
		themeOverrides: overrides,
	};
}

export function activeConcreteTheme(doc?: Document): ConcreteTheme {
	const targetDoc =
		doc ?? (typeof document !== "undefined" ? document : undefined);
	const raw = targetDoc?.documentElement?.getAttribute("data-theme");
	const setting = parseThemeSetting(raw);
	const prefersDark =
		targetDoc?.defaultView?.matchMedia?.("(prefers-color-scheme: dark)")
			.matches === true;
	return resolveTheme(setting, prefersDark);
}

export async function renderD2(
	source: string,
	theme?: ConcreteTheme,
): Promise<string> {
	const d2 = await acquireD2();
	const options = d2ThemeOptions(theme ?? activeConcreteTheme());
	try {
		return await d2.renderSVG(source, options);
	} catch (error) {
		if (
			error instanceof Error &&
			(error.message.includes("has been disposed") ||
				error.message.includes("worker encountered an error"))
		) {
			d2Pool = null;
		}
		throw error;
	}
}

async function renderNomnoml(source: string): Promise<string> {
	const nomnoml = await import("nomnoml");
	return nomnoml.renderSvg(source);
}

const renderers: Record<
	string,
	(source: string, theme?: ConcreteTheme) => Promise<string>
> = {
	mermaid: (source) => renderMermaid(source),
	d2: renderD2,
	nomnoml: (source) => renderNomnoml(source),
	svg: async (source) => source,
};

export async function renderDiagram(
	lang: string,
	source: string,
	theme?: ConcreteTheme,
): Promise<string> {
	const render = renderers[lang];
	if (!render) throw new Error(`no diagram renderer for ${lang}`);
	const resolvedTheme =
		lang === "d2" ? (theme ?? activeConcreteTheme()) : undefined;
	const cacheLang =
		resolvedTheme !== undefined ? `${lang}:${resolvedTheme}` : lang;
	const cached = defaultCache.get(cacheLang, source);
	if (cached !== null) {
		return cached;
	}
	const flightKey = `${cacheLang}\0${source}`;
	const pending = inFlight.get(flightKey);
	if (pending !== undefined) {
		return pending;
	}
	const task = render(source, resolvedTheme)
		.then((raw) => {
			const sanitized = sanitizeSvg(raw);
			if (sanitized !== "") {
				defaultCache.set(cacheLang, source, sanitized);
			}
			return sanitized;
		})
		.finally(() => {
			inFlight.delete(flightKey);
		});
	inFlight.set(flightKey, task);
	return task;
}

export interface DiagramPoint {
	readonly x: number;
	readonly y: number;
}

export interface DiagramTransform {
	readonly x: number;
	readonly y: number;
	readonly scale: number;
}

export const DIAGRAM_MIN_SCALE: number = 0.25;
export const DIAGRAM_MAX_SCALE: number = 6;
export const DIAGRAM_ZOOM_STEP: number = 1.25;
export const IDENTITY_DIAGRAM_TRANSFORM: DiagramTransform = {
	x: 0,
	y: 0,
	scale: 1,
};

export function clampDiagramScale(scale: number): number {
	if (!Number.isFinite(scale)) return 1;
	return Math.min(DIAGRAM_MAX_SCALE, Math.max(DIAGRAM_MIN_SCALE, scale));
}

export function panDiagram(
	current: DiagramTransform,
	dx: number,
	dy: number,
): DiagramTransform {
	return {
		x: current.x + dx,
		y: current.y + dy,
		scale: current.scale,
	};
}

export function zoomDiagramAt(
	current: DiagramTransform,
	nextScale: number,
	anchor: DiagramPoint,
): DiagramTransform {
	const scale = clampDiagramScale(nextScale);
	const ratio = scale / current.scale;
	return {
		x: anchor.x - (anchor.x - current.x) * ratio,
		y: anchor.y - (anchor.y - current.y) * ratio,
		scale,
	};
}

export function pinchDiagram(
	current: DiagramTransform,
	prevA: DiagramPoint,
	prevB: DiagramPoint,
	nextA: DiagramPoint,
	nextB: DiagramPoint,
): DiagramTransform {
	const prevMid: DiagramPoint = {
		x: (prevA.x + prevB.x) / 2,
		y: (prevA.y + prevB.y) / 2,
	};
	const nextMid: DiagramPoint = {
		x: (nextA.x + nextB.x) / 2,
		y: (nextA.y + nextB.y) / 2,
	};
	const panned = panDiagram(
		current,
		nextMid.x - prevMid.x,
		nextMid.y - prevMid.y,
	);
	const prevDist = Math.hypot(prevB.x - prevA.x, prevB.y - prevA.y);
	const nextDist = Math.hypot(nextB.x - nextA.x, nextB.y - nextA.y);
	if (prevDist <= 0 || nextDist <= 0) {
		return panned;
	}
	return zoomDiagramAt(panned, panned.scale * (nextDist / prevDist), nextMid);
}

export interface DiagramBounds {
	readonly minX: number;
	readonly maxX: number;
	readonly minY: number;
	readonly maxY: number;
	readonly dimX: number;
	readonly dimY: number;
}

export function computeDiagramPanBounds(
	stageWidth: number,
	stageHeight: number,
	contentWidth: number,
	contentHeight: number,
	scale: number,
): DiagramBounds {
	const dimX = Math.max(stageWidth, 0);
	const dimY = Math.max(stageHeight, 0);
	const limitX =
		stageWidth > 0 && contentWidth > 0
			? Math.max(0, (contentWidth * scale - stageWidth) / 2)
			: Number.POSITIVE_INFINITY;
	const limitY =
		stageHeight > 0 && contentHeight > 0
			? Math.max(0, (contentHeight * scale - stageHeight) / 2)
			: Number.POSITIVE_INFINITY;
	return {
		minX: -limitX,
		maxX: limitX,
		minY: -limitY,
		maxY: limitY,
		dimX,
		dimY,
	};
}

export function panDiagramWithBounds(
	rawX: number,
	rawY: number,
	scale: number,
	bounds: DiagramBounds,
): DiagramTransform {
	return {
		x: clampWithRubberband(rawX, bounds.minX, bounds.maxX, bounds.dimX),
		y: clampWithRubberband(rawY, bounds.minY, bounds.maxY, bounds.dimY),
		scale,
	};
}

export function clampDiagramToBounds(
	transform: DiagramTransform,
	bounds: DiagramBounds,
): DiagramTransform {
	return {
		x: Math.min(bounds.maxX, Math.max(bounds.minX, transform.x)),
		y: Math.min(bounds.maxY, Math.max(bounds.minY, transform.y)),
		scale: transform.scale,
	};
}

export function projectDiagramTarget(
	transform: DiagramTransform,
	velocity: Velocity2D,
	bounds: DiagramBounds,
): DiagramPoint {
	const projectedX = transform.x + projectVelocity(velocity.vx);
	const projectedY = transform.y + projectVelocity(velocity.vy);
	return {
		x: Math.min(bounds.maxX, Math.max(bounds.minX, projectedX)),
		y: Math.min(bounds.maxY, Math.max(bounds.minY, projectedY)),
	};
}

export function formatDiagramTransform(transform: DiagramTransform): string {
	const x = Math.round(transform.x * 100) / 100;
	const y = Math.round(transform.y * 100) / 100;
	const scale = Math.round(transform.scale * 1000) / 1000;
	return `translate3d(${x}px, ${y}px, 0) scale(${scale})`;
}
