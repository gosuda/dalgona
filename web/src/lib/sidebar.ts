import { type StateKey, stateKey, threadTitle } from "./labels";
import type { KnownChildThreads } from "./reducer";
import type { ServerRequest, ThreadSummary, ThreadTurnOutcomes } from "./types";

export interface WaitingAttention {
	readonly waiting: ReadonlySet<string>;
	readonly bubbled: ReadonlySet<string>;
}

export interface ProjectGroup {
	readonly key: string;
	readonly label: string;
	readonly cwd: string;
	readonly threads: readonly ThreadSummary[];
	readonly waitingCount: number;
}

export interface SidebarFilterOptions {
	readonly query: string;
	readonly waitingOnly: boolean;
	readonly waitingThreadIds: ReadonlySet<string>;
}

export function isThreadWaiting(
	thread: Pick<ThreadSummary, "id" | "status" | "activeFlags">,
	waitingThreadIds: ReadonlySet<string>,
): boolean {
	return (
		waitingThreadIds.has(thread.id) ||
		stateKey(thread.status, thread.activeFlags) === "awaitingApproval"
	);
}

export function threadStateKey(
	thread: Pick<ThreadSummary, "id" | "status" | "activeFlags">,
	threadTurnOutcomes: ThreadTurnOutcomes,
): StateKey | null {
	const key = stateKey(thread.status, thread.activeFlags);
	if (key !== "idle") return key;
	return threadTurnOutcomes.get(thread.id) ?? key;
}

export function effectiveWaitingThreadIds(
	threads: readonly ThreadSummary[],
	requests: readonly Pick<ServerRequest, "threadId">[],
	knownChildren: KnownChildThreads,
): WaitingAttention {
	const direct = new Set<string>();
	for (const request of requests) {
		direct.add(request.threadId);
	}
	for (const thread of threads) {
		if (stateKey(thread.status, thread.activeFlags) === "awaitingApproval") {
			direct.add(thread.id);
		}
	}

	const parentsByChild = new Map<string, string[]>();
	for (const [parentId, children] of Object.entries(knownChildren)) {
		for (const childId of children) {
			const parents = parentsByChild.get(childId);
			if (parents === undefined) {
				parentsByChild.set(childId, [parentId]);
			} else if (!parents.includes(parentId)) {
				parents.push(parentId);
			}
		}
	}

	const waiting = new Set<string>(direct);
	const bubbled = new Set<string>();
	const queue = [...direct];
	while (queue.length > 0) {
		const current = queue.shift();
		if (current === undefined) continue;
		const parents = parentsByChild.get(current);
		if (parents === undefined) continue;
		for (const parent of parents) {
			if (!direct.has(parent)) {
				bubbled.add(parent);
			}
			if (!waiting.has(parent)) {
				waiting.add(parent);
				queue.push(parent);
			}
		}
	}

	return { waiting, bubbled };
}

export function projectKey(cwd: string): string {
	const trimmed = cwd.trim();
	if (trimmed === "") return "";
	const normalized = trimmed.replace(/[\\/]+$/, "");
	return normalized === "" ? (trimmed[0] ?? "/") : normalized;
}

function pathParts(key: string): readonly string[] {
	return key.split(/[\\/]+/).filter((part) => part !== "");
}

export function projectLabels(
	keys: readonly string[],
): ReadonlyMap<string, string> {
	const unique = [...new Set(keys)];
	const baseByKey = new Map<string, string>();
	const baseCounts = new Map<string, number>();

	for (const key of unique) {
		const parts = pathParts(key);
		const base = key === "" ? "Workspace" : (parts.at(-1) ?? key);
		baseByKey.set(key, base);
		baseCounts.set(base, (baseCounts.get(base) ?? 0) + 1);
	}

	const labels = new Map<string, string>();
	const disambiguated = new Map<string, string>();
	const disambiguatedCounts = new Map<string, number>();

	for (const key of unique) {
		const base = baseByKey.get(key) ?? "Workspace";
		if ((baseCounts.get(base) ?? 0) <= 1) {
			labels.set(key, base);
			continue;
		}
		const parts = pathParts(key);
		const candidate = parts.length >= 2 ? parts.slice(-2).join("/") : key;
		disambiguated.set(key, candidate);
		disambiguatedCounts.set(
			candidate,
			(disambiguatedCounts.get(candidate) ?? 0) + 1,
		);
	}

	for (const [key, candidate] of disambiguated) {
		labels.set(
			key,
			(disambiguatedCounts.get(candidate) ?? 0) <= 1 ? candidate : key,
		);
	}

	return labels;
}

function matchesQuery(thread: ThreadSummary, needle: string): boolean {
	if (needle === "") return true;
	return (
		threadTitle(thread).toLowerCase().includes(needle) ||
		thread.preview.toLowerCase().includes(needle) ||
		thread.id.toLowerCase().includes(needle) ||
		thread.cwd.toLowerCase().includes(needle)
	);
}

export function groupThreadsByProject(
	threads: readonly ThreadSummary[],
	options: SidebarFilterOptions,
): readonly ProjectGroup[] {
	const needle = options.query.trim().toLowerCase();
	const visible = threads.filter((thread) => {
		const waiting = isThreadWaiting(thread, options.waitingThreadIds);
		if (waiting) return true;
		if (options.waitingOnly) return false;
		return matchesQuery(thread, needle);
	});

	const grouped = new Map<string, ThreadSummary[]>();
	for (const thread of visible) {
		const key = projectKey(thread.cwd);
		const list = grouped.get(key);
		if (list === undefined) {
			grouped.set(key, [thread]);
		} else {
			list.push(thread);
		}
	}

	const labels = projectLabels([...grouped.keys()]);
	const groups: ProjectGroup[] = [];
	for (const [key, entries] of grouped) {
		let waitingCount = 0;
		for (const entry of entries) {
			if (isThreadWaiting(entry, options.waitingThreadIds)) {
				waitingCount += 1;
			}
		}
		groups.push({
			key,
			label: labels.get(key) ?? "Workspace",
			cwd: key,
			threads: entries,
			waitingCount,
		});
	}
	return groups;
}
