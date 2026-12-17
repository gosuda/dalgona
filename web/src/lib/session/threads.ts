import { RpcError } from "../protocol";
import {
	acceptThreadStatus,
	lastTurnStatus,
	recordThreadTurn,
} from "../reducer";
import type {
	AdvisorSummary,
	FileMatch,
	ThreadActivity,
	ThreadDetail,
	ThreadListResult,
	ThreadSummary,
	ThreadTurnOutcomes,
} from "../types";
import {
	parseAdvisorStatusResponse,
	parseFuzzyFileSearchResponse,
	parseThreadListResponse,
	parseThreadSearchResponse,
	type ThreadSearchHit,
} from "../validation";
import type { RpcPort } from "./connection.svelte";

export const THREAD_PAGE_SIZE = 100;

function matchesFirstThreadPage(
	listed: readonly ThreadSummary[],
	page: readonly ThreadSummary[],
): boolean {
	return (
		page.length === Math.min(THREAD_PAGE_SIZE, listed.length) &&
		page.every((thread, index) => {
			const previous = listed[index];
			return (
				previous?.id === thread.id && previous.updatedAt === thread.updatedAt
			);
		})
	);
}

export async function fetchThreadPage(
	rpc: RpcPort,
	cursor: string | null = null,
): Promise<ThreadListResult> {
	const page = await rpc.call(
		"thread/list",
		cursor === null
			? { limit: THREAD_PAGE_SIZE }
			: { limit: THREAD_PAGE_SIZE, cursor },
		parseThreadListResponse,
	);
	return page.nextCursor !== null && page.nextCursor === cursor
		? { ...page, nextCursor: null }
		: page;
}

export async function recoverOlderThreadPage(
	fetchPage: (cursor: string | null) => Promise<ThreadListResult>,
	stillCurrent: () => boolean,
	cursor: string,
	listed: readonly ThreadSummary[],
): Promise<ThreadListResult> {
	const page = await fetchPage(cursor);
	const seen = new Set(listed.map((thread) => thread.id));
	const overlaps = page.threads.some((thread) => seen.has(thread.id));
	if (page.nextCursor !== null && !overlaps) return page;

	const recovered: ThreadSummary[] = [];
	const visited = new Set<string | null>([cursor]);
	let earlier: string | null = null;
	while (!visited.has(earlier)) {
		if (!stillCurrent()) throw new Error("connection changed");
		visited.add(earlier);
		const prefix = await fetchPage(earlier);
		if (
			earlier === null &&
			!overlaps &&
			matchesFirstThreadPage(listed, prefix.threads)
		) {
			return page;
		}
		for (const thread of prefix.threads) {
			if (seen.has(thread.id)) continue;
			seen.add(thread.id);
			recovered.push(thread);
		}
		earlier = prefix.nextCursor;
	}
	return {
		threads: [...recovered, ...page.threads],
		nextCursor: page.nextCursor,
	};
}

export function upsertThreadDetail(
	threads: readonly ThreadSummary[],
	threadTurnOutcomes: ThreadTurnOutcomes,
	thread: ThreadDetail,
): {
	readonly threads: readonly ThreadSummary[];
	readonly threadTurnOutcomes: ThreadTurnOutcomes;
} {
	const nextOutcomes = recordThreadTurn(
		threadTurnOutcomes,
		thread.summary.id,
		lastTurnStatus(thread),
	);
	const summary = thread.summary;
	const index = threads.findIndex((entry) => entry.id === summary.id);
	if (index < 0) {
		return {
			threads: [summary, ...threads],
			threadTurnOutcomes: nextOutcomes,
		};
	}
	const nextThreads = threads.slice();
	nextThreads[index] = summary;
	return {
		threads: nextThreads,
		threadTurnOutcomes: nextOutcomes,
	};
}

export function withThreadPreview(
	threads: readonly ThreadSummary[],
	threadId: string,
	text: string,
): readonly ThreadSummary[] {
	return threads.map((thread) =>
		thread.id === threadId && thread.preview === ""
			? { ...thread, preview: text }
			: thread,
	);
}

export function withThreadStatus(
	threads: readonly ThreadSummary[],
	statusSeq: Readonly<Record<string, number>>,
	threadId: string,
	seq: number,
	status: ThreadActivity,
	activeFlags: readonly string[],
): {
	readonly threads: readonly ThreadSummary[];
	readonly statusSeq: Readonly<Record<string, number>>;
} | null {
	const seqs = acceptThreadStatus(statusSeq, threadId, seq);
	if (seqs === null) return null;
	return {
		statusSeq: seqs,
		threads: threads.map((thread) =>
			thread.id === threadId ? { ...thread, status, activeFlags } : thread,
		),
	};
}

export function withThreadName(
	threads: readonly ThreadSummary[],
	threadId: string,
	name: string,
): readonly ThreadSummary[] {
	return threads.map((thread) =>
		thread.id === threadId ? { ...thread, title: name } : thread,
	);
}

export async function fetchAdvisor(
	rpc: RpcPort,
	threadId: string,
): Promise<AdvisorSummary> {
	try {
		const advisors = await rpc.call(
			"dalgona/advisor/status",
			{ threadId },
			parseAdvisorStatusResponse,
		);
		return { kind: "loaded", advisors };
	} catch (error) {
		return error instanceof RpcError && error.code === -32001
			? { kind: "off" }
			: { kind: "unavailable" };
	}
}

export async function searchThreadsRpc(
	rpc: RpcPort,
	stillCurrent: () => boolean,
	query: string,
	signal: AbortSignal,
): Promise<readonly ThreadSearchHit[]> {
	signal.throwIfAborted();
	const hits = await rpc.call(
		"dalgona/thread/search",
		{ query, limit: 50 },
		parseThreadSearchResponse,
	);
	signal.throwIfAborted();
	if (!stillCurrent()) throw new Error("Connection changed");
	return hits;
}

export async function searchFilesRpc(
	rpc: RpcPort,
	root: string | null,
	query: string,
): Promise<readonly FileMatch[]> {
	if (!root) return [];
	return rpc.call(
		"fuzzyFileSearch",
		{ query, roots: [root], cancellationToken: "composer" },
		parseFuzzyFileSearchResponse,
	);
}
