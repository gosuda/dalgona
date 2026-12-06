import type {
	AppNotification,
	EditReview,
	FileChange,
	RequestId,
	ServerRequest,
	ThreadDetail,
	ThreadSummary,
	TranscriptItem,
	TranscriptState,
	TurnStatus,
} from "./types";

export type KnownChildThreads = Readonly<Record<string, readonly string[]>>;

export function appendThreadPage(
	current: readonly ThreadSummary[],
	page: readonly ThreadSummary[],
): readonly ThreadSummary[] {
	const seen = new Set(current.map((thread) => thread.id));
	const threads = [...current];
	for (const thread of page) {
		if (seen.has(thread.id)) continue;
		seen.add(thread.id);
		threads.push(thread);
	}
	return threads;
}

export function recordChildThread(
	known: KnownChildThreads,
	threadId: string,
	childId: string,
): KnownChildThreads {
	const existing: readonly string[] = known[threadId] ?? [];
	if (existing.includes(childId)) {
		return known;
	}
	return { ...known, [threadId]: [...existing, childId] };
}

export function emptyTranscript(threadId: string | null): TranscriptState {
	return {
		threadId,
		turnId: null,
		turnStatus: null,
		items: [],
		error: null,
		plan: null,
		childThreadIds: [],
		turnStartedAtMs: null,
		turnReview: null,
	};
}

export function transcriptForThread(
	thread: ThreadDetail,
	knownChildren: KnownChildThreads = {},
): TranscriptState {
	const items: TranscriptItem[] = [];
	let turnId: string | null = null;
	let turnStatus: TurnStatus | null = null;
	let error: string | null = null;
	let turnStartedAtMs: number | null = null;
	for (const turn of thread.turns) {
		turnId = turn.id;
		turnStatus = turn.status;
		turnStartedAtMs = turn.startedAtMs ?? null;
		error = turn.error;
		for (const item of turn.items) {
			items.push(placedItem(item, turn.id));
		}
	}
	const preserved: readonly string[] = knownChildren[thread.summary.id] ?? [];
	return {
		threadId: thread.summary.id,
		turnId,
		turnStatus,
		items,
		error,
		plan: null,
		childThreadIds: [...preserved],
		turnStartedAtMs,
		turnReview: null,
	};
}

function placedItem(item: TranscriptItem, turnId: string): TranscriptItem {
	return { ...item, turnId };
}

function sameThread(state: TranscriptState, threadId: string): boolean {
	return state.threadId !== null && state.threadId === threadId;
}

function turnStart(state: TranscriptState, turnId: string): number | null {
	return state.turnId === turnId ? state.turnStartedAtMs : null;
}

function withItems(
	state: TranscriptState,
	items: readonly TranscriptItem[],
): TranscriptState {
	return { ...state, items };
}

function mergeStartedItem(
	existing: TranscriptItem,
	started: TranscriptItem,
): TranscriptItem {
	if (
		((existing.kind === "agentMessage" && started.kind === "agentMessage") ||
			(existing.kind === "reasoning" && started.kind === "reasoning")) &&
		!existing.complete
	) {
		return { ...started, text: started.text + existing.text };
	}
	if (
		existing.kind === "commandExecution" &&
		started.kind === "commandExecution" &&
		existing.status === "inProgress"
	) {
		return { ...started, output: started.output + existing.output };
	}
	return started;
}

function appendItem(
	items: readonly TranscriptItem[],
	item: TranscriptItem,
): TranscriptItem[] {
	const index = items.findIndex(
		(entry) => entry.id === item.id && entry.turnId === item.turnId,
	);
	if (index < 0) return [...items, item];
	const next = items.slice();
	const existing = next[index];
	if (existing === undefined) return next;
	next[index] = mergeStartedItem(existing, item);
	return next;
}

function replaceItem(
	items: readonly TranscriptItem[],
	item: TranscriptItem,
): TranscriptItem[] {
	const index = items.findIndex(
		(entry) => entry.id === item.id && entry.turnId === item.turnId,
	);
	if (index < 0) {
		return [...items, item];
	}
	const next = items.slice();
	next[index] = item;
	return next;
}

function appendDelta(
	item: TranscriptItem,
	channel: "agent" | "reasoning" | "command",
	delta: string,
): TranscriptItem {
	if (channel === "command" && item.kind === "commandExecution") {
		return { ...item, output: item.output + delta };
	}
	if (channel === "agent" && item.kind === "agentMessage") {
		return { ...item, text: item.text + delta };
	}
	if (channel === "reasoning" && item.kind === "reasoning") {
		return { ...item, text: item.text + delta };
	}
	return item;
}

function placeholder(
	channel: "agent" | "reasoning" | "command",
	itemId: string,
	delta: string,
): TranscriptItem {
	if (channel === "command") {
		return {
			id: itemId,
			kind: "commandExecution",
			durationMs: null,
			command: "",
			output: delta,
			status: "inProgress",
			exitCode: null,
		};
	}
	if (channel === "reasoning") {
		return { id: itemId, kind: "reasoning", text: delta, complete: false };
	}
	return { id: itemId, kind: "agentMessage", text: delta, complete: false };
}

function applyDelta(
	state: TranscriptState,
	notification: Extract<AppNotification, { type: "delta" }>,
): TranscriptState {
	const index = state.items.findIndex(
		(entry) =>
			entry.id === notification.itemId && entry.turnId === notification.turnId,
	);
	if (index < 0) {
		return withItems(state, [
			...state.items,
			placedItem(
				placeholder(
					notification.channel,
					notification.itemId,
					notification.delta,
				),
				notification.turnId,
			),
		]);
	}
	const current = state.items[index];
	if (current === undefined) {
		return state;
	}
	const next = state.items.slice();
	next[index] = appendDelta(current, notification.channel, notification.delta);
	return withItems(state, next);
}

function withToolReview(
	state: TranscriptState,
	itemId: string,
	turnId: string,
	review: EditReview,
): TranscriptState {
	const index = state.items.findIndex(
		(entry) =>
			entry.id === itemId &&
			entry.turnId === turnId &&
			entry.kind === "fileChange",
	);
	const current = state.items[index];
	if (current?.kind !== "fileChange") {
		return state;
	}
	const next = state.items.slice();
	next[index] = { ...current, review };
	return withItems(state, next);
}

export function reduceNotification(
	state: TranscriptState,
	notification: AppNotification,
): TranscriptState {
	switch (notification.type) {
		case "threadStarted": {
			if (
				state.threadId !== null &&
				notification.thread.summary.id !== state.threadId
			) {
				return state;
			}
			const rebuilt = transcriptForThread(notification.thread);
			if (state.threadId !== null && state.threadId === rebuilt.threadId) {
				return { ...rebuilt, childThreadIds: [...state.childThreadIds] };
			}
			return rebuilt;
		}
		case "threadStatus":
		case "threadName":
		case "advisorNote":
		case "requestResolved":
		case "requestWarning":
			return state;
		case "childSpawned": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (state.childThreadIds.includes(notification.childId)) {
				return state;
			}
			return {
				...state,
				childThreadIds: [...state.childThreadIds, notification.childId],
			};
		}
		case "plan": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			const { turnId, explanation, steps } = notification;
			return { ...state, plan: { turnId, explanation, steps } };
		}
		case "turnStarted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			if (
				state.turnId === notification.turn.id &&
				state.turnStatus !== null &&
				state.turnStatus !== "inProgress"
			) {
				return state;
			}
			return {
				...state,
				turnId: notification.turn.id,
				turnStatus: notification.turn.status,
				error: notification.turn.error,
				plan: state.plan?.turnId === notification.turn.id ? state.plan : null,
				turnStartedAtMs:
					notification.turn.startedAtMs ??
					turnStart(state, notification.turn.id),
				turnReview:
					state.turnId === notification.turn.id ? state.turnReview : null,
			};
		}
		case "turnCompleted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			return {
				...state,
				turnId: notification.turn.id,
				turnStatus: notification.turn.status,
				error: notification.turn.error,
				plan: state.plan?.turnId === notification.turn.id ? state.plan : null,
				turnStartedAtMs:
					notification.turn.startedAtMs ??
					turnStart(state, notification.turn.id),
			};
		}
		case "itemStarted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			return {
				...withItems(
					state,
					appendItem(
						state.items,
						placedItem(notification.item, notification.turnId),
					),
				),
				turnId: notification.turnId,
				turnStartedAtMs: turnStart(state, notification.turnId),
			};
		}
		case "itemCompleted": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			return {
				...withItems(
					state,
					replaceItem(
						state.items,
						placedItem(notification.item, notification.turnId),
					),
				),
				turnId: notification.turnId,
				turnStartedAtMs: turnStart(state, notification.turnId),
			};
		}
		case "delta": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			return {
				...applyDelta(state, notification),
				turnId: notification.turnId,
				turnStartedAtMs: turnStart(state, notification.turnId),
			};
		}
		case "error": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			return {
				...state,
				turnId: notification.turnId,
				turnStartedAtMs: turnStart(state, notification.turnId),
				turnStatus: notification.willRetry ? state.turnStatus : "failed",
				error: notification.message,
			};
		}
		case "toolJudged": {
			if (!sameThread(state, notification.threadId)) {
				return state;
			}
			return withToolReview(
				state,
				notification.itemId,
				notification.turnId,
				notification.review,
			);
		}
		case "turnJudged": {
			if (
				!sameThread(state, notification.threadId) ||
				notification.turnId !== state.turnId
			) {
				return state;
			}
			return { ...state, turnReview: notification.review };
		}
		default:
			return state;
	}
}

interface OpenThreadState {
	readonly transcript: TranscriptState;
	readonly knownChildren: KnownChildThreads;
	readonly activeThreadId: string | null;
}

interface OpenThreadUpdate {
	readonly transcript: TranscriptState;
	readonly knownChildren: KnownChildThreads;
	readonly sendFollowup: boolean;
}

export function applyOpenThreadNotification(
	state: OpenThreadState,
	notification: AppNotification,
): OpenThreadUpdate {
	const transcript = reduceNotification(state.transcript, notification);
	const knownChildren =
		notification.type === "childSpawned"
			? recordChildThread(
					state.knownChildren,
					notification.threadId,
					notification.childId,
				)
			: state.knownChildren;
	const sendFollowup =
		notification.type === "turnCompleted" &&
		notification.threadId === state.activeThreadId &&
		notification.turn.status === "completed";
	return { transcript, knownChildren, sendFollowup };
}

export function itemKey(turnId: string | undefined, itemId: string): string {
	return JSON.stringify([turnId ?? null, itemId]);
}

export function trackRequest(
	requests: readonly ServerRequest[],
	request: ServerRequest,
): readonly ServerRequest[] {
	if (!requests.some((entry) => entry.id === request.id)) {
		return [...requests, request];
	}
	return requests.map((entry) => (entry.id === request.id ? request : entry));
}

export function resolveRequest(
	requests: readonly ServerRequest[],
	requestId: RequestId,
): readonly ServerRequest[] {
	return requests.filter((entry) => entry.id !== requestId);
}

export type PatchChanges = Readonly<
	Record<string, Readonly<Record<string, readonly FileChange[]>>>
>;

export function recordPatchChanges(
	patches: PatchChanges,
	threadId: string,
	itemId: string,
	changes: readonly FileChange[],
): PatchChanges {
	return {
		...patches,
		[threadId]: { ...patches[threadId], [itemId]: changes },
	};
}

export function patchChangesFor(
	patches: PatchChanges,
	threadId: string,
	itemId: string,
): readonly FileChange[] | null {
	if (!Object.hasOwn(patches, threadId)) return null;
	const byItem = patches[threadId];
	if (byItem === undefined || !Object.hasOwn(byItem, itemId)) return null;
	return byItem[itemId] ?? null;
}

export function forgetPatchChanges(
	patches: PatchChanges,
	request: ServerRequest,
): PatchChanges {
	if (patchChangesFor(patches, request.threadId, request.itemId) === null) {
		return patches;
	}
	const byItem: Readonly<Record<string, readonly FileChange[]>> =
		patches[request.threadId] ?? {};
	const kept = Object.fromEntries(
		Object.entries(byItem).filter(([itemId]) => itemId !== request.itemId),
	);
	return { ...patches, [request.threadId]: kept };
}

export function keepPendingPatchChanges(
	patches: PatchChanges,
	requests: readonly ServerRequest[],
): PatchChanges {
	let kept: PatchChanges = {};
	for (const request of requests) {
		const changes = patchChangesFor(patches, request.threadId, request.itemId);
		if (changes !== null) {
			kept = recordPatchChanges(
				kept,
				request.threadId,
				request.itemId,
				changes,
			);
		}
	}
	return kept;
}

function isOpenRequest(
	threadId: string | null,
	childThreadIds: readonly string[],
	entryThreadId: string,
): boolean {
	return (
		threadId !== null &&
		(entryThreadId === threadId || childThreadIds.includes(entryThreadId))
	);
}

export function activeRequest(
	requests: readonly ServerRequest[],
	threadId: string | null,
	childThreadIds: readonly string[],
): ServerRequest | null {
	return (
		requests.find((entry) =>
			isOpenRequest(threadId, childThreadIds, entry.threadId),
		) ?? null
	);
}

export function requestsElsewhere(
	requests: readonly ServerRequest[],
	threadId: string | null,
	childThreadIds: readonly string[],
): readonly ServerRequest[] {
	return requests.filter(
		(entry) => !isOpenRequest(threadId, childThreadIds, entry.threadId),
	);
}

export function dropSentFollowup(queue: readonly string[]): readonly string[] {
	return queue.slice(1);
}

export interface ScrollSnapshot {
	readonly count: number;
	readonly lastId: string | null;
}

export function shouldAutoScrollForUpdate(
	running: boolean,
	previous: ScrollSnapshot,
	next: ScrollSnapshot,
): boolean {
	if (!running) {
		return true;
	}
	return previous.count !== next.count || previous.lastId !== next.lastId;
}

export function itemsAwaitingApproval(
	requests: readonly ServerRequest[],
	threadId: string | null,
	childThreadIds: readonly string[],
): ReadonlySet<string> {
	return new Set(
		requests
			.filter((entry) =>
				isOpenRequest(threadId, childThreadIds, entry.threadId),
			)
			.map((entry) => entry.itemId),
	);
}

export function itemDisplayStatus(
	status: string,
	itemId: string,
	awaitingApproval: ReadonlySet<string>,
): string {
	return status === "inProgress" && awaitingApproval.has(itemId)
		? "awaitingApproval"
		: status;
}

export function acceptThreadStatus(
	applied: Readonly<Record<string, number>>,
	threadId: string,
	seq: number,
): Readonly<Record<string, number>> | null {
	const previous = applied[threadId] ?? 0;
	if (seq > 0 && seq < previous) {
		return null;
	}
	return { ...applied, [threadId]: Math.max(seq, previous) };
}

export function recordThreadTurn(
	completed: ReadonlySet<string>,
	threadId: string,
	status: TurnStatus | null,
): ReadonlySet<string> {
	const done = status === "completed";
	if (completed.has(threadId) === done) {
		return completed;
	}
	const next = new Set(completed);
	if (done) {
		next.add(threadId);
	} else {
		next.delete(threadId);
	}
	return next;
}

export function lastTurnStatus(thread: ThreadDetail): TurnStatus | null {
	return thread.turns[thread.turns.length - 1]?.status ?? null;
}
