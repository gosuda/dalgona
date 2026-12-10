import { stateKey, threadTitle } from "./labels";
import type { ThreadSummary, TopologyReadResult } from "./types";

export const SUBAGENT_DOCK_THROTTLE_MS = 150;

export type DockNodeState = "waiting" | "working" | "failed" | "done" | "idle";

export interface SubagentDockEntry {
	readonly id: string;
	readonly label: string;
	readonly state: DockNodeState;
}

export interface SubagentDockSnapshot {
	readonly entries: readonly SubagentDockEntry[];
	readonly waiting: number;
	readonly working: number;
	readonly failed: number;
	readonly done: number;
}

const statePriority: Readonly<Record<DockNodeState, number>> = {
	waiting: 0,
	working: 1,
	failed: 2,
	done: 3,
	idle: 4,
};

function mapTopologyState(state: string): DockNodeState {
	const lower = state.toLowerCase();
	if (lower.includes("wait") || lower.includes("approval")) return "waiting";
	if (
		lower === "running" ||
		lower === "working" ||
		lower === "active" ||
		lower === "inprogress"
	) {
		return "working";
	}
	if (lower === "failed" || lower === "error") return "failed";
	if (lower === "done" || lower === "completed") return "done";
	return "idle";
}

function mapThreadState(
	thread: ThreadSummary | undefined,
	waiting: boolean,
): DockNodeState {
	if (waiting) return "waiting";
	if (thread === undefined) return "idle";
	const key = stateKey(thread.status, thread.activeFlags ?? []);
	if (key === "awaitingApproval") return "waiting";
	if (key === "inProgress") return "working";
	if (key === "failed") return "failed";
	if (key === "completed") return "done";
	return "idle";
}

export function buildSubagentDockSnapshot(
	childIds: readonly string[],
	threads: readonly ThreadSummary[],
	waitingThreadIds: ReadonlySet<string>,
	topology: TopologyReadResult | null = null,
): SubagentDockSnapshot {
	const byId = new Map<string, SubagentDockEntry>();
	for (const id of childIds) {
		const thread = threads.find((entry) => entry.id === id);
		byId.set(id, {
			id,
			label: thread ? threadTitle(thread) : id,
			state: mapThreadState(thread, waitingThreadIds.has(id)),
		});
	}
	if (topology !== null) {
		for (const node of topology.nodes) {
			const existing = byId.get(node.id);
			const nextState = waitingThreadIds.has(node.id)
				? "waiting"
				: mapTopologyState(node.state);
			byId.set(node.id, {
				id: node.id,
				label: node.label || existing?.label || node.id,
				state: nextState,
			});
		}
	}
	const entries = [...byId.values()].sort(
		(a, b) =>
			statePriority[a.state] - statePriority[b.state] ||
			a.label.localeCompare(b.label),
	);
	let waiting = 0;
	let working = 0;
	let failed = 0;
	let done = 0;
	for (const entry of entries) {
		if (entry.state === "waiting") waiting += 1;
		else if (entry.state === "working") working += 1;
		else if (entry.state === "failed") failed += 1;
		else if (entry.state === "done") done += 1;
	}
	return { entries, waiting, working, failed, done };
}

export function formatDockSummary(snapshot: SubagentDockSnapshot): string {
	const parts: string[] = [];
	if (snapshot.waiting > 0) parts.push(`${snapshot.waiting} waiting`);
	if (snapshot.working > 0) parts.push(`${snapshot.working} working`);
	if (snapshot.failed > 0) parts.push(`${snapshot.failed} failed`);
	if (snapshot.done > 0) parts.push(`${snapshot.done} done`);
	if (parts.length === 0) {
		return `${snapshot.entries.length} ${snapshot.entries.length === 1 ? "agent" : "agents"}`;
	}
	return parts.join(" · ");
}

export interface DockThrottler<T> {
	push(value: T, urgent: boolean): void;
	cancel(): void;
}

export function createDockThrottler<T>(
	onEmit: (value: T) => void,
	intervalMs: number = SUBAGENT_DOCK_THROTTLE_MS,
	now: () => number = () => Date.now(),
): DockThrottler<T> {
	let lastEmitAt = -Infinity;
	let pendingValue: T | undefined;
	let hasPending = false;
	let timer: ReturnType<typeof setTimeout> | null = null;

	function flush(): void {
		if (timer !== null) {
			clearTimeout(timer);
			timer = null;
		}
		if (!hasPending) return;
		const value = pendingValue as T;
		hasPending = false;
		pendingValue = undefined;
		lastEmitAt = now();
		onEmit(value);
	}

	return {
		push(value: T, urgent: boolean): void {
			const elapsed = now() - lastEmitAt;
			if (urgent || elapsed >= intervalMs) {
				if (timer !== null) {
					clearTimeout(timer);
					timer = null;
				}
				hasPending = false;
				pendingValue = undefined;
				lastEmitAt = now();
				onEmit(value);
				return;
			}
			pendingValue = value;
			hasPending = true;
			if (timer === null) {
				timer = setTimeout(flush, Math.max(0, intervalMs - elapsed));
			}
		},
		cancel(): void {
			if (timer !== null) {
				clearTimeout(timer);
				timer = null;
			}
			hasPending = false;
			pendingValue = undefined;
		},
	};
}
