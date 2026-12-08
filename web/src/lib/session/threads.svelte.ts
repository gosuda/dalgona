import { RpcError } from "../protocol";
import {
	acceptThreadStatus,
	appendThreadPage,
	emptyTranscript,
	type KnownChildThreads,
	lastTurnStatus,
	recordThreadTurn,
	transcriptForThread,
} from "../reducer";
import type {
	AdvisorSummary,
	FileMatch,
	MailStatus,
	ReviewTarget,
	StatusInfo,
	ThreadActivity,
	ThreadDetail,
	ThreadListResult,
	ThreadSummary,
	TokenUsage,
	TranscriptState,
	TreeTurn,
	TurnStatus,
} from "../types";
import {
	parseAdvisorStatusResponse,
	parseFuzzyFileSearchResponse,
	parseMailStatusResponse,
	parseThreadListResponse,
	parseThreadReadResponse,
	parseThreadSearchResponse,
	parseThreadStartResponse,
	parseThreadTreeResponse,
	parseVoidResponse,
	type ThreadSearchHit,
} from "../validation";
import type { ConnectionManager } from "./connection.svelte";

const THREAD_PAGE_SIZE = 100;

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

export interface ThreadHost {
	readonly listThreads: (cursor: string | null) => Promise<ThreadListResult>;
	readonly selectThread: (threadId: string) => Promise<void>;
	readonly createThread: () => Promise<void>;
	readonly loadMoreThreads: () => Promise<void>;
	readonly getKnownChildren: () => KnownChildThreads;
	readonly setTranscript: (transcript: TranscriptState) => void;
	readonly keepPendingPatchChanges: () => void;
	readonly clearQueuedFollowups: () => void;
	readonly applyOpenedStatus: (status: StatusInfo) => void;
	readonly selectedModelOrNull: () => string | null;
}

export class ThreadStore {
	private readonly connection: ConnectionManager;
	private readonly host: ThreadHost;
	private selectionGeneration = 0;
	private threadPageNoticeId = 0;
	private openCwd: string | null = $state(null);

	threads: readonly ThreadSummary[] = $state([]);
	activeThreadId: string | null = $state(null);
	loadingThreads: boolean = $state(false);
	nextThreadCursor: string | null = $state(null);
	loadingTranscript: boolean = $state(false);
	startingThread: boolean = $state(false);
	statusSeq: Readonly<Record<string, number>> = $state({});
	completedThreadIds: ReadonlySet<string> = $state(new Set());
	usage: Readonly<Record<string, TokenUsage>> = $state({});
	advisor: AdvisorSummary = $state({ kind: "unknown" });

	constructor(connection: ConnectionManager, host: ThreadHost) {
		this.connection = connection;
		this.host = host;
	}

	get fileSearchRoot(): string | null {
		return this.activeThreadId === null ? null : this.openCwd;
	}

	resetForConnect(): void {
		this.nextThreadCursor = null;
		this.loadingThreads = false;
	}

	bumpSelection(): void {
		this.selectionGeneration += 1;
	}

	async listThreads(cursor: string | null = null): Promise<ThreadListResult> {
		const page = await this.connection
			.requireClient()
			.call(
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

	async listOlderThreads(
		cursor: string,
		listed: readonly ThreadSummary[],
	): Promise<ThreadListResult> {
		const generation = this.connection.generation;
		const page = await this.host.listThreads(cursor);
		const seen = new Set(listed.map((thread) => thread.id));
		const overlaps = page.threads.some((thread) => seen.has(thread.id));
		if (page.nextCursor !== null && !overlaps) return page;

		const recovered: ThreadSummary[] = [];
		const visited = new Set<string | null>([cursor]);
		let earlier: string | null = null;
		while (!visited.has(earlier)) {
			if (generation !== this.connection.generation) {
				throw new Error("connection changed");
			}
			visited.add(earlier);
			const prefix = await this.host.listThreads(earlier);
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

	async loadThreads(
		generation: number,
		cursor: string | null = null,
	): Promise<void> {
		this.loadingThreads = true;
		try {
			const result =
				cursor === null
					? await this.host.listThreads(null)
					: await this.listOlderThreads(cursor, this.threads);
			if (generation !== this.connection.generation) return;
			this.nextThreadCursor = result.nextCursor;
			this.threads =
				cursor === null
					? result.threads
					: appendThreadPage(this.threads, result.threads);
			if (cursor === null && this.activeThreadId !== null) {
				await this.host.selectThread(this.activeThreadId);
			}
		} finally {
			if (generation === this.connection.generation) {
				this.loadingThreads = false;
			}
		}
	}

	async loadMoreThreads(): Promise<void> {
		const cursor = this.nextThreadCursor;
		if (
			cursor === null ||
			this.loadingThreads ||
			this.connection.state !== "connected"
		) {
			return;
		}
		const generation = this.connection.generation;
		if (this.threadPageNoticeId !== 0) {
			this.connection.notices.dismiss(this.threadPageNoticeId);
			this.threadPageNoticeId = 0;
		}
		try {
			await this.loadThreads(generation, cursor);
		} catch (error) {
			if (generation === this.connection.generation) {
				this.threadPageNoticeId = this.connection.reportFailure(
					"Unable to load more threads",
					error,
					() => {
						if (
							generation === this.connection.generation &&
							cursor === this.nextThreadCursor
						) {
							void this.host.loadMoreThreads();
						}
					},
				);
			}
		}
	}

	async searchThreads(
		query: string,
		signal: AbortSignal,
	): Promise<readonly ThreadSearchHit[]> {
		const generation = this.connection.generation;
		signal.throwIfAborted();
		const hits = await this.connection
			.requireClient()
			.call(
				"dalgona/thread/search",
				{ query, limit: 50 },
				parseThreadSearchResponse,
			);
		signal.throwIfAborted();
		if (generation !== this.connection.generation) {
			throw new Error("Connection changed");
		}
		return hits;
	}

	async searchFiles(query: string): Promise<readonly FileMatch[]> {
		const root = this.fileSearchRoot;
		if (!root) return [];
		return this.connection
			.requireClient()
			.call(
				"fuzzyFileSearch",
				{ query, roots: [root], cancellationToken: "composer" },
				parseFuzzyFileSearchResponse,
			);
	}

	async threadTurns(): Promise<readonly TreeTurn[]> {
		const threadId = this.requireThread();
		return this.connection
			.requireClient()
			.call("dalgona/thread/tree", { threadId }, parseThreadTreeResponse);
	}

	async compactThread(): Promise<void> {
		const threadId = this.requireThread();
		await this.connection
			.requireClient()
			.call("thread/compact/start", { threadId }, parseVoidResponse);
	}

	async forkThread(lastTurnId: string): Promise<void> {
		const threadId = this.requireThread();
		const result = await this.connection
			.requireClient()
			.call("thread/fork", { threadId, lastTurnId }, parseThreadStartResponse);
		this.upsertThread(result.thread);
		await this.host.selectThread(result.thread.summary.id);
	}

	async setLeaf(turnId: string): Promise<void> {
		const threadId = this.requireThread();
		await this.connection
			.requireClient()
			.call("dalgona/thread/leaf/set", { threadId, turnId }, parseVoidResponse);
		await this.host.selectThread(threadId);
	}

	async rewindTo(beforeTurnId: string): Promise<void> {
		const threadId = this.requireThread();
		await this.connection
			.requireClient()
			.call("thread/revert", { threadId, beforeTurnId }, parseVoidResponse);
		await this.host.selectThread(threadId);
	}

	async refreshAdvisor(): Promise<void> {
		if (this.activeThreadId !== null) {
			await this.loadAdvisor(this.activeThreadId);
		}
	}

	async setAdvisor(enabled: boolean): Promise<void> {
		const threadId = this.requireThread();
		await this.connection
			.requireClient()
			.call("dalgona/advisor/set", { threadId, enabled }, parseVoidResponse);
		await this.loadAdvisor(threadId);
	}

	async resetAdvisor(): Promise<void> {
		const threadId = this.requireThread();
		await this.connection
			.requireClient()
			.call("dalgona/advisor/reset", { threadId }, parseVoidResponse);
		await this.loadAdvisor(threadId);
	}

	async readMail(): Promise<MailStatus> {
		const threadId = this.requireThread();
		return await this.connection
			.requireClient()
			.call("dalgona/mail/status", { threadId }, parseMailStatusResponse);
	}

	async setRunOnMail(runOnMail: boolean): Promise<MailStatus> {
		const threadId = this.requireThread();
		return await this.connection
			.requireClient()
			.call(
				"dalgona/mail/set",
				{ threadId, runOnMail },
				parseMailStatusResponse,
			);
	}

	async startReview(target: ReviewTarget): Promise<void> {
		const threadId = this.requireThread();
		await this.connection
			.requireClient()
			.call("review/start", { threadId, target }, parseVoidResponse);
	}

	async loadAdvisor(threadId: string): Promise<void> {
		try {
			const advisors = await this.connection
				.requireClient()
				.call(
					"dalgona/advisor/status",
					{ threadId },
					parseAdvisorStatusResponse,
				);
			if (threadId === this.activeThreadId) {
				this.advisor = { kind: "loaded", advisors };
			}
		} catch (error) {
			if (threadId !== this.activeThreadId) return;
			this.advisor =
				error instanceof RpcError && error.code === -32001
					? { kind: "off" }
					: { kind: "unavailable" };
		}
	}

	async selectThread(threadId: string): Promise<void> {
		const selection = ++this.selectionGeneration;
		this.loadingTranscript = true;
		try {
			const result = await this.connection
				.requireClient()
				.call("thread/resume", { threadId }, parseThreadStartResponse);
			if (selection !== this.selectionGeneration) return;
			this.upsertThread(result.thread);
			if (threadId !== this.activeThreadId) {
				this.host.clearQueuedFollowups();
				this.host.keepPendingPatchChanges();
			}
			this.activeThreadId = threadId;
			this.openCwd = result.cwd;
			this.host.setTranscript(
				transcriptForThread(result.thread, this.host.getKnownChildren()),
			);
			this.advisor = { kind: "unknown" };
			this.connection.notices.clearErrors();
			this.host.applyOpenedStatus(result.status);
			if (result.usage !== null) {
				this.usage = { ...this.usage, [threadId]: result.usage };
			}
			void this.loadAdvisor(threadId);
			if (result.thread.turns.length === 0) {
				await this.readThread(threadId, selection);
			}
		} catch (error) {
			if (selection === this.selectionGeneration) {
				this.connection.reportFailure(
					"Unable to open thread",
					error,
					() => void this.host.selectThread(threadId),
				);
				if (error instanceof RpcError && error.code === -32602) {
					this.activeThreadId = null;
					this.host.setTranscript(emptyTranscript(null));
				}
			}
		} finally {
			if (selection === this.selectionGeneration) {
				this.loadingTranscript = false;
			}
		}
	}

	async createThread(): Promise<void> {
		const selection = ++this.selectionGeneration;
		this.startingThread = true;
		try {
			const result = await this.connection
				.requireClient()
				.call(
					"thread/start",
					{ model: this.host.selectedModelOrNull() },
					parseThreadStartResponse,
				);
			if (selection !== this.selectionGeneration) return;
			this.loadingTranscript = false;
			this.upsertThread(result.thread);
			this.activeThreadId = result.thread.summary.id;
			this.openCwd = result.cwd;
			this.host.setTranscript(transcriptForThread(result.thread));
			this.host.applyOpenedStatus(result.status);
			if (result.usage !== null) {
				this.usage = {
					...this.usage,
					[result.thread.summary.id]: result.usage,
				};
			}
			this.host.clearQueuedFollowups();
			this.connection.notices.clearErrors();
			void this.loadAdvisor(result.thread.summary.id);
		} catch (error) {
			this.connection.reportFailure(
				"Unable to start thread",
				error,
				() => void this.host.createThread(),
			);
		} finally {
			this.startingThread = false;
		}
	}

	upsertThread(thread: ThreadDetail): void {
		this.completedThreadIds = recordThreadTurn(
			this.completedThreadIds,
			thread.summary.id,
			lastTurnStatus(thread),
		);
		const summary = thread.summary;
		const index = this.threads.findIndex((entry) => entry.id === summary.id);
		if (index < 0) {
			this.threads = [summary, ...this.threads];
			return;
		}
		const next = this.threads.slice();
		next[index] = summary;
		this.threads = next;
	}

	recordPreview(threadId: string, text: string): void {
		this.threads = this.threads.map((thread) =>
			thread.id === threadId && thread.preview === ""
				? { ...thread, preview: text }
				: thread,
		);
	}

	applyStatusNotification(
		threadId: string,
		seq: number,
		status: ThreadActivity,
		activeFlags: readonly string[],
	): void {
		const seqs = acceptThreadStatus(this.statusSeq, threadId, seq);
		if (seqs === null) return;
		this.statusSeq = seqs;
		this.threads = this.threads.map((thread) =>
			thread.id === threadId ? { ...thread, status, activeFlags } : thread,
		);
	}

	applyNameNotification(threadId: string, name: string): void {
		this.threads = this.threads.map((thread) =>
			thread.id === threadId ? { ...thread, title: name } : thread,
		);
	}

	recordTokenUsage(threadId: string, usage: TokenUsage): void {
		this.usage = { ...this.usage, [threadId]: usage };
	}

	recordTurnStatus(threadId: string, status: TurnStatus | null): void {
		this.completedThreadIds = recordThreadTurn(
			this.completedThreadIds,
			threadId,
			status,
		);
	}

	private async readThread(threadId: string, selection: number): Promise<void> {
		const thread = await this.connection
			.requireClient()
			.call(
				"thread/read",
				{ threadId, includeTurns: true },
				parseThreadReadResponse,
			);
		this.completedThreadIds = recordThreadTurn(
			this.completedThreadIds,
			thread.summary.id,
			lastTurnStatus(thread),
		);
		if (selection === this.selectionGeneration) {
			this.host.setTranscript(
				transcriptForThread(thread, this.host.getKnownChildren()),
			);
		}
	}

	private requireThread(): string {
		if (this.activeThreadId === null) throw new Error("No thread is open.");
		return this.activeThreadId;
	}
}
