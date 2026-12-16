import { itemOccurrence } from "#lib/reducer.ts";
import type { FileChange, JsonValue, TranscriptItem } from "#lib/types.ts";
import { isPrivateAsk } from "#lib/verbosity.ts";

export interface ChangedFileEntry {
	readonly path: string;
	readonly change: FileChange;
	readonly itemId: string;
	readonly turnId?: string;
	readonly editCount: number;
}

const kindWords: Readonly<Record<string, string>> = {
	add: "Added",
	update: "Changed",
	delete: "Deleted",
};

const identities = new WeakMap<TranscriptItem, string>();

function identity(item: TranscriptItem): string {
	const known = identities.get(item);
	if (known !== undefined) return known;
	const turn = item.turnId;
	const key = `${item.kind}:${turn?.length ?? -1}:${turn ?? ""}${item.id}`;
	identities.set(item, key);
	return key;
}

export function transcriptEntryKey(
	item: TranscriptItem,
	index: number,
): string {
	return `${index}:${identity(item)}`;
}

type RowKey = string | symbol;

interface Row {
	readonly item: TranscriptItem;
	key: RowKey;
}

interface RowHistory {
	byId?: ReadonlyMap<string, Row | Row[]>;
	ambiguous?: WeakSet<TranscriptItem>;
}

function isList(value: JsonValue): value is readonly JsonValue[] {
	return Array.isArray(value);
}

function sameArguments(
	a: JsonValue | undefined,
	b: JsonValue | undefined,
): boolean {
	if (a === b) return true;
	if (!a || !b || typeof a !== "object" || typeof b !== "object") return false;
	if (isList(a)) {
		return (
			isList(b) &&
			a.length === b.length &&
			a.every((value, index) => sameArguments(value, b[index]))
		);
	}
	if (isList(b)) return false;
	const keys = Object.keys(a);
	return (
		keys.length === Object.keys(b).length &&
		keys.every((key) => Object.hasOwn(b, key) && sameArguments(a[key], b[key]))
	);
}

function sameSingleton(
	a: TranscriptItem,
	b: TranscriptItem,
	ambiguous: WeakSet<TranscriptItem>,
): boolean {
	if (a === b) return true;
	if (a.kind === "toolCall" && b.kind === "toolCall" && a.name !== b.name)
		return false;
	if (ambiguous.has(b)) return false;
	if (itemOccurrence(a) === itemOccurrence(b)) return true;
	if (ambiguous.has(a)) return false;
	if (a.kind === "commandExecution" && b.kind === "commandExecution")
		return a.command === b.command;
	if (a.kind === "toolCall" && b.kind === "toolCall")
		return sameArguments(a.arguments, b.arguments);
	return true;
}

function claimSlots(
	available: Set<Row>,
	pending: Set<Row>,
	identify: (item: TranscriptItem) => TranscriptItem | symbol,
): void {
	const queues = new Map<TranscriptItem | symbol, Row[]>();
	for (const slot of available) {
		const token = identify(slot.item);
		const queue = queues.get(token);
		if (queue) queue.push(slot);
		else queues.set(token, [slot]);
	}
	for (const queue of queues.values()) queue.reverse();
	for (const row of pending) {
		const slot = queues.get(identify(row.item))?.pop();
		if (!slot) continue;
		row.key = slot.key;
		available.delete(slot);
		pending.delete(row);
	}
}

export function transcriptRowKeys(
	items: readonly TranscriptItem[],
	history?: RowHistory,
): readonly RowKey[] {
	const byId = new Map<string, Row | Row[]>();
	const rows = items.map((item) => {
		const id = identity(item);
		const row: Row = { item, key: id };
		const group = byId.get(id);
		if (group === undefined) byId.set(id, row);
		else if (Array.isArray(group)) group.push(row);
		else byId.set(id, [group, row]);
		return row;
	});
	const ambiguous = history?.ambiguous ?? new WeakSet<TranscriptItem>();
	for (const [id, group] of byId) {
		const previous = history?.byId?.get(id);
		if (!Array.isArray(group) && isPrivateAsk(group.item)) {
			group.key = `ask:${id}`;
			continue;
		}
		if (!Array.isArray(group) && !Array.isArray(previous)) {
			if (previous)
				group.key = sameSingleton(previous.item, group.item, ambiguous)
					? previous.key
					: Symbol();
			continue;
		}
		if (previous) {
			const pending = new Set(Array.isArray(group) ? group : [group]);
			const available = new Set(
				Array.isArray(previous) ? previous : [previous],
			);
			if (!Array.isArray(previous) && isPrivateAsk(previous.item))
				available.clear();
			claimSlots(available, pending, (item) => item);
			for (const row of pending) {
				row.key = Symbol();
				if (ambiguous.has(row.item) || isPrivateAsk(row.item))
					pending.delete(row);
			}
			if (pending.size && available.size)
				claimSlots(available, pending, itemOccurrence);
		}
		if (!Array.isArray(group)) continue;
		const used = previous ? undefined : new Set<symbol>();
		for (const row of group) {
			ambiguous.add(row.item);
			if (!used) continue;
			const token = itemOccurrence(row.item);
			row.key = used.has(token) ? Symbol() : token;
			used.add(token);
		}
	}
	if (history) {
		history.byId = byId;
		history.ambiguous = ambiguous;
	}
	return rows.map((row) => row.key);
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
			return isPrivateAsk(item) ? item.name : `${item.name}\n${item.output}`;
		case "advisorNote":
			return `${item.advisor} ${item.severity} ${item.note}`;
		case "contextCompaction":
			return "Context compacted";
		case "unsupported":
			return item.label;
	}
}

const loweredItemText = new WeakMap<TranscriptItem, string>();

function lowerItemText(item: TranscriptItem): string {
	let lowered = loweredItemText.get(item);
	if (lowered === undefined) {
		lowered = itemSearchText(item).toLowerCase();
		loweredItemText.set(item, lowered);
	}
	return lowered;
}

export function findTranscriptMatches(
	entries: readonly TranscriptItem[],
	query: string,
	offset: number = 0,
): readonly string[] {
	const needle = query.trim().toLowerCase();
	if (needle === "") return [];
	const matched: string[] = [];
	for (const [index, entry] of entries.entries()) {
		if (lowerItemText(entry).includes(needle)) {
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
