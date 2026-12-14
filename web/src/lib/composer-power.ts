import { type Match, Ranker } from "./completion";
import { type Ranked, rankItems } from "./rank-items";
import type {
	FileMatch,
	ModelOption,
	PresetListResult,
	SymbolMatch,
} from "./types";

const DRAFT_PREFIX = "dalgona.draft:";

export function draftStorageKey(key: string): string {
	return `${DRAFT_PREFIX}${key}`;
}

export function loadLocalDraft(key: string | null | undefined): string {
	if (!key) return "";
	try {
		return globalThis.localStorage?.getItem(draftStorageKey(key)) ?? "";
	} catch {
		return "";
	}
}

export function saveLocalDraft(
	key: string | null | undefined,
	value: string,
): void {
	if (!key) return;
	try {
		const storage = globalThis.localStorage;
		if (!storage) return;
		if (value === "") {
			storage.removeItem(draftStorageKey(key));
		} else {
			storage.setItem(draftStorageKey(key), value);
		}
	} catch {
		return;
	}
}

export function clearLocalDraft(key: string | null | undefined): void {
	saveLocalDraft(key, "");
}

export function searchHistoryReverse(
	history: readonly string[],
	query: string,
): readonly Ranked<string>[] {
	const seen = new Set<string>();
	const entries: string[] = [];
	for (let index = history.length - 1; index >= 0; index -= 1) {
		const entry = history[index];
		if (entry === undefined || entry === "" || seen.has(entry)) continue;
		seen.add(entry);
		entries.push(entry);
	}
	return rankItems(query.trim(), entries, (entry) => [entry]);
}

export interface ParsedMentionQuery {
	readonly fileQuery: string;
	readonly lineRange: string;
	readonly folderHint: boolean;
	readonly symbolQuery: string | null;
}

const LINE_RANGE_PATTERN = /^(.*?)(:L?\d+(?:-L?\d+)?)$/i;

export function parseMentionQuery(rawQuery: string): ParsedMentionQuery {
	const rangeMatch = LINE_RANGE_PATTERN.exec(rawQuery);
	const base = rangeMatch?.[1] ?? rawQuery;
	const lineRange = rangeMatch?.[2] ?? "";
	const folderHint = base.includes("/");
	const symbolQuery =
		lineRange === "" && !folderHint && base.trim() !== "" ? base.trim() : null;
	return {
		fileQuery: base,
		lineRange,
		folderHint,
		symbolQuery,
	};
}

export interface MentionCandidate {
	readonly id: string;
	readonly kind: "file" | "folder" | "symbol" | "model";
	readonly primary: string;
	readonly secondary: string;
	readonly insertText: string;
	readonly match?: Match | undefined;
}

const MODEL_SCOPE_PREFIX = "m:";
const MODEL_OPEN_MIN_SCORE = 30000;
const MODEL_OPEN_ROWS = 4;

export function modelScopeQuery(rawQuery: string): string | null {
	return rawQuery.startsWith(MODEL_SCOPE_PREFIX)
		? rawQuery.slice(MODEL_SCOPE_PREFIX.length)
		: null;
}

function parentFolders(path: string): readonly string[] {
	const normalized = path.replaceAll("\\", "/");
	const parts = normalized.split("/");
	if (parts.length < 2) return [];
	const out: string[] = [];
	let current = "";
	for (let index = 0; index < parts.length - 1; index += 1) {
		const part = parts[index];
		if (!part) continue;
		current = `${current}${part}/`;
		out.push(current);
	}
	return out;
}

function formatSymbolInsert(sym: SymbolMatch): string {
	if (sym.path === "") return `@${sym.name} `;
	if (sym.line <= 0) return `@${sym.path} `;
	if (sym.endLine > sym.line) {
		return `@${sym.path}:L${sym.line}-L${sym.endLine} `;
	}
	return `@${sym.path}:L${sym.line} `;
}

function modelCandidates(
	query: string,
	models: readonly ModelOption[],
	minScore: number,
	cap: number,
	roles?: PresetListResult["roles"],
): readonly MentionCandidate[] {
	const visible = models.filter((model) => !model.hidden);
	const colon = query.lastIndexOf(":");
	const base =
		colon < 0 ? undefined : visible.find((m) => m.id === query.slice(0, colon));
	const choices = base
		? visible.filter((m) => m.id.startsWith(query))
		: visible;
	if (base) {
		const prefix = query.slice(colon + 1).toLowerCase();
		for (const effort of base.efforts) {
			const id = `${base.id}:${effort}`;
			if (
				effort.startsWith(prefix) &&
				["auto", "low", "medium", "high", "xhigh", "max"].includes(effort) &&
				!models.some((m) => m.id === id)
			) {
				choices.push({ ...base, id });
			}
		}
	}
	const selectors: { id: string; label: string }[] = [];
	if (roles && colon < 0) {
		for (const id of ["smol", "slow", "default", "advisor"]) {
			const label = roles[id]?.model;
			if (label) selectors.push({ id, label });
		}
	}
	return rankItems(
		query,
		selectors.length ? selectors.concat(choices) : choices,
		(model) => [model.id, model.label],
	)
		.filter((ranked) => ranked.match.score >= minScore)
		.slice(0, cap)
		.map(({ item, match }) => ({
			id: `model:${item.id}`,
			kind: "model",
			primary: item.id,
			secondary: item.label,
			insertText: `@${item.id} `,
			match,
		}));
}

function folderCandidates(
	query: string,
	files: readonly FileMatch[],
): readonly MentionCandidate[] {
	const folders = new Set<string>();
	for (const file of files) {
		for (const folder of parentFolders(file.path)) folders.add(folder);
	}
	return rankItems(query, [...folders], (folder) => [folder]).map(
		({ item, match }) => ({
			id: `folder:${item}`,
			kind: "folder",
			primary: item,
			secondary: "Folder",
			insertText: `@${item} `,
			match,
		}),
	);
}

export function buildMentionCandidates(
	rawQuery: string,
	files: readonly FileMatch[],
	symbols: readonly SymbolMatch[],
	models: readonly ModelOption[],
	limit: number,
	roles?: PresetListResult["roles"],
): readonly MentionCandidate[] {
	const modelQuery = modelScopeQuery(rawQuery);
	if (modelQuery !== null) {
		return modelCandidates(modelQuery, models, 0, limit, roles);
	}
	const parsed = parseMentionQuery(rawQuery);
	const folderItems = parsed.folderHint
		? folderCandidates(parsed.fileQuery, files)
		: [];

	const ranker =
		parsed.fileQuery && (files.length || symbols.length)
			? new Ranker(parsed.fileQuery)
			: undefined;
	const fileItems: MentionCandidate[] = files.map((match, index) => ({
		id: `file:${match.path}${parsed.lineRange}`,
		kind: "file",
		primary: `${match.fileName}${parsed.lineRange}`,
		secondary: `${match.path}${parsed.lineRange}`,
		insertText: `@${match.path}${parsed.lineRange} `,
		match: ranker?.match(index, { fields: [match.fileName, match.path] }),
	}));

	const modelItems = modelCandidates(
		rawQuery,
		models,
		MODEL_OPEN_MIN_SCORE,
		MODEL_OPEN_ROWS,
	);

	const symbolItems: MentionCandidate[] = symbols.map((sym, index) => ({
		id: `sym:${sym.path}:${sym.line}:${sym.name}`,
		kind: "symbol",
		primary: sym.name,
		secondary: `${sym.kind} · ${sym.path}:${sym.line}`,
		insertText: formatSymbolInsert(sym),
		match: ranker?.match(index, { fields: [sym.name] }),
	}));

	const pathItems = parsed.fileQuery.endsWith("/")
		? [...folderItems, ...fileItems]
		: [...fileItems, ...folderItems];
	const pathRows = firstUnique(pathItems, limit - modelItems.length);
	const rows = [...pathRows, ...modelItems];
	return [...rows, ...firstUnique(symbolItems, limit - rows.length)];
}

function firstUnique(
	items: readonly MentionCandidate[],
	cap: number,
): readonly MentionCandidate[] {
	const out: MentionCandidate[] = [];
	const seen = new Set<string>();
	for (const item of items) {
		if (out.length >= cap) break;
		if (seen.has(item.id)) continue;
		seen.add(item.id);
		out.push(item);
	}
	return out;
}
