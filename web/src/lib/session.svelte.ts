import {
	type Attachments,
	messageInput,
	NO_ATTACHMENTS,
	type ShellRun,
	shellOutput,
	shellText,
} from "./attachments";
import {
	type PanelKind,
	panelsRefusedWhileRunning,
	slashCommands,
} from "./commands";
import { threadTitle } from "./labels";
import {
	type AttentionKind,
	attentionOf,
	attentionTexts,
	type DesktopNotifications,
	desktopState,
	notificationPermission,
	visibilityState,
} from "./notifications";
import { RpcError, rpcSocketUrl, tokenFromHash } from "./protocol";
import { questionResponse, resolutionNotice } from "./question";
import {
	acceptThreadStatus,
	activeRequest,
	appendThreadPage,
	applyOpenThreadNotification,
	dropSentFollowup,
	emptyTranscript,
	forgetPatchChanges,
	itemKey,
	itemsAwaitingApproval,
	type KnownChildThreads,
	keepPendingPatchChanges,
	lastTurnStatus,
	type PatchChanges,
	patchChangesFor,
	recordPatchChanges,
	recordThreadTurn,
	requestsElsewhere,
	resolveRequest,
	trackRequest,
	transcriptForThread,
} from "./reducer";
import { turnSteerParams } from "./requests";
import type { SettingEdit } from "./settings";
import {
	applyTheme,
	parseThemeSetting,
	type ThemeSetting,
} from "./theme/theme";
import type {
	AdvisorSummary,
	AppNotification,
	ApprovalDecision,
	ApprovalRequest,
	ConnectionState,
	FileChange,
	FileMatch,
	JsonValue,
	KeywordDefinition,
	KeywordMatch,
	LoginFlow,
	LoginMethod,
	LoginProvider,
	MailStatus,
	ModelOption,
	Notice,
	NoticeAction,
	NoticeTone,
	OutputPage,
	QuestionRequest,
	QuestionSelection,
	QuestionSubmission,
	RequestId,
	RetryWait,
	ReviewTarget,
	RpcHandlers,
	ServerRequest,
	StatusInfo,
	ThreadDetail,
	ThreadListResult,
	ThreadSummary,
	TokenUsage,
	TranscriptState,
	TreeTurn,
	WaitingElsewhere,
} from "./types";
import type { SettingValue, ThreadSearchHit } from "./validation";
import {
	parseAdvisorStatusResponse,
	parseCommandExecResponse,
	parseConfigReadResponse,
	parseFuzzyFileSearchResponse,
	parseInitializeResponse,
	parseKeywordMatches,
	parseKeywordsResponse,
	parseLoginProvidersResponse,
	parseLoginStartResponse,
	parseMailStatusResponse,
	parseModelListResponse,
	parseOutputReadResponse,
	parseSettingsReadResponse,
	parseThreadListResponse,
	parseThreadReadResponse,
	parseThreadSearchResponse,
	parseThreadStartResponse,
	parseThreadTreeResponse,
	parseTurnStartResponse,
	parseTurnSteerResponse,
	parseVoidResponse,
} from "./validation";
import { parseVerbosity, type Verbosity } from "./verbosity";

export interface RpcPort {
	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T>;
	notify(method: string, params: JsonValue): void;
	respond(id: RequestId, result: JsonValue): void;
	open(): Promise<void>;
	close(): void;
}

interface SessionLocation {
	readonly hash: string;
	readonly host: string;
	readonly pathname: string;
	readonly protocol: string;
	readonly search: string;
}

function applyThemeToPage(setting: ThemeSetting): void {
	if (typeof document === "undefined") return;
	applyTheme(setting, document, localStorage);
}

const MAX_NOTICES = 5;
const THREAD_PAGE_SIZE = 100;
const RECONNECT_ATTEMPTS = 3;
const RECONNECT_FIRST_WAIT_MS = 1000;
const CONNECT_DEADLINE_MS = 30000;
const STABLE_CONNECTION_MS = 20000;

const SHELL_TIMEOUT_MS = 120000;
const SHELL_OUTPUT_BYTES = 65536;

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

function shellArgv(command: string, platformFamily: string | null): string[] {
	return platformFamily === "windows"
		? ["cmd", "/C", command]
		: ["sh", "-c", command];
}

type Effect<K extends AppNotification["type"]> = (
	notification: Extract<AppNotification, { readonly type: K }>,
) => void;

const effectKinds = [
	"threadStarted",
	"threadStatus",
	"threadName",
	"advisorNote",
	"requestResolved",
	"requestWarning",
	"retryWait",
	"tokenUsage",
	"fileChangesUpdated",
	"loginCompleted",
] as const;

type EffectKind = (typeof effectKinds)[number];

const reducerKinds = [
	"turnStarted",
	"turnCompleted",
	"itemStarted",
	"itemCompleted",
	"delta",
	"error",
	"plan",
	"childSpawned",
	"toolJudged",
	"turnJudged",
] as const;

type ReducerKind = (typeof reducerKinds)[number];

const _everyNotificationListed: [
	Exclude<AppNotification["type"], EffectKind | ReducerKind>,
] extends [never]
	? true
	: never = true;

type Effects = { readonly [K in EffectKind]: Effect<K> };

function isEffectKind(type: AppNotification["type"]): type is EffectKind {
	return (effectKinds as readonly string[]).includes(type);
}

export class Session {
	private readonly dial: (url: string, handlers: RpcHandlers) => RpcPort;
	private readonly applyThemeSetting: (setting: ThemeSetting) => void;
	private location: SessionLocation = {
		hash: "",
		host: "",
		pathname: "/",
		protocol: "http:",
		search: "",
	};
	private client: RpcPort | undefined;
	private platformFamily: string | null = null;
	private shellCount = 0;
	private connectionGeneration = 0;
	private lostGeneration = 0;
	private reconnectAttempt = 0;
	private reconnectNoticeId = 0;
	private threadPageNoticeId = 0;
	private cancelScheduledAttempt: (() => void) | null = null;
	private cancelStableCheck: (() => void) | null = null;
	private selectionGeneration = 0;
	private openCwd: string | null = $state(null);
	private accessToken = "";
	private readonly effects: Effects;

	connection: ConnectionState = $state("idle");
	threads: readonly ThreadSummary[] = $state([]);
	activeThreadId: string | null = $state(null);
	transcript: TranscriptState = $state(emptyTranscript(null));
	transcriptRevision: number = $state(0);
	models: readonly ModelOption[] = $state([]);

	get modelAcceptsImages(): boolean {
		const model = this.models.find((entry) => entry.id === this.selectedModel);
		return model === undefined || model.inputModalities.includes("image");
	}
	selectedModel: string = $state("");
	status: StatusInfo = $state({
		model: "Default",
		approval: "auto",
		sandbox: "workspace-write",
		effort: null,
	});
	usage: Readonly<Record<string, TokenUsage>> = $state({});
	statusHide: readonly string[] = $state([]);
	userAgent: string | null = $state(null);
	keywords: readonly KeywordDefinition[] = $state([]);
	advisor: AdvisorSummary = $state({ kind: "unknown" });
	requests: readonly ServerRequest[] = $state([]);
	timedOutQuestions: ReadonlySet<string> = $state(new Set());
	questionSubmissions: ReadonlyMap<RequestId, QuestionSubmission> = $state.raw(
		new Map(),
	);
	patchChanges: PatchChanges = $state({});
	knownChildren: KnownChildThreads = $state({});
	queuedFollowups: readonly string[] = $state([]);
	sentTexts: readonly string[] = $state([]);
	loadingThreads: boolean = $state(false);
	nextThreadCursor: string | null = $state(null);
	loadingTranscript: boolean = $state(false);
	startingThread: boolean = $state(false);
	notices: readonly Notice[] = $state([]);
	statusSeq: Readonly<Record<string, number>> = $state({});
	retryWaits: Readonly<Record<string, RetryWait>> = $state({});
	reviewNote: string | null = $state(null);
	completedThreadIds: ReadonlySet<string> = $state(new Set());
	verbosity: Verbosity = $state("medium");
	settingValues: readonly SettingValue[] = $state([]);
	panel: PanelKind | null = $state(null);
	private panelGeneration = 0;
	loginProviders: readonly LoginProvider[] = $state([]);
	login: LoginFlow | null = $state.raw(null);
	panelTurnId: string | null = $state(null);
	desktopNotifications: DesktopNotifications = $state(
		desktopState(notificationPermission()),
	);
	private noticeSeq = 0;

	running: boolean = $derived(this.transcript.turnStatus === "inProgress");
	retryRemainingMs: number | null = $derived.by(() => {
		const wait =
			this.activeThreadId === null
				? undefined
				: this.retryWaits[this.activeThreadId];
		if (wait === undefined || wait.turnId !== this.transcript.turnId) {
			return null;
		}
		return wait.remainingMs;
	});
	currentRequest: ServerRequest | null = $derived(
		activeRequest(
			this.requests,
			this.activeThreadId,
			this.transcript.childThreadIds,
		),
	);
	waitingElsewhere: WaitingElsewhere = $derived.by(() => {
		const waiting = requestsElsewhere(
			this.requests,
			this.activeThreadId,
			this.transcript.childThreadIds,
		);
		return { count: waiting.length, threadId: waiting[0]?.threadId ?? null };
	});
	awaitingApproval: ReadonlySet<string> = $derived(
		itemsAwaitingApproval(
			this.requests,
			this.activeThreadId,
			this.transcript.childThreadIds,
		),
	);
	approvalChanges: readonly FileChange[] = $derived.by(() => {
		const request = this.currentRequest;
		if (request === null) return [];
		const changes = patchChangesFor(
			this.patchChanges,
			request.threadId,
			request.itemId,
		);
		if (changes !== null) return changes;
		const item = this.transcript.items.find(
			(entry) => entry.id === request.itemId && entry.turnId === request.turnId,
		);
		return item?.kind === "fileChange" ? item.changes : [];
	});
	activeTitle: string = $derived.by(() => {
		const thread = this.threads.find(
			(entry) => entry.id === this.activeThreadId,
		);
		return thread === undefined ? "No thread selected" : threadTitle(thread);
	});

	history: readonly string[] = $derived.by(() => {
		const texts: string[] = [];
		const prompts = this.transcript.items.flatMap((item) =>
			item.kind === "userMessage" ? [item.text] : [],
		);
		for (const text of prompts) {
			if (text !== "" && texts[texts.length - 1] !== text) texts.push(text);
		}
		for (const text of this.sentTexts) {
			if (text !== "" && !texts.includes(text)) texts.push(text);
		}
		return texts;
	});

	constructor(
		dial: (url: string, handlers: RpcHandlers) => RpcPort,
		applyThemeSetting: (setting: ThemeSetting) => void = applyThemeToPage,
	) {
		this.dial = dial;
		this.applyThemeSetting = applyThemeSetting;
		this.effects = {
			threadStarted: (notification) => {
				this.upsertThread(notification.thread);
			},
			threadStatus: (notification) => {
				const seqs = acceptThreadStatus(
					this.statusSeq,
					notification.threadId,
					notification.seq,
				);
				if (seqs === null) return;
				this.statusSeq = seqs;
				this.threads = this.threads.map((thread) =>
					thread.id === notification.threadId
						? {
								...thread,
								status: notification.status,
								activeFlags: notification.activeFlags,
							}
						: thread,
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
				this.usage = {
					...this.usage,
					[notification.threadId]: notification.usage,
				};
			},
			threadName: (notification) => {
				this.threads = this.threads.map((thread) =>
					thread.id === notification.threadId
						? { ...thread, title: notification.name }
						: thread,
				);
			},
			advisorNote: (notification) => {
				if (notification.threadId === this.activeThreadId) {
					void this.loadAdvisor(notification.threadId);
				}
			},
			requestResolved: (notification) => {
				const request = this.requests.find(
					(entry) => entry.id === notification.requestId,
				);
				if (request === undefined) return;
				if (notification.resolution === "timedOut") {
					this.timedOutQuestions = new Set([
						...this.timedOutQuestions,
						itemKey(request.turnId, request.itemId),
					]);
				}
				const submitted = this.questionSubmissions.has(request.id);
				this.settleRequest(request);
				const text = resolutionNotice(notification.resolution, submitted);
				if (text !== null) this.notify("info", text);
			},
			requestWarning: (notification) => {
				const submission = this.questionSubmissions.get(notification.requestId);
				const request = this.requests.find(
					(open) => open.id === notification.requestId,
				);
				if (
					submission === undefined ||
					request?.threadId !== notification.threadId
				) {
					return;
				}
				this.questionSubmissions = new Map(this.questionSubmissions).set(
					notification.requestId,
					{
						selections: submission.selections,
						correction: {
							field: notification.field,
							reason: notification.reason,
							message: notification.message,
						},
					},
				);
			},
			loginCompleted: (notification) => {
				this.loginCompleted(notification);
			},
			fileChangesUpdated: (notification) => {
				this.patchChanges = recordPatchChanges(
					this.patchChanges,
					notification.threadId,
					notification.itemId,
					notification.changes,
				);
			},
		};
	}

	start(location: SessionLocation): void {
		this.location = location;
		void this.connect();
	}

	stop(): void {
		this.connectionGeneration += 1;
		this.cancelReconnect();
		this.client?.close();
	}

	notify(
		tone: NoticeTone,
		text: string,
		actions: readonly NoticeAction[] = [],
	): void {
		const id = ++this.noticeSeq;
		const kept = this.notices.filter((notice) => notice.text !== text);
		this.notices = [...kept, { id, tone, text, actions }].slice(-MAX_NOTICES);
	}

	dismiss(id: number): void {
		this.notices = this.notices.filter((notice) => notice.id !== id);
	}

	openPanel(kind: PanelKind, turnId: string | null = null): void {
		if (this.running && panelsRefusedWhileRunning[kind] === true) {
			this.refuseWhileRunning(kind);
			return;
		}
		if (this.panel === "login" && kind !== "login") this.cancelLogin();
		this.panelGeneration += 1;
		this.panel = kind;
		this.panelTurnId = turnId;
		if (kind === "login") {
			this.loadLoginProviders().catch((error: unknown) =>
				this.reportFailure(
					"Unable to load login providers",
					error instanceof Error ? error : String(error),
					() => this.openPanel("login"),
				),
			);
		}
	}

	closePanel(): void {
		if (this.panel === "login") this.cancelLogin();
		this.panelGeneration += 1;
		this.panel = null;
		this.panelTurnId = null;
	}

	get openedPanel(): number {
		return this.panelGeneration;
	}

	closePanelIf(generation: number): void {
		if (generation === this.panelGeneration) this.closePanel();
	}

	private refuseWhileRunning(kind: PanelKind): void {
		const name =
			slashCommands.find((command) => command.panel === kind)?.name ?? kind;
		const text = `/${name} is unavailable while a turn is working; wait for it to finish or interrupt it first`;
		this.notify("warning", text, [
			{ label: "Interrupt", run: () => void this.interruptTurn() },
			{
				label: "Close",
				run: () => {
					this.notices = this.notices.filter((notice) => notice.text !== text);
				},
			},
		]);
	}

	async listThreads(cursor: string | null = null): Promise<ThreadListResult> {
		const page = await this.requireClient().call(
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
		const generation = this.connectionGeneration;
		const page = await this.listThreads(cursor);
		const seen = new Set(listed.map((thread) => thread.id));
		const overlaps = page.threads.some((thread) => seen.has(thread.id));
		if (page.nextCursor !== null && !overlaps) return page;

		const recovered: ThreadSummary[] = [];
		const visited = new Set<string | null>([cursor]);
		let earlier: string | null = null;
		while (!visited.has(earlier)) {
			if (generation !== this.connectionGeneration)
				throw new Error("connection changed");
			visited.add(earlier);
			const prefix = await this.listThreads(earlier);
			if (
				earlier === null &&
				!overlaps &&
				matchesFirstThreadPage(listed, prefix.threads)
			)
				return page;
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

	async loadMoreThreads(): Promise<void> {
		const cursor = this.nextThreadCursor;
		if (
			cursor === null ||
			this.loadingThreads ||
			this.connection !== "connected"
		)
			return;
		const generation = this.connectionGeneration;
		if (this.threadPageNoticeId !== 0) {
			this.dismiss(this.threadPageNoticeId);
			this.threadPageNoticeId = 0;
		}
		try {
			await this.loadThreads(generation, cursor);
		} catch (error) {
			if (generation === this.connectionGeneration) {
				this.reportFailure(
					"Unable to load more threads",
					error instanceof Error ? error : String(error),
					() => {
						if (
							generation === this.connectionGeneration &&
							cursor === this.nextThreadCursor
						)
							void this.loadMoreThreads();
					},
				);
				this.threadPageNoticeId = this.noticeSeq;
			}
		}
	}

	async searchThreads(
		query: string,
		signal: AbortSignal,
	): Promise<readonly ThreadSearchHit[]> {
		const generation = this.connectionGeneration;
		signal.throwIfAborted();
		const hits = await this.requireClient().call(
			"dalgona/thread/search",
			{ query, limit: 50 },
			parseThreadSearchResponse,
		);
		signal.throwIfAborted();
		if (generation !== this.connectionGeneration)
			throw new Error("Connection changed");
		return hits;
	}

	async threadTurns(): Promise<readonly TreeTurn[]> {
		const threadId = this.requireThread();
		return this.requireClient().call(
			"dalgona/thread/tree",
			{ threadId },
			parseThreadTreeResponse,
		);
	}

	async compactThread(): Promise<void> {
		const threadId = this.requireThread();
		await this.requireClient().call(
			"thread/compact/start",
			{ threadId },
			parseVoidResponse,
		);
	}

	async forkThread(lastTurnId: string): Promise<void> {
		const threadId = this.requireThread();
		const result = await this.requireClient().call(
			"thread/fork",
			{ threadId, lastTurnId },
			parseThreadStartResponse,
		);
		this.upsertThread(result.thread);
		await this.selectThread(result.thread.summary.id);
	}

	async setLeaf(turnId: string): Promise<void> {
		const threadId = this.requireThread();
		await this.requireClient().call(
			"dalgona/thread/leaf/set",
			{ threadId, turnId },
			parseVoidResponse,
		);
		await this.selectThread(threadId);
	}

	async rewindTo(beforeTurnId: string): Promise<void> {
		const threadId = this.requireThread();
		await this.requireClient().call(
			"thread/revert",
			{ threadId, beforeTurnId },
			parseVoidResponse,
		);
		await this.selectThread(threadId);
	}

	async refreshAdvisor(): Promise<void> {
		if (this.activeThreadId !== null)
			await this.loadAdvisor(this.activeThreadId);
	}

	async setAdvisor(enabled: boolean): Promise<void> {
		const threadId = this.requireThread();
		await this.requireClient().call(
			"dalgona/advisor/set",
			{ threadId, enabled },
			parseVoidResponse,
		);
		await this.loadAdvisor(threadId);
	}

	async resetAdvisor(): Promise<void> {
		const threadId = this.requireThread();
		await this.requireClient().call(
			"dalgona/advisor/reset",
			{ threadId },
			parseVoidResponse,
		);
		await this.loadAdvisor(threadId);
	}

	async readMail(): Promise<MailStatus> {
		const threadId = this.requireThread();
		return await this.requireClient().call(
			"dalgona/mail/status",
			{ threadId },
			parseMailStatusResponse,
		);
	}

	async setRunOnMail(runOnMail: boolean): Promise<MailStatus> {
		const threadId = this.requireThread();
		return await this.requireClient().call(
			"dalgona/mail/set",
			{ threadId, runOnMail },
			parseMailStatusResponse,
		);
	}

	async startReview(target: ReviewTarget): Promise<void> {
		const threadId = this.requireThread();
		await this.requireClient().call(
			"review/start",
			{ threadId, target },
			parseVoidResponse,
		);
	}

	private requireThread(): string {
		if (this.activeThreadId === null) throw new Error("No thread is open.");
		return this.activeThreadId;
	}

	private clearErrors(): void {
		this.notices = this.notices.filter((notice) => notice.tone !== "error");
	}

	async connect(): Promise<void> {
		this.cancelReconnect();
		await this.openConnection(false);
	}

	private async openConnection(automatic: boolean): Promise<void> {
		const generation = ++this.connectionGeneration;
		this.nextThreadCursor = null;
		this.loadingThreads = false;
		this.client?.close();
		this.cancelStable();
		this.requests = [];
		this.questionSubmissions = new Map();
		this.clearErrors();
		const hashed = tokenFromHash(this.location.hash);
		if (hashed !== "") {
			this.accessToken = hashed;
		}
		if (this.location.hash !== "") {
			history.replaceState(
				null,
				"",
				`${this.location.pathname}${this.location.search}`,
			);
		}
		if (this.accessToken === "") {
			this.connection = "disconnected";
			this.notify(
				"error",
				"The URL has no access token. Open the full URL printed by dalgona web.",
			);
			return;
		}
		const rpc = this.dial(this.websocketUrl(), {
			onNotification: (notification) => {
				if (generation === this.connectionGeneration)
					this.handleNotification(notification);
			},
			onRequest: (request) => {
				if (generation === this.connectionGeneration) {
					this.requests = trackRequest(this.requests, request);
					this.notifyAttention("waiting", request.threadId);
				}
			},
			onQuestion: (request) => {
				if (generation === this.connectionGeneration) {
					this.requests = trackRequest(this.requests, request);
					this.notifyAttention("waiting", request.threadId);
				}
			},
			onStateChange: (state) => {
				if (generation !== this.connectionGeneration) return;
				if (
					state === "connecting" &&
					(automatic || this.connection === "disconnected")
				) {
					return;
				}
				const dropped =
					this.connection === "connected" && state === "disconnected";
				this.connection = state;
				if (state === "connected") this.armStable();
				else this.cancelStable();
				if (dropped) this.connectionDropped(generation);
			},
			onError: (message) => {
				if (generation === this.connectionGeneration) {
					this.notify("error", `Connection error: ${message}.`, [
						this.reconnectAction(),
					]);
				}
			},
		});
		this.client = rpc;
		this.selectionGeneration += 1;
		try {
			await (automatic ? this.openWithinDeadline(rpc) : rpc.open());
			if (generation !== this.connectionGeneration) return;
			await this.initialize(rpc, generation);
		} catch (error) {
			this.connectFailed(generation, automatic, error);
		}
	}

	private async initialize(rpc: RpcPort, generation: number): Promise<void> {
		const info = await rpc.call(
			"initialize",
			{
				clientInfo: {
					name: "dalgona-web",
					title: "dalgona web",
					version: "0.1.0",
				},
				capabilities: null,
			},
			parseInitializeResponse,
		);
		if (generation !== this.connectionGeneration) return;
		this.userAgent = info.userAgent;
		this.platformFamily = info.platformFamily;
		rpc.notify("initialized", {});
		this.dismissReconnecting();
		const safeLoad = (title: string, load: () => Promise<void>) =>
			load().catch((error) => {
				if (generation === this.connectionGeneration) {
					this.reportFailure(
						title,
						error instanceof Error ? error : String(error),
						() => void safeLoad(title, load),
					);
				}
			});
		await Promise.all([
			safeLoad("Unable to load threads", () => this.loadThreads(generation)),
			safeLoad("Unable to load models", () => this.loadModels(generation)),
			safeLoad("Unable to load configuration", () =>
				this.loadConfig(generation),
			),
			safeLoad("Unable to load keywords", () => this.loadKeywords(generation)),
			safeLoad("Unable to load settings", () => this.loadSettings(generation)),
		]);
	}

	private async openWithinDeadline(rpc: RpcPort): Promise<void> {
		const deadline = Promise.withResolvers<never>();
		const timer = setTimeout(
			() => deadline.reject(new Error("connection timed out")),
			CONNECT_DEADLINE_MS,
		);
		try {
			await Promise.race([rpc.open(), deadline.promise]);
		} finally {
			clearTimeout(timer);
		}
	}

	private loseConnection(generation: number): boolean {
		if (
			generation !== this.connectionGeneration ||
			generation === this.lostGeneration
		) {
			return false;
		}
		this.lostGeneration = generation;
		this.connectionGeneration += 1;
		this.connection = "disconnected";
		this.cancelStable();
		this.client?.close();
		return true;
	}

	private connectionDropped(generation: number): void {
		if (this.loseConnection(generation)) this.scheduleReconnect();
	}

	private connectFailed(
		generation: number,
		automatic: boolean,
		error: unknown,
	): void {
		if (!this.loseConnection(generation)) return;
		if (automatic) {
			this.scheduleReconnect();
			return;
		}
		const detail = error instanceof Error ? error.message : String(error);
		this.notify(
			"error",
			`Unable to connect to dalgona: ${detail}. Check that dalgona web is still running.`,
			[this.reconnectAction()],
		);
	}

	private scheduleReconnect(): void {
		this.clearErrors();
		this.dismissReconnecting();
		if (this.reconnectAttempt >= RECONNECT_ATTEMPTS) {
			this.notify("error", "Disconnected from dalgona.", [
				this.reconnectAction(),
			]);
			return;
		}
		this.reconnectAttempt += 1;
		const attempt = this.reconnectAttempt;
		this.notify(
			"warning",
			`Reconnecting to dalgona (attempt ${attempt} of ${RECONNECT_ATTEMPTS}).`,
			[this.reconnectAction()],
		);
		this.reconnectNoticeId = this.noticeSeq;
		const wait = RECONNECT_FIRST_WAIT_MS * 2 ** (attempt - 1);
		const timer = setTimeout(() => {
			this.cancelScheduledAttempt = null;
			void this.openConnection(true);
		}, wait);
		this.cancelScheduledAttempt = () => clearTimeout(timer);
	}

	private cancelReconnect(): void {
		this.cancelScheduledAttempt?.();
		this.cancelScheduledAttempt = null;
		this.cancelStable();
		this.dismissReconnecting();
	}

	private dismissReconnecting(): void {
		if (this.reconnectNoticeId === 0) return;
		this.dismiss(this.reconnectNoticeId);
		this.reconnectNoticeId = 0;
	}

	private armStable(): void {
		this.cancelStable();
		const timer = setTimeout(() => {
			this.cancelStableCheck = null;
			this.reconnectAttempt = 0;
		}, STABLE_CONNECTION_MS);
		this.cancelStableCheck = () => clearTimeout(timer);
	}

	private cancelStable(): void {
		this.cancelStableCheck?.();
		this.cancelStableCheck = null;
	}

	private websocketUrl(): string {
		return rpcSocketUrl(
			this.location.host,
			this.location.protocol === "https:",
			this.accessToken,
		);
	}

	private requireClient(): RpcPort {
		if (this.client === undefined) throw new Error("rpc client is not ready");
		return this.client;
	}

	private reconnectAction(): NoticeAction {
		return { label: "Reconnect", run: () => void this.connect() };
	}

	private reportFailure(
		action: string,
		error: Error | string,
		retry: () => void,
	): void {
		const detail = typeof error === "string" ? error : error.message;
		const sentence = detail.endsWith(".") ? detail : `${detail}.`;
		const recovery: NoticeAction =
			this.connection === "connected"
				? { label: "Try again", run: retry }
				: this.reconnectAction();
		this.notify("error", `${action}: ${sentence}`, [recovery]);
	}

	private async loadThreads(
		generation: number,
		cursor: string | null = null,
	): Promise<void> {
		this.loadingThreads = true;
		try {
			const result =
				cursor === null
					? await this.listThreads()
					: await this.listOlderThreads(cursor, this.threads);
			if (generation !== this.connectionGeneration) return;
			this.nextThreadCursor = result.nextCursor;
			this.threads =
				cursor === null
					? result.threads
					: appendThreadPage(this.threads, result.threads);
			if (cursor === null && this.activeThreadId !== null)
				await this.selectThread(this.activeThreadId);
		} finally {
			if (generation === this.connectionGeneration) this.loadingThreads = false;
		}
	}

	private async loadModels(generation: number): Promise<void> {
		const result = await this.requireClient().call(
			"model/list",
			{ includeHidden: false },
			parseModelListResponse,
		);
		if (generation !== this.connectionGeneration) return;
		this.models = result;
		const selected = result.find((model) => model.id === this.selectedModel);
		const first = result.find((model) => !model.hidden);
		if (selected === undefined && first !== undefined)
			this.selectedModel = first.id;
	}

	private async loadConfig(generation: number): Promise<void> {
		const result = await this.requireClient().call(
			"config/read",
			{},
			parseConfigReadResponse,
		);
		if (generation !== this.connectionGeneration) return;
		if (this.activeThreadId === null) {
			this.status = result;
		} else {
			this.status = {
				...this.status,
				model: result.model,
				effort: result.effort,
			};
		}
		if (result.model) this.selectedModel = result.model;
	}

	async readItemOutput(itemId: string, offset: number): Promise<OutputPage> {
		const threadId = this.activeThreadId;
		if (threadId === null) throw new Error("No thread is open.");
		return this.requireClient().call(
			"dalgona/item/output/read",
			{ threadId, itemId, offset },
			parseOutputReadResponse,
		);
	}

	private async loadSettings(generation: number): Promise<void> {
		const settings = await this.requireClient().call(
			"dalgona/settings/read",
			{},
			parseSettingsReadResponse,
		);
		if (generation !== this.connectionGeneration) return;
		this.settingValues = settings;
		const theme = settings.find((setting) => setting.key === "theme");
		if (theme !== undefined)
			this.applyThemeSetting(parseThemeSetting(theme.value));
		const verbosity = settings.find((setting) => setting.key === "verbosity");
		if (verbosity !== undefined)
			this.verbosity = parseVerbosity(verbosity.value);
		const hidden = settings.find((setting) => setting.key === "statusHide");
		if (hidden !== undefined && Array.isArray(hidden.value))
			this.statusHide = hidden.value.filter(
				(item): item is string => typeof item === "string",
			);
	}

	private async loadKeywords(generation: number): Promise<void> {
		const result = await this.requireClient().call(
			"dalgona/keywords/list",
			{},
			parseKeywordsResponse,
		);
		if (generation !== this.connectionGeneration) return;
		this.keywords = result;
	}

	async matchKeywords(text: string): Promise<readonly KeywordMatch[]> {
		const params: JsonValue =
			this.activeThreadId === null
				? { text, kind: "prompt" }
				: { threadId: this.activeThreadId, text, kind: "prompt" };
		return this.requireClient().call(
			"dalgona/keywords/match",
			params,
			parseKeywordMatches,
		);
	}

	get fileSearchRoot(): string | null {
		return this.activeThreadId === null ? null : this.openCwd;
	}

	async searchFiles(query: string): Promise<readonly FileMatch[]> {
		const root = this.fileSearchRoot;
		if (!root) return [];
		return this.requireClient().call(
			"fuzzyFileSearch",
			{ query, roots: [root], cancellationToken: "composer" },
			parseFuzzyFileSearchResponse,
		);
	}

	private upsertThread(thread: ThreadDetail): void {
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

	private async loadAdvisor(threadId: string): Promise<void> {
		try {
			const advisors = await this.requireClient().call(
				"dalgona/advisor/status",
				{ threadId },
				parseAdvisorStatusResponse,
			);
			if (threadId === this.activeThreadId)
				this.advisor = { kind: "loaded", advisors };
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
			const result = await this.requireClient().call(
				"thread/resume",
				{ threadId },
				parseThreadStartResponse,
			);
			if (selection !== this.selectionGeneration) return;
			this.upsertThread(result.thread);
			if (threadId !== this.activeThreadId) {
				this.queuedFollowups = [];
				this.patchChanges = keepPendingPatchChanges(
					this.patchChanges,
					this.requests,
				);
			}
			this.activeThreadId = threadId;
			this.openCwd = result.cwd;
			this.transcript = transcriptForThread(result.thread, this.knownChildren);
			this.advisor = { kind: "unknown" };
			this.clearErrors();
			this.status = result.status;
			if (result.usage !== null)
				this.usage = { ...this.usage, [threadId]: result.usage };
			this.selectedModel = result.status.model || this.selectedModel;
			void this.loadAdvisor(threadId);
			if (result.thread.turns.length === 0)
				await this.readThread(threadId, selection);
		} catch (error) {
			if (selection === this.selectionGeneration) {
				this.reportFailure(
					"Unable to open thread",
					error instanceof Error ? error : String(error),
					() => void this.selectThread(threadId),
				);
				if (error instanceof RpcError && error.code === -32602) {
					this.activeThreadId = null;
					this.transcript = emptyTranscript(null);
				}
			}
		} finally {
			if (selection === this.selectionGeneration)
				this.loadingTranscript = false;
		}
	}

	private async readThread(threadId: string, selection: number): Promise<void> {
		const thread = await this.requireClient().call(
			"thread/read",
			{ threadId, includeTurns: true },
			parseThreadReadResponse,
		);
		this.completedThreadIds = recordThreadTurn(
			this.completedThreadIds,
			thread.summary.id,
			lastTurnStatus(thread),
		);
		if (selection === this.selectionGeneration)
			this.transcript = transcriptForThread(thread, this.knownChildren);
	}

	async createThread(): Promise<void> {
		const selection = ++this.selectionGeneration;
		this.startingThread = true;
		try {
			const result = await this.requireClient().call(
				"thread/start",
				{ model: this.selectedModel || null },
				parseThreadStartResponse,
			);
			if (selection !== this.selectionGeneration) return;
			this.loadingTranscript = false;
			this.upsertThread(result.thread);
			this.activeThreadId = result.thread.summary.id;
			this.openCwd = result.cwd;
			this.transcript = transcriptForThread(result.thread);
			this.status = result.status;
			if (result.usage !== null)
				this.usage = {
					...this.usage,
					[result.thread.summary.id]: result.usage,
				};
			this.selectedModel = result.status.model || this.selectedModel;
			this.queuedFollowups = [];
			this.clearErrors();
			void this.loadAdvisor(result.thread.summary.id);
		} catch (error) {
			this.reportFailure(
				"Unable to start thread",
				error instanceof Error ? error : String(error),
				() => void this.createThread(),
			);
		} finally {
			this.startingThread = false;
		}
	}

	async sendMessage(
		text: string,
		attachments: Attachments = NO_ATTACHMENTS,
	): Promise<boolean> {
		const threadId = this.activeThreadId;
		if (threadId === null) return false;
		try {
			const result = await this.requireClient().call(
				"turn/start",
				{
					threadId,
					input: messageInput(text, attachments),
					model: this.selectedModel || null,
				},
				parseTurnStartResponse,
			);
			const started = applyOpenThreadNotification(
				{
					transcript: this.transcript,
					knownChildren: this.knownChildren,
					activeThreadId: this.activeThreadId,
				},
				{
					type: "turnStarted",
					threadId,
					turn: result.turn,
				},
			);
			this.transcript = started.transcript;
			this.recordPreview(threadId, text);
			this.sentTexts = [...this.sentTexts, text];
			return true;
		} catch (error) {
			this.reportFailure(
				"Unable to send message",
				error instanceof Error ? error : String(error),
				() => void this.sendMessage(text, attachments),
			);
			return false;
		}
	}

	private recordPreview(threadId: string, text: string): void {
		this.threads = this.threads.map((thread) =>
			thread.id === threadId && thread.preview === ""
				? { ...thread, preview: text }
				: thread,
		);
	}

	runShell(command: string): Promise<ShellRun | null> | null {
		const threadId = this.activeThreadId;
		const cwd = this.threads.find((thread) => thread.id === threadId)?.cwd;
		if (threadId === null || !cwd) {
			this.notify("info", "Open a thread before running a shell command");
			return null;
		}
		return this.execShell(threadId, cwd, command);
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
			const result = await this.requireClient().call(
				"command/exec",
				{
					command: shellArgv(command, this.platformFamily),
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
				output: error instanceof Error ? error.message : String(error),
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

	async steerMessage(text: string): Promise<void> {
		const threadId = this.activeThreadId;
		const turnId = this.transcript.turnId;
		if (threadId === null || turnId === null) return;
		try {
			await this.requireClient().call(
				"turn/steer",
				turnSteerParams(threadId, turnId, text),
				parseTurnSteerResponse,
			);
			this.sentTexts = [...this.sentTexts, text];
		} catch (error) {
			this.reportFailure(
				"Unable to steer turn",
				error instanceof Error ? error : String(error),
				() => void this.steerMessage(text),
			);
		}
	}

	queueFollowup(text: string): void {
		if (!this.running) {
			void this.sendMessage(text);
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
		if (this.activeThreadId === null || this.transcript.turnId === null) return;
		try {
			await this.requireClient().call(
				"turn/interrupt",
				{ threadId: this.activeThreadId, turnId: this.transcript.turnId },
				parseVoidResponse,
			);
		} catch (error) {
			this.reportFailure(
				"Unable to interrupt turn",
				error instanceof Error ? error : String(error),
				() => void this.interruptTurn(),
			);
		}
	}

	async saveModel(model: string, effort: string | null): Promise<boolean> {
		const opened = this.panelGeneration;
		const generation = this.connectionGeneration;
		const edits: { keyPath: string; value: string; mergeStrategy: string }[] = [
			{ keyPath: "model", value: model, mergeStrategy: "replace" },
		];
		if (effort !== null) {
			edits.push({
				keyPath: "model_reasoning_effort",
				value: effort,
				mergeStrategy: "replace",
			});
		}
		try {
			await this.requireClient().call(
				"config/batchWrite",
				{ edits },
				parseVoidResponse,
			);
		} catch (error) {
			this.reportFailure(
				"Unable to save model selection",
				error instanceof Error ? error : String(error),
				() => void this.saveModel(model, effort),
			);
			return false;
		}
		this.selectedModel = model;
		try {
			await this.loadConfig(generation);
		} catch (error) {
			this.reportFailure(
				"Unable to load configuration",
				error instanceof Error ? error : String(error),
				() => void this.loadConfig(generation),
			);
		}
		this.closePanelIf(opened);
		return true;
	}

	async saveSettings(edits: readonly SettingEdit[]): Promise<boolean> {
		const opened = this.panelGeneration;
		const generation = this.connectionGeneration;
		try {
			await this.requireClient().call(
				"config/batchWrite",
				{
					edits: edits.map((edit) => ({
						keyPath: edit.keyPath,
						value: edit.value,
						mergeStrategy: "replace",
					})),
				},
				parseVoidResponse,
			);
		} catch (error) {
			this.reportFailure(
				"Unable to save settings",
				error instanceof Error ? error : String(error),
				() => void this.saveSettings(edits),
			);
			return false;
		}
		const theme = edits.find((edit) => edit.keyPath === "theme");
		if (typeof theme?.value === "string")
			this.applyThemeSetting(parseThemeSetting(theme.value));
		try {
			await this.loadSettings(generation);
		} catch (error) {
			this.reportFailure(
				"Unable to load settings",
				error instanceof Error ? error : String(error),
				() => void this.loadSettings(generation),
			);
		}
		if (edits.some((edit) => edit.keyPath === "approval"))
			this.notify(
				"info",
				"saved; open threads keep their approval and sandbox",
			);
		this.closePanelIf(opened);
		return true;
	}

	async loadLoginProviders(): Promise<void> {
		const generation = this.connectionGeneration;
		const providers = await this.requireClient().call(
			"dalgona/account/providers/list",
			{},
			parseLoginProvidersResponse,
		);
		if (generation !== this.connectionGeneration) return;
		this.loginProviders = providers;
	}

	async startLogin(
		provider: string,
		method: LoginMethod,
		apiKey: string = "",
	): Promise<void> {
		const flow: LoginFlow = {
			provider,
			method,
			loginId: null,
			authUrl: null,
			verificationUrl: null,
			userCode: null,
			error: null,
			pending: true,
		};
		this.login = flow;
		try {
			const start = await this.requireClient().call(
				"account/login/start",
				this.loginStartParams(method, provider, apiKey),
				parseLoginStartResponse,
			);
			if (start.type === "apiKey") {
				if (this.login === flow) this.login = { ...flow, pending: false };
				return;
			}
			if (this.login !== flow) {
				this.sendLoginCancel(start.loginId);
				return;
			}
			this.login = {
				...flow,
				pending: false,
				loginId: start.loginId,
				authUrl: start.type === "chatgpt" ? start.authUrl : null,
				verificationUrl:
					start.type === "chatgptDeviceCode" ? start.verificationUrl : null,
				userCode: start.type === "chatgptDeviceCode" ? start.userCode : null,
			};
		} catch (error) {
			if (this.login !== flow) return;
			const text = error instanceof Error ? error.message : String(error);
			if (method === "apiKey") {
				this.login = { ...flow, pending: false, error: text };
				return;
			}
			this.login = null;
			this.notify("error", `Login failed: ${text}`, [
				{
					label: "Try again",
					run: () => void this.startLogin(provider, method),
				},
			]);
		}
	}

	cancelLogin(): void {
		const loginId = this.login?.loginId ?? null;
		this.login = null;
		if (loginId !== null) this.sendLoginCancel(loginId);
	}

	private sendLoginCancel(loginId: string): void {
		this.client
			?.call("account/login/cancel", { loginId }, parseVoidResponse)
			.catch(() => undefined);
	}

	private loginCompleted(
		notification: Extract<AppNotification, { readonly type: "loginCompleted" }>,
	): void {
		const flow = this.login;
		if (flow === null) return;
		const ours =
			notification.loginId !== null
				? notification.loginId === flow.loginId
				: notification.provider === flow.provider;
		if (!ours) return;
		if (!notification.success) {
			if (flow.method === "apiKey") {
				this.login = {
					...flow,
					pending: false,
					error: notification.error ?? "login failed",
				};
				return;
			}
			this.login = null;
			this.notify(
				"error",
				`Login failed: ${notification.error ?? "unknown error"}`,
				[
					{
						label: "Try again",
						run: () => void this.startLogin(flow.provider, flow.method),
					},
				],
			);
			return;
		}
		this.login = null;
		this.reloadModels();
		this.notify("info", `Signed in to ${flow.provider}`);
		if (this.panel === "login") this.closePanel();
	}

	private reloadModels(): void {
		this.loadModels(this.connectionGeneration).catch((error: unknown) =>
			this.reportFailure(
				"Unable to load models",
				error instanceof Error ? error : String(error),
				() => this.reloadModels(),
			),
		);
	}

	private loginStartParams(
		method: LoginMethod,
		provider: string,
		apiKey: string,
	): JsonValue {
		if (method === "apiKey") return { type: "apiKey", provider, apiKey };
		return { type: method === "browser" ? "chatgpt" : "chatgptDeviceCode" };
	}

	respondApproval(request: ApprovalRequest, decision: ApprovalDecision): void {
		this.requireClient().respond(request.id, { decision });
		this.settleRequest(request);
	}

	answerQuestion(
		request: QuestionRequest,
		selections: readonly QuestionSelection[],
	): void {
		if (this.questionSubmissions.get(request.id)?.correction === null) return;
		this.requireClient().respond(
			request.id,
			questionResponse(request, selections),
		);
		this.questionSubmissions = new Map(this.questionSubmissions).set(
			request.id,
			{ selections, correction: null },
		);
	}

	cancelQuestion(request: QuestionRequest): void {
		if (this.questionSubmissions.get(request.id)?.correction === null) return;
		this.requireClient().respond(request.id, { answers: {} });
		this.questionSubmissions = new Map(this.questionSubmissions).set(
			request.id,
			{ selections: [], correction: null },
		);
	}

	private settleRequest(request: ServerRequest): void {
		this.requests = resolveRequest(this.requests, request.id);
		this.patchChanges = forgetPatchChanges(this.patchChanges, request);
		if (this.questionSubmissions.has(request.id)) {
			const submissions = new Map(this.questionSubmissions);
			submissions.delete(request.id);
			this.questionSubmissions = submissions;
		}
	}

	async requestDesktopNotifications(): Promise<void> {
		if (notificationPermission() === undefined) return;
		await Notification.requestPermission();
		this.desktopNotifications = desktopState(notificationPermission());
	}

	notifyAttention(kind: AttentionKind, threadId: string): void {
		const permission = notificationPermission();
		this.desktopNotifications = desktopState(permission);
		if (permission !== "granted" || visibilityState() !== "hidden") return;
		const thread = this.threads.find((entry) => entry.id === threadId);
		try {
			new Notification(attentionTexts[kind], {
				body: thread === undefined ? threadId : threadTitle(thread),
				tag: threadId,
			});
		} catch {
			this.desktopNotifications = "unsupported";
		}
	}
	private handleNotification(notification: AppNotification): void {
		const previous = this.transcript;
		const update = applyOpenThreadNotification(
			{
				transcript: this.transcript,
				knownChildren: this.knownChildren,
				activeThreadId: this.activeThreadId,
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
			this.completedThreadIds = recordThreadTurn(
				this.completedThreadIds,
				notification.threadId,
				notification.turn.status,
			);
		}
		if (notification.type === "turnCompleted") {
			const { [notification.threadId]: wait, ...others } = this.retryWaits;
			if (wait?.turnId === notification.turn.id) this.retryWaits = others;
			const attention = attentionOf(notification.turn.status);
			if (attention !== null) {
				this.notifyAttention(attention, notification.threadId);
			}
		}
		if (isEffectKind(notification.type)) {
			const effect = this.effects[notification.type] as (
				value: AppNotification,
			) => void;
			effect(notification);
		}
		if (update.sendFollowup && this.activeThreadId !== null) {
			void this.sendNextFollowup(this.activeThreadId);
		}
	}

	private sendNextFollowup(threadId: string): void {
		const next = this.queuedFollowups[0];
		if (next === undefined || this.activeThreadId !== threadId) return;
		this.queuedFollowups = dropSentFollowup(this.queuedFollowups);
		void this.sendMessage(next);
	}
}
