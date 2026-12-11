import { countLabel } from "#lib/labels.ts";
import type { FileChange, TranscriptItem } from "#lib/types.ts";
import {
	groupTools,
	isLiveItem,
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

const editTools = new Set([
	"edit",
	"edit_file",
	"apply_patch",
	"patch",
	"rewrite",
	"write",
	"write_file",
	"create_file",
	"delete_file",
	"replace",
]);

const runTools = new Set([
	"exec",
	"run",
	"shell",
	"bash",
	"sh",
	"command",
	"command_exec",
]);

const exploreTools = new Set([
	"read",
	"read_file",
	"view",
	"cat",
	"grep",
	"ripgrep",
	"rg",
	"search",
	"find",
	"glob",
	"ls",
	"list",
	"list_files",
	"list_dir",
	"stat",
	"tree",
	"web_search",
	"web_fetch",
	"fetch",
]);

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
	const name = item.name.toLowerCase();
	if (editTools.has(name)) return "edit";
	if (runTools.has(name)) return "run";
	if (exploreTools.has(name)) return "explore";
	return "tool";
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
		item.status !== "failed" &&
		!isLiveItem(item) &&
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

export function createTranscriptGrouper(): (
	items: readonly TranscriptItem[],
	verbosity: Verbosity,
) => readonly TranscriptEntry[] {
	let prevItems: readonly TranscriptItem[] | null = null;
	let prevVerbosity: Verbosity | null = null;
	let prevEntries: readonly TranscriptEntry[] = [];
	let prevGroups = new Map<string, ToolGroupEntry>();

	return (items, verbosity) => {
		if (items === prevItems && verbosity === prevVerbosity) {
			return prevEntries;
		}
		const raw = smartGroupTranscript(items, verbosity);
		if (verbosity === "high") {
			prevItems = items;
			prevVerbosity = verbosity;
			prevEntries = raw;
			prevGroups = new Map();
			return raw;
		}
		const nextGroups = new Map<string, ToolGroupEntry>();
		if (prevVerbosity !== verbosity || prevGroups.size === 0) {
			for (const entry of raw) {
				if (isToolGroup(entry)) {
					nextGroups.set(transcriptEntryKey(entry), entry);
				}
			}
			prevItems = items;
			prevVerbosity = verbosity;
			prevEntries = raw;
			prevGroups = nextGroups;
			return raw;
		}
		const stabilized: TranscriptEntry[] = [];
		for (const entry of raw) {
			if (!isToolGroup(entry)) {
				stabilized.push(entry);
				continue;
			}
			const key = transcriptEntryKey(entry);
			const existing = prevGroups.get(key);
			const picked =
				existing !== undefined && sameGroupItems(existing.items, entry.items)
					? existing
					: entry;
			nextGroups.set(key, picked);
			stabilized.push(picked);
		}
		prevItems = items;
		prevVerbosity = verbosity;
		prevEntries = stabilized;
		prevGroups = nextGroups;
		return stabilized;
	};
}

export function transcriptEntryKey(entry: TranscriptEntry): string {
	if (isToolGroup(entry)) {
		const first = entry.items[0];
		return JSON.stringify(["group", first?.turnId, first?.id]);
	}
	return JSON.stringify([entry.kind, entry.turnId, entry.id]);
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
		case "fileChange":
			return item.changes
				.map((change) => `${change.path}\n${change.diff}`)
				.join("\n");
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

export function searchableTextOf(entry: TranscriptEntry): string {
	if (isToolGroup(entry)) {
		return [
			consequenceLabels[groupConsequence(entry)],
			consequenceGroupSummary(entry),
			...entry.items.map(itemSearchText),
		].join("\n");
	}
	return itemSearchText(entry);
}

export function findTranscriptMatches(
	entries: readonly TranscriptEntry[],
	query: string,
): readonly string[] {
	const needle = query.trim().toLowerCase();
	if (needle === "") return [];
	const matched: string[] = [];
	for (const entry of entries) {
		if (searchableTextOf(entry).toLowerCase().includes(needle)) {
			matched.push(transcriptEntryKey(entry));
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
