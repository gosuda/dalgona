import { formatDuration } from "./format";
import { stateKey, threadTitle } from "./labels";
import type {
	ThreadSummary,
	TopologyEdge,
	TopologyNode,
	TopologyReadResult,
} from "./types";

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

export interface ResolvedParentThread {
	readonly id: string;
	readonly title: string;
}

export type CanonicalNodeTone = "dim" | "working" | "failed";

export interface CanonicalNodeState {
	readonly word: string;
	readonly tone: CanonicalNodeTone;
	readonly priority: number;
}

export interface WaveLedgerNode {
	readonly node: TopologyNode;
	readonly canonical: CanonicalNodeState;
	readonly wave: number;
	readonly formattedDuration: string | null;
	readonly outgoing: readonly TopologyEdge[];
}

export interface TopologyWaveGroup {
	readonly wave: number;
	readonly nodes: readonly WaveLedgerNode[];
}

const statePriority: Readonly<Record<DockNodeState, number>> = {
	waiting: 0,
	working: 1,
	failed: 2,
	done: 3,
	idle: 4,
};

function mapTopologyState(state: string): DockNodeState {
	const lower = state.trim().toLowerCase();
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

export function canonicalTopologyState(rawState: string): CanonicalNodeState {
	const lower = rawState.trim().toLowerCase();
	if (lower.includes("wait") || lower.includes("approval")) {
		return { word: "Waiting", tone: "dim", priority: 0 };
	}
	if (
		lower === "running" ||
		lower === "working" ||
		lower === "active" ||
		lower === "inprogress"
	) {
		return { word: "Working", tone: "working", priority: 1 };
	}
	if (lower === "failed" || lower === "error") {
		return { word: "Failed", tone: "failed", priority: 2 };
	}
	if (lower === "done" || lower === "completed") {
		return { word: "Done", tone: "dim", priority: 3 };
	}
	if (
		lower === "stopped" ||
		lower === "interrupted" ||
		lower === "cancelled" ||
		lower === "canceled"
	) {
		return { word: "Stopped", tone: "dim", priority: 4 };
	}
	if (lower === "declined") {
		return { word: "Declined", tone: "dim", priority: 5 };
	}
	return { word: "Ready", tone: "dim", priority: 6 };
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
			if (node.role === "root") continue;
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
	const parts = [`${snapshot.waiting} waiting`, `${snapshot.working} working`];
	if (snapshot.failed > 0) {
		parts.push(`${snapshot.failed} failed`);
	}
	return parts.join(" · ");
}

export function formatDockCapsule(snapshot: SubagentDockSnapshot): string {
	return `Agents · ${formatDockSummary(snapshot)}`;
}

export function resolveParentThread(
	activeThreadId: string | null,
	knownChildren: Readonly<Record<string, readonly string[]>>,
	threads: readonly ThreadSummary[],
): ResolvedParentThread | null {
	if (activeThreadId === null || activeThreadId === "") return null;
	for (const [parentId, children] of Object.entries(knownChildren)) {
		if (parentId === activeThreadId) continue;
		if (!children.includes(activeThreadId)) continue;
		const parent = threads.find((entry) => entry.id === parentId);
		return {
			id: parentId,
			title: parent === undefined ? parentId : threadTitle(parent),
		};
	}
	return null;
}

export function groupTopologyWaves(
	nodes: readonly TopologyNode[],
	edges: readonly TopologyEdge[],
): readonly TopologyWaveGroup[] {
	const workers = nodes.filter((node) => node.role !== "root");
	if (workers.length === 0) return [];
	const byId = new Map<string, TopologyNode>();
	for (const node of workers) {
		byId.set(node.id, node);
	}
	const depsById = new Map<string, Set<string>>();
	const outgoingById = new Map<string, TopologyEdge[]>();
	for (const node of workers) {
		const deps = new Set<string>();
		for (const need of node.needs ?? []) {
			if (need !== node.id && byId.has(need)) {
				deps.add(need);
			}
		}
		depsById.set(node.id, deps);
		outgoingById.set(node.id, []);
	}
	for (const edge of edges) {
		if (byId.has(edge.from)) {
			outgoingById.get(edge.from)?.push(edge);
		}
		if (
			edge.kind !== "mail" &&
			edge.from !== edge.to &&
			byId.has(edge.from) &&
			byId.has(edge.to)
		) {
			depsById.get(edge.to)?.add(edge.from);
		}
	}
	const memo = new Map<string, number>();
	const visiting = new Set<string>();
	function computeWave(id: string): number {
		const cached = memo.get(id);
		if (cached !== undefined) return cached;
		if (visiting.has(id)) return 1;
		visiting.add(id);
		let maxDep = 0;
		for (const dep of depsById.get(id) ?? []) {
			const depth = computeWave(dep);
			if (depth > maxDep) maxDep = depth;
		}
		visiting.delete(id);
		const wave = maxDep + 1;
		memo.set(id, wave);
		return wave;
	}
	const grouped = new Map<number, WaveLedgerNode[]>();
	for (const node of workers) {
		const wave = computeWave(node.id);
		const entry: WaveLedgerNode = {
			node,
			canonical: canonicalTopologyState(node.state),
			wave,
			formattedDuration:
				node.durationMs !== undefined && node.durationMs > 0
					? formatDuration(node.durationMs)
					: null,
			outgoing: outgoingById.get(node.id) ?? [],
		};
		const bucket = grouped.get(wave);
		if (bucket === undefined) {
			grouped.set(wave, [entry]);
		} else {
			bucket.push(entry);
		}
	}
	return [...grouped.entries()]
		.sort(([a], [b]) => a - b)
		.map(([wave, list]) => ({
			wave,
			nodes: list.sort(
				(a, b) =>
					a.canonical.priority - b.canonical.priority ||
					(a.node.label || a.node.id).localeCompare(b.node.label || b.node.id),
			),
		}));
}

export function renderUnicodeWaveTree(
	waves: readonly TopologyWaveGroup[],
): string {
	const lines: string[] = [];
	for (const group of waves) {
		lines.push(`Wave ${group.wave}`);
		group.nodes.forEach((entry, index) => {
			const branch = index === group.nodes.length - 1 ? "└─" : "├─";
			const title = entry.node.label || entry.node.id;
			const parts = [title, entry.canonical.word];
			if (entry.formattedDuration !== null) {
				parts.push(entry.formattedDuration);
			}
			const meta: string[] = [];
			if (entry.node.role) meta.push(entry.node.role);
			if (entry.node.model) meta.push(entry.node.model);
			const suffix = meta.length > 0 ? ` (${meta.join(" · ")})` : "";
			const needs =
				entry.node.needs && entry.node.needs.length > 0
					? ` <- ${entry.node.needs.join(", ")}`
					: "";
			lines.push(`${branch} ${parts.join(" · ")}${suffix}${needs}`);
		});
	}
	return lines.join("\n");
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
