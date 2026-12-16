import { countLabel } from "#lib/labels.ts";
import type { FileChange, TranscriptItem } from "#lib/types.ts";
import {
	groupTools,
	isToolGroup,
	type TranscriptEntry,
	type Verbosity,
} from "#lib/verbosity.ts";

export type ToolConsequence = "edit" | "run" | "tool" | "explore";

export interface ChangedFileEntry {
	readonly path: string;
	readonly change: FileChange;
	readonly itemId: string;
	readonly turnId?: string;
	readonly editCount: number;
}

const consequenceByTool: Readonly<Record<string, ToolConsequence>> = {
	edit: "edit",
	edit_file: "edit",
	write: "edit",
	write_file: "edit",
	write_to_file: "edit",
	apply_patch: "edit",
	patch: "edit",
	str_replace: "edit",
	replace_file_content: "edit",
	multi_replace_file_content: "edit",
	multi_edit: "edit",
	delete_file: "edit",
	create_file: "edit",
	rename_file: "edit",
	move_file: "edit",
	notebook_edit: "edit",
	rewrite: "edit",
	replace: "edit",
	exec: "run",
	shell: "run",
	bash: "run",
	sh: "run",
	zsh: "run",
	run: "run",
	run_command: "run",
	terminal: "run",
	command: "run",
	command_exec: "run",
	read: "explore",
	read_file: "explore",
	list: "explore",
	list_dir: "explore",
	list_files: "explore",
	ls: "explore",
	find: "explore",
	find_files: "explore",
	find_by_name: "explore",
	glob: "explore",
	grep: "explore",
	grep_search: "explore",
	search: "explore",
	ripgrep: "explore",
	rg: "explore",
	view: "explore",
	view_file: "explore",
	view_file_outline: "explore",
	view_code_item: "explore",
	inspect: "explore",
	cat: "explore",
	head: "explore",
	tail: "explore",
	stat: "explore",
	tree: "explore",
	web_search: "explore",
	fetch: "explore",
	web_fetch: "explore",
	read_url: "explore",
};

const consequenceRank: Readonly<Record<ToolConsequence, number>> = {
	edit: 0,
	run: 1,
	tool: 2,
	explore: 3,
};

export const consequenceLabels: Readonly<Record<ToolConsequence, string>> = {
	edit: "Edit",
	run: "Run",
	tool: "Tool",
	explore: "Explore",
};

const kindWords: Readonly<Record<string, string>> = {
	add: "Added",
	update: "Changed",
	delete: "Deleted",
};

export function toolConsequence(item: TranscriptItem): ToolConsequence | null {
	if (item.kind === "fileChange") return "edit";
	if (item.kind === "commandExecution") return "run";
	if (item.kind !== "toolCall") return null;
	let name = item.name.trim().toLowerCase();
	for (const separator of ["__", "/", ":", "."]) {
		const index = name.lastIndexOf(separator);
		if (index >= 0) name = name.slice(index + separator.length);
	}
	return Object.hasOwn(consequenceByTool, name)
		? (consequenceByTool[name] ?? "tool")
		: "tool";
}

export function groupConsequence(group: {
	readonly items: readonly TranscriptItem[];
}): ToolConsequence {
	let best: ToolConsequence = "explore";
	let found = false;
	for (const item of group.items) {
		const next = toolConsequence(item);
		if (next === null) continue;
		if (!found || consequenceRank[next] < consequenceRank[best]) {
			best = next;
			found = true;
		}
	}
	return found ? best : "tool";
}

function capitalize(text: string): string {
	return text === "" ? "" : `${text[0]?.toUpperCase() ?? ""}${text.slice(1)}`;
}

export function consequenceGroupSummary(group: {
	readonly items: readonly TranscriptItem[];
}): string {
	let edits = 0;
	let runs = 0;
	let tools = 0;
	let explores = 0;
	for (const item of group.items) {
		const consequence = toolConsequence(item);
		if (consequence === "edit") {
			edits +=
				item.kind === "fileChange" ? Math.max(item.changes.length, 1) : 1;
		} else if (consequence === "run") {
			runs += 1;
		} else if (consequence === "explore") {
			explores += 1;
		} else if (consequence === "tool") {
			tools += 1;
		}
	}
	const clauses: string[] = [];
	if (edits > 0) clauses.push(`edited ${countLabel(edits, "file", "files")}`);
	if (runs > 0) clauses.push(`ran ${countLabel(runs, "command", "commands")}`);
	if (tools > 0) clauses.push(`called ${countLabel(tools, "tool", "tools")}`);
	if (explores > 0)
		clauses.push(`explored ${countLabel(explores, "step", "steps")}`);
	if (clauses.length === 0) return "";
	return [capitalize(clauses[0] ?? ""), ...clauses.slice(1)].join(" · ");
}

function isCollapsibleExplore(item: TranscriptItem): boolean {
	return (
		item.kind === "toolCall" &&
		item.status === "completed" &&
		toolConsequence(item) === "explore"
	);
}

export function smartGroupTranscript(
	items: readonly TranscriptItem[],
	verbosity: Verbosity,
): readonly TranscriptEntry[] {
	if (verbosity === "low") return groupTools(items, "low");
	if (verbosity === "high") return items;
	const entries: TranscriptEntry[] = [];
	let buffer: TranscriptItem[] = [];
	const flush = (): void => {
		if (buffer.length >= 2) {
			entries.push({ items: buffer });
		} else if (buffer.length === 1 && buffer[0] !== undefined) {
			entries.push(buffer[0]);
		}
		buffer = [];
	};
	for (const item of items) {
		if (isCollapsibleExplore(item)) {
			buffer.push(item);
			continue;
		}
		flush();
		entries.push(item);
	}
	flush();
	return entries;
}

type ToolGroupEntry = { readonly items: readonly TranscriptItem[] };

function sameGroupItems(
	left: readonly TranscriptItem[],
	right: readonly TranscriptItem[],
): boolean {
	if (left.length !== right.length) return false;
	for (let index = 0; index < left.length; index += 1) {
		if (left[index] !== right[index]) return false;
	}
	return true;
}

interface GrouperMemo {
	readonly items: readonly TranscriptItem[];
	readonly verbosity: Verbosity;
	readonly entries: readonly TranscriptEntry[];
	readonly groups: Map<string, ToolGroupEntry>;
}

function groupingShape(item: TranscriptItem): string {
	switch (item.kind) {
		case "agentMessage":
		case "reasoning":
			return `${item.kind}:${item.complete}`;
		case "toolCall":
			return `toolCall:${item.status}:${item.name}`;
		case "commandExecution":
		case "fileChange":
			return `${item.kind}:${item.status}`;
		default:
			return item.kind;
	}
}

function sameGroupingSlot(
	left: TranscriptItem,
	right: TranscriptItem,
): boolean {
	return (
		left.id === right.id &&
		left.turnId === right.turnId &&
		groupingShape(left) === groupingShape(right)
	);
}

function changedSlots(
	previous: readonly TranscriptItem[],
	next: readonly TranscriptItem[],
): readonly number[] | null {
	if (previous.length !== next.length) return null;
	const changed: number[] = [];
	for (let index = 0; index < next.length; index += 1) {
		const before = previous[index];
		const after = next[index];
		if (before === after) continue;
		if (before === undefined || after === undefined) return null;
		if (!sameGroupingSlot(before, after)) return null;
		changed.push(index);
	}
	return changed;
}

function entrySize(entry: TranscriptEntry): number {
	return isToolGroup(entry) ? entry.items.length : 1;
}

function skipTouched(
	changed: readonly number[],
	cursor: number,
	end: number,
): number {
	let next = cursor;
	while ((changed[next] ?? end) < end) next += 1;
	return next;
}

function rebuiltEntry(
	entry: TranscriptEntry,
	items: readonly TranscriptItem[],
	start: number,
	end: number,
): TranscriptEntry {
	if (isToolGroup(entry)) return { items: items.slice(start, end) };
	return items[start] ?? entry;
}

function patchedEntries(
	memo: GrouperMemo,
	items: readonly TranscriptItem[],
	changed: readonly number[],
): TranscriptEntry[] {
	const entries = memo.entries.slice();
	let start = 0;
	let cursor = 0;
	for (let slot = 0; slot < entries.length; slot += 1) {
		const entry = entries[slot];
		if (entry === undefined || cursor >= changed.length) break;
		const end = start + entrySize(entry);
		const touched = skipTouched(changed, cursor, end);
		if (touched > cursor) {
			const replacement = rebuiltEntry(entry, items, start, end);
			entries[slot] = replacement;
			if (isToolGroup(replacement)) {
				memo.groups.set(transcriptEntryKey(replacement, slot), replacement);
			}
			cursor = touched;
		}
		start = end;
	}
	return entries;
}

function patchMemo(
	memo: GrouperMemo,
	items: readonly TranscriptItem[],
): GrouperMemo | null {
	if (memo.verbosity === "high") return null;
	const changed = changedSlots(memo.items, items);
	if (changed === null) return null;
	if (changed.length === 0) return { ...memo, items };
	return {
		items,
		verbosity: memo.verbosity,
		entries: patchedEntries(memo, items, changed),
		groups: memo.groups,
	};
}

function stabilizedEntries(
	raw: readonly TranscriptEntry[],
	previous: ReadonlyMap<string, ToolGroupEntry>,
): { entries: TranscriptEntry[]; groups: Map<string, ToolGroupEntry> } {
	const groups = new Map<string, ToolGroupEntry>();
	const entries: TranscriptEntry[] = [];
	for (const entry of raw) {
		if (!isToolGroup(entry)) {
			entries.push(entry);
			continue;
		}
		const key = transcriptEntryKey(entry, entries.length);
		const existing = previous.get(key);
		const picked =
			existing !== undefined && sameGroupItems(existing.items, entry.items)
				? existing
				: entry;
		groups.set(key, picked);
		entries.push(picked);
	}
	return { entries, groups };
}

function buildMemo(
	previous: GrouperMemo | null,
	items: readonly TranscriptItem[],
	verbosity: Verbosity,
): GrouperMemo {
	const raw = smartGroupTranscript(items, verbosity);
	if (verbosity === "high") {
		return { items, verbosity, entries: raw, groups: new Map() };
	}
	const reusable =
		previous !== null &&
		previous.verbosity === verbosity &&
		previous.groups.size > 0;
	const { entries, groups } = stabilizedEntries(
		raw,
		reusable ? previous.groups : new Map(),
	);
	return { items, verbosity, entries, groups };
}

export function createTranscriptGrouper(): (
	items: readonly TranscriptItem[],
	verbosity: Verbosity,
) => readonly TranscriptEntry[] {
	let memo: GrouperMemo | null = null;

	return (items, verbosity) => {
		if (memo !== null && memo.verbosity === verbosity) {
			if (memo.items === items) return memo.entries;
			const patched = patchMemo(memo, items);
			if (patched !== null) {
				memo = patched;
				return patched.entries;
			}
		}
		memo = buildMemo(memo, items, verbosity);
		return memo.entries;
	};
}

const entryKeys = new WeakMap<
	TranscriptEntry,
	{ index: number; key: string }
>();

export function transcriptEntryKey(
	entry: TranscriptEntry,
	index: number,
): string {
	const cached = entryKeys.get(entry);
	if (cached?.index === index) return cached.key;
	const group = isToolGroup(entry);
	const first = group ? entry.items[0] : entry;
	const turn = first?.turnId;
	const key = `${index}:${group ? "group" : entry.kind}:${turn?.length ?? -1}:${turn ?? ""}${first?.id ?? ""}`;
	entryKeys.set(entry, { index, key });
	return key;
}

function itemSearchText(item: TranscriptItem): string {
	switch (item.kind) {
		case "userMessage":
		case "agentMessage":
		case "reasoning":
		case "plan":
			return item.text;
		case "commandExecution":
			return `$ ${item.command}\n${item.output}`;
		case "fileChange": {
			const changes = item.changes
				.map((change) => `${change.path}\n${change.diff}`)
				.join("\n");
			if (!item.decline) return changes;
			return `${item.decline.paths.join(", ")}\n${item.decline.reason}\n${changes}`;
		}
		case "toolCall":
			return `${item.name}\n${item.output}`;
		case "advisorNote":
			return `${item.advisor} ${item.severity} ${item.note}`;
		case "contextCompaction":
			return "Context compacted";
		case "unsupported":
			return item.label;
	}
}

const loweredItemText = new WeakMap<TranscriptItem, string>();
const loweredEntryText = new WeakMap<ToolGroupEntry, string>();

function lowerItemText(item: TranscriptItem): string {
	let lowered = loweredItemText.get(item);
	if (lowered === undefined) {
		lowered = itemSearchText(item).toLowerCase();
		loweredItemText.set(item, lowered);
	}
	return lowered;
}

function lowerEntryText(entry: TranscriptEntry): string {
	if (!isToolGroup(entry)) return lowerItemText(entry);
	let lowered = loweredEntryText.get(entry);
	if (lowered === undefined) {
		lowered = [
			consequenceLabels[groupConsequence(entry)].toLowerCase(),
			consequenceGroupSummary(entry).toLowerCase(),
			...entry.items.map(lowerItemText),
		].join("\n");
		loweredEntryText.set(entry, lowered);
	}
	return lowered;
}

export function findTranscriptMatches(
	entries: readonly TranscriptEntry[],
	query: string,
	offset: number = 0,
): readonly string[] {
	const needle = query.trim().toLowerCase();
	if (needle === "") return [];
	const matched: string[] = [];
	for (const [index, entry] of entries.entries()) {
		if (lowerEntryText(entry).includes(needle)) {
			matched.push(transcriptEntryKey(entry, offset + index));
		}
	}
	return matched;
}

export function collectChangedFiles(
	items: readonly TranscriptItem[],
): readonly ChangedFileEntry[] {
	const byPath = new Map<string, ChangedFileEntry>();
	for (const item of items) {
		if (item.kind !== "fileChange" || item.status !== "completed") continue;
		for (const change of item.changes) {
			const previous = byPath.get(change.path);
			byPath.set(change.path, {
				path: change.path,
				change,
				itemId: item.id,
				...(item.turnId !== undefined ? { turnId: item.turnId } : {}),
				editCount: (previous?.editCount ?? 0) + 1,
			});
		}
	}
	return Array.from(byPath.values());
}

export function changedFilesTotals(files: readonly ChangedFileEntry[]): {
	readonly additions: number;
	readonly deletions: number;
} {
	let additions = 0;
	let deletions = 0;
	for (const entry of files) {
		additions += entry.change.additions ?? 0;
		deletions += entry.change.deletions ?? 0;
	}
	return { additions, deletions };
}

export function filterChangedFiles(
	files: readonly ChangedFileEntry[],
	query: string,
): readonly ChangedFileEntry[] {
	const needle = query.trim().toLowerCase();
	if (needle === "") return files;
	return files.filter((entry) => {
		const kindWord = kindWords[entry.change.kind] ?? entry.change.kind;
		return (
			entry.path.toLowerCase().includes(needle) ||
			kindWord.toLowerCase().includes(needle)
		);
	});
}
