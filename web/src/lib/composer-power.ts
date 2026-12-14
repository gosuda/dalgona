import { rankItems } from "./rank-items";
import type { FileMatch, SymbolMatch } from "./types";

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
): readonly string[] {
	const seen = new Set<string>();
	const entries: string[] = [];
	for (let index = history.length - 1; index >= 0; index -= 1) {
		const entry = history[index];
		if (entry === undefined || entry === "" || seen.has(entry)) continue;
		seen.add(entry);
		entries.push(entry);
	}
	return rankItems(query.trim(), entries, (entry) => [entry]).map(
		(ranked) => ranked.item,
	);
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
	readonly kind: "file" | "folder" | "symbol";
	readonly primary: string;
	readonly secondary: string;
	readonly insertText: string;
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

export function buildMentionCandidates(
	rawQuery: string,
	files: readonly FileMatch[],
	symbols: readonly SymbolMatch[],
	limit: number,
): readonly MentionCandidate[] {
	const parsed = parseMentionQuery(rawQuery);
	const out: MentionCandidate[] = [];
	const seen = new Set<string>();

	const folderItems: MentionCandidate[] = [];
	if (parsed.folderHint) {
		const needle = parsed.fileQuery.toLowerCase();
		const seenFolders = new Set<string>();
		for (const file of files) {
			for (const folder of parentFolders(file.path)) {
				if (seenFolders.has(folder)) continue;
				if (!folder.toLowerCase().includes(needle)) continue;
				seenFolders.add(folder);
				folderItems.push({
					id: `folder:${folder}`,
					kind: "folder",
					primary: folder,
					secondary: "Folder",
					insertText: `@${folder} `,
				});
			}
		}
	}

	const fileItems: MentionCandidate[] = files.map((match) => ({
		id: `file:${match.path}${parsed.lineRange}`,
		kind: "file",
		primary: `${match.fileName}${parsed.lineRange}`,
		secondary: `${match.path}${parsed.lineRange}`,
		insertText: `@${match.path}${parsed.lineRange} `,
	}));

	const symbolItems: MentionCandidate[] = symbols.map((sym) => ({
		id: `sym:${sym.path}:${sym.line}:${sym.name}`,
		kind: "symbol",
		primary: sym.name,
		secondary: `${sym.kind} · ${sym.path}:${sym.line}`,
		insertText: formatSymbolInsert(sym),
	}));

	const ordered = parsed.fileQuery.endsWith("/")
		? [...folderItems, ...fileItems, ...symbolItems]
		: [...fileItems, ...folderItems, ...symbolItems];

	for (const candidate of ordered) {
		if (out.length >= limit) break;
		if (seen.has(candidate.id)) continue;
		seen.add(candidate.id);
		out.push(candidate);
	}
	return out;
}
