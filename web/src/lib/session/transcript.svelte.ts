import {
	type Attachments,
	messageInput,
	NO_ATTACHMENTS,
	type ShellRun,
	shellOutput,
	shellText,
} from "../attachments";
import { type AttentionKind, attentionOf } from "../notifications";
import {
	applyOpenThreadNotification,
	dropSentFollowup,
	emptyTranscript,
	type KnownChildThreads,
} from "../reducer";
import { turnSteerParams } from "../requests";
import type {
	AppNotification,
	OutputPage,
	RetryWait,
	TranscriptState,
} from "../types";
import {
	parseCommandExecResponse,
	parseOutputReadResponse,
	parseTurnStartResponse,
	parseTurnSteerResponse,
	parseVoidResponse,
} from "../validation";
import type { ConnectionManager } from "./connection.svelte";
import type { LoginStore } from "./login.svelte";
import { type Effects, isEffectKind } from "./notifications";
import type { RequestStore } from "./requests.svelte";
import type { ThreadStore } from "./threads.svelte";
import { errorMessage } from "./types";

const SHELL_TIMEOUT_MS = 120000;
const SHELL_OUTPUT_BYTES = 65536;

function shellArgv(command: string, platformFamily: string | null): string[] {
	return platformFamily === "windows"
		? ["cmd", "/C", command]
		: ["sh", "-c", command];
}

export interface TranscriptHost {
	readonly threads: ThreadStore;
	readonly requests: RequestStore;
	readonly login: LoginStore;
	readonly selectedModelOrNull: () => string | null;
	readonly sendMessage: (
		text: string,
		attachments?: Attachments,
	) => Promise<boolean>;
	readonly notifyAttention: (kind: AttentionKind, threadId: string) => void;
}

export class TranscriptStore {
	private readonly connection: ConnectionManager;
	private readonly host: TranscriptHost;
	private readonly effects: Effects;
	private shellCount = 0;

	transcript: TranscriptState = $state(emptyTranscript(null));
	transcriptRevision: number = $state(0);
	knownChildren: KnownChildThreads = $state({});
	queuedFollowups: readonly string[] = $state([]);
	sentTexts: readonly string[] = $state([]);
	retryWaits: Readonly<Record<string, RetryWait>> = $state({});
	reviewNote: string | null = $state(null);

	constructor(connection: ConnectionManager, host: TranscriptHost) {
		this.connection = connection;
		this.host = host;
		this.effects = {
			threadStarted: (notification) => {
				this.host.threads.upsertThread(notification.thread);
			},
			threadStatus: (notification) => {
				this.host.threads.applyStatusNotification(
					notification.threadId,
					notification.seq,
					notification.status,
					notification.activeFlags,
				);
			},
			retryWait: (notification) => {
				const { [notification.threadId]: _, ...others } = this.retryWaits;
				this.retryWaits =
					notification.remainingMs > 0
						? {
								...others,
								[notification.threadId]: {
									turnId: notification.turnId,
									remainingMs: notification.remainingMs,
								},
							}
						: others;
			},
			tokenUsage: (notification) => {
				this.host.threads.recordTokenUsage(
					notification.threadId,
					notification.usage,
				);
			},
			threadName: (notification) => {
				this.host.threads.applyNameNotification(
					notification.threadId,
					notification.name,
				);
			},
			advisorNote: (notification) => {
				if (notification.threadId === this.host.threads.activeThreadId) {
					void this.host.threads.loadAdvisor(notification.threadId);
				}
			},
			requestResolved: (notification) => {
				this.host.requests.handleResolved(notification);
			},
			requestWarning: (notification) => {
				this.host.requests.handleWarning(notification);
			},
			loginCompleted: (notification) => {
				this.host.login.handleCompleted(notification);
			},
			fileChangesUpdated: (notification) => {
				this.host.requests.recordPatchChanges(
					notification.threadId,
					notification.itemId,
					notification.changes,
				);
			},
		};
	}

	async readItemOutput(itemId: string, offset: number): Promise<OutputPage> {
		const threadId = this.host.threads.activeThreadId;
		if (threadId === null) throw new Error("No thread is open.");
		return this.connection
			.requireClient()
			.call(
				"dalgona/item/output/read",
				{ threadId, itemId, offset },
				parseOutputReadResponse,
			);
	}

	async sendMessage(
		text: string,
		attachments: Attachments = NO_ATTACHMENTS,
	): Promise<boolean> {
		const threadId = this.host.threads.activeThreadId;
		if (threadId === null) return false;
		try {
			const result = await this.connection.requireClient().call(
				"turn/start",
				{
					threadId,
					input: messageInput(text, attachments),
					model: this.host.selectedModelOrNull(),
				},
				parseTurnStartResponse,
			);
			const started = applyOpenThreadNotification(
				{
					transcript: this.transcript,
					knownChildren: this.knownChildren,
					activeThreadId: this.host.threads.activeThreadId,
				},
				{
					type: "turnStarted",
					threadId,
					turn: result.turn,
				},
			);
			this.transcript = started.transcript;
			this.host.threads.recordPreview(threadId, text);
			this.sentTexts = [...this.sentTexts, text];
			return true;
		} catch (error) {
			this.connection.reportFailure(
				"Unable to send message",
				error,
				() => void this.host.sendMessage(text, attachments),
			);
			return false;
		}
	}

	runShell(command: string): Promise<ShellRun | null> | null {
		const threadId = this.host.threads.activeThreadId;
		const cwd = this.host.threads.threads.find(
			(thread) => thread.id === threadId,
		)?.cwd;
		if (threadId === null || !cwd) {
			this.connection.notices.notify(
				"info",
				"Open a thread before running a shell command",
			);
			return null;
		}
		return this.execShell(threadId, cwd, command);
	}

	async steerMessage(text: string): Promise<void> {
		const threadId = this.host.threads.activeThreadId;
		const turnId = this.transcript.turnId;
		if (threadId === null || turnId === null) return;
		try {
			await this.connection
				.requireClient()
				.call(
					"turn/steer",
					turnSteerParams(threadId, turnId, text),
					parseTurnSteerResponse,
				);
			this.sentTexts = [...this.sentTexts, text];
		} catch (error) {
			this.connection.reportFailure(
				"Unable to steer turn",
				error,
				() => void this.steerMessage(text),
			);
		}
	}

	queueFollowup(text: string): void {
		if (this.transcript.turnStatus !== "inProgress") {
			void this.host.sendMessage(text);
			return;
		}
		this.queuedFollowups = [...this.queuedFollowups, text];
	}

	editFollowup(index: number): string | undefined {
		const text = this.queuedFollowups[index];
		if (text === undefined) return undefined;
		this.removeFollowup(index);
		return text;
	}

	removeFollowup(index: number): void {
		this.queuedFollowups = this.queuedFollowups.filter(
			(_, position) => position !== index,
		);
	}

	async interruptTurn(): Promise<void> {
		const threadId = this.host.threads.activeThreadId;
		const turnId = this.transcript.turnId;
		if (threadId === null || turnId === null) return;
		try {
			await this.connection
				.requireClient()
				.call("turn/interrupt", { threadId, turnId }, parseVoidResponse);
		} catch (error) {
			this.connection.reportFailure(
				"Unable to interrupt turn",
				error,
				() => void this.interruptTurn(),
			);
		}
	}

	handleNotification(notification: AppNotification): void {
		const previous = this.transcript;
		const update = applyOpenThreadNotification(
			{
				transcript: this.transcript,
				knownChildren: this.knownChildren,
				activeThreadId: this.host.threads.activeThreadId,
			},
			notification,
		);
		const applied = update.transcript !== previous;
		if (applied) this.transcriptRevision += 1;
		this.transcript = update.transcript;
		this.knownChildren = update.knownChildren;
		if (update.transcript.turnStatus !== previous.turnStatus) {
			this.reviewNote = null;
		}
		if (
			(notification.type === "toolJudged" ||
				notification.type === "turnJudged") &&
			(notification.review.verdict === "flagged" ||
				notification.review.verdict === "error") &&
			applied
		) {
			this.reviewNote = notification.review.summary;
		}
		if (
			notification.type === "turnStarted" ||
			notification.type === "turnCompleted"
		) {
			this.host.threads.recordTurnStatus(
				notification.threadId,
				notification.turn.status,
			);
		}
		if (notification.type === "turnCompleted") {
			const { [notification.threadId]: wait, ...others } = this.retryWaits;
			if (wait?.turnId === notification.turn.id) this.retryWaits = others;
			const attention = attentionOf(notification.turn.status);
			if (attention !== null) {
				this.host.notifyAttention(attention, notification.threadId);
			}
		}
		if (isEffectKind(notification.type)) {
			const effect = this.effects[notification.type] as (
				value: AppNotification,
			) => void;
			effect(notification);
		}
		if (update.sendFollowup && this.host.threads.activeThreadId !== null) {
			this.sendNextFollowup(this.host.threads.activeThreadId);
		}
	}

	private async execShell(
		threadId: string,
		cwd: string,
		command: string,
	): Promise<ShellRun | null> {
		const n = ++this.shellCount;
		const id = `shell-${n}`;
		const started = Date.now();
		try {
			const result = await this.connection.requireClient().call(
				"command/exec",
				{
					command: shellArgv(command, this.connection.platformFamily),
					cwd,
					timeoutMs: SHELL_TIMEOUT_MS,
					outputBytesCap: SHELL_OUTPUT_BYTES,
				},
				parseCommandExecResponse,
			);
			const { output, lines } = shellOutput(result.stdout, result.stderr);
			const shown = this.appendShellRow(threadId, {
				id,
				command,
				output,
				status: result.exitCode === 0 ? "completed" : "failed",
				exitCode: result.exitCode,
				durationMs: Date.now() - started,
			});
			if (!shown) return null;
			return {
				n,
				exitCode: result.exitCode,
				lines,
				text: shellText(command, result.exitCode, output),
			};
		} catch (error) {
			this.appendShellRow(threadId, {
				id,
				command,
				output: errorMessage(error),
				status: "failed",
				exitCode: null,
				durationMs: Date.now() - started,
			});
			return null;
		}
	}

	private appendShellRow(
		threadId: string,
		item: {
			readonly id: string;
			readonly command: string;
			readonly output: string;
			readonly status: string;
			readonly exitCode: number | null;
			readonly durationMs: number | null;
		},
	): boolean {
		if (this.transcript.threadId !== threadId) return false;
		this.transcript = {
			...this.transcript,
			items: [...this.transcript.items, { kind: "commandExecution", ...item }],
		};
		return true;
	}

	private sendNextFollowup(threadId: string): void {
		const next = this.queuedFollowups[0];
		if (next === undefined || this.host.threads.activeThreadId !== threadId) {
			return;
		}
		this.queuedFollowups = dropSentFollowup(this.queuedFollowups);
		void this.host.sendMessage(next);
	}
}
