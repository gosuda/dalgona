import { untrack } from "svelte";
import { SvelteMap } from "svelte/reactivity";
import {
	type Attachments,
	messageInput,
	NO_ATTACHMENTS,
	type ShellRun,
} from "./attachments";
import {
	type PanelKind,
	panelsRefusedWhileRunning,
	slashCommands,
} from "./commands";
import type { DeciderCheck, DeciderList } from "./decider";
import { threadTitle } from "./labels";
import {
	type AttentionKind,
	attentionOf,
	type DesktopNotifications,
	desktopState,
	notificationPermission,
} from "./notifications";
import { RpcError } from "./protocol";
import {
	isQuestionRequest,
	questionRemainingMs,
	questionResponse,
	resolutionNotice,
} from "./question";
import { matchesField, validSelection } from "./questionAnswer";
import { QuestionDraft } from "./questionDraft.svelte";
import {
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
	selectActiveRequest,
	trackRequest,
	transcriptForThread,
} from "./reducer";
import {
	ConnectionDriver,
	errorMessage,
	errorSentence,
	type RpcPort,
	type SessionLocation,
} from "./session/connection.svelte";
import {
	type EffortPicks,
	noEffortPicks,
	pickForTurn,
	withSeed,
	withTurnPick,
} from "./session/effort";
import {
	fetchAdvisor,
	fetchThreadPage,
	recoverOlderThreadPage,
	searchFilesRpc,
	searchThreadsRpc,
	upsertThreadDetail,
	withThreadName,
	withThreadPreview,
	withThreadStatus,
} from "./session/threads";
import {
	collectHistoryTexts,
	deliverAttentionNotification,
	type Effects,
	isEffectKind,
	newOperationId,
	nextRetryWaits,
	pushNoticeList,
	runShellCommand,
} from "./session/turns";
import {
	applyAuthStatus,
	applySettingsValues,
	applyThemeToPage,
	authLogoutParams,
	authStartParams,
	authSubmitParams,
	initialLoginFlow,
	liveAuthState,
	modelBatchEdits,
	pickSelectedModel,
	resolveAuthTarget,
	resolveLoginCompletion,
	settingsBatchEdits,
} from "./session/workspace";
import { type SettingEdit, sandboxPolicyForMode } from "./settings";
import { parseThemeSetting, type ThemeSetting } from "./theme/theme";
import { type ChangedFileEntry, collectChangedFiles } from "./transcript";
import type {
	AdvisorSummary,
	AppNotification,
	ApprovalDecision,
	ApprovalRequest,
	AuthFlowKind,
	BtwAskResult,
	BugBundleResult,
	ConnectionState,
	EffortPick,
	FileChange,
	FileMatch,
	FlowQueryResult,
	HandoffResult,
	JsonValue,
	KeywordDefinition,
	KeywordMatch,
	LoginFlow,
	LoginProvider,
	LSPQueryResult,
	MailStatus,
	McpConfigInventory,
	McpConfigWriteResult,
	McpStatusListResult,
	ModelOption,
	Notice,
	NoticeAction,
	NoticeTone,
	OutputPage,
	PresetListResult,
	PresetScope,
	QuestionFact,
	QuestionRequest,
	QuestionSelection,
	QuestionSubmission,
	RequestId,
	RetryWait,
	ReviewTarget,
	RpcHandlers,
	SandboxCapabilities,
	SandboxMode,
	ServerRequest,
	StatusInfo,
	SymbolMatch,
	ThreadDetail,
	ThreadExportResult,
	ThreadListResult,
	ThreadSummary,
	ThreadTurnOutcomes,
	TokenUsage,
	TopologyReadResult,
	TranscriptState,
	TreeTurn,
	UndoFilesResult,
	UsageReadResult,
	WaitingElsewhere,
} from "./types";
import type { SettingValue, ThreadSearchHit } from "./validation";
import {
	parseAuthCancelResponse,
	parseAuthLogoutResponse,
	parseAuthStatusResponse,
	parseBtwAskResponse,
	parseBugBundleResponse,
	parseCapabilitiesReadResponse,
	parseConfigReadResponse,
	parseDeciderCheckResponse,
	parseDeciderListResponse,
	parseDeciderSetResponse,
	parseEffectiveSandboxMode,
	parseFlowQueryResponse,
	parseHandoffResponse,
	parseKeywordMatches,
	parseKeywordsResponse,
	parseLoginProvidersResponse,
	parseLspQueryResponse,
	parseMailStatusResponse,
	parseMcpConfigReadResponse,
	parseMcpConfigWriteResponse,
	parseMcpStatusListResponse,
	parseModelListResponse,
	parseOutputReadResponse,
	parsePresetListResponse,
	parseRecipeRunResponse,
	parseRoleSetResponse,
	parseSettingsReadResponse,
	parseSymbolSearchResponse,
	parseThreadExportResponse,
	parseThreadReadResponse,
	parseThreadStartResponse,
	parseThreadTreeResponse,
	parseTopologyReadResponse,
	parseTurnStartResponse,
	parseTurnSteerResponse,
	parseUndoFilesResponse,
	parseUsageReadResponse,
	parseVoidResponse,
} from "./validation";
import type { Verbosity } from "./verbosity";

export type { RpcPort };

function roleEdits(model: string, effort: string): Record<string, JsonValue> {
	return {
		...(model === "" ? {} : { model }),
		...(effort === "" ? {} : { effort }),
	};
}

const noQuestions: ReadonlyMap<string, QuestionFact> = new Map();

export class Session {
	private readonly conn: ConnectionDriver;
	private readonly applyThemeSetting: (setting: ThemeSetting) => void;
	private readonly effects: Effects;
	private shellCount = 0;
	private threadPageNoticeId = 0;
	private selectionGeneration = 0;
	private settingsReadSeq = 0;
	private submittedTurnSeq = 0;
	private acceptedTurnSeq = 0;
	private panelGeneration = 0;
	private noticeSeq = 0;
	private insertSeq = 0;
	private openCwd: string | null = $state(null);

	private _transcript: TranscriptState = $state.raw(emptyTranscript(null));
	private threadSandboxOverrides: Readonly<Record<string, SandboxMode>> =
		$state.raw({});
	private draftSandboxMode: SandboxMode | null = $state(null);
	private transcriptStructureRevision: number = $state(0);
	private cachedHistoryRev = -1;
	private cachedHistorySent: readonly string[] | null = null;
	private cachedHistory: readonly string[] = [];
	private cachedFilesRev = -1;
	private cachedFiles: readonly ChangedFileEntry[] = [];
	connection: ConnectionState = $state("idle");
	threads: readonly ThreadSummary[] = $state.raw([]);
	activeThreadId: string | null = $state(null);
	transcriptRevision: number = $state(0);
	models: readonly ModelOption[] = $state.raw([]);
	selectedModel: string = $state("");
	private configStatus: StatusInfo = $state.raw({
		model: "Default",
		approval: "auto",
		sandbox: "off",
		effort: null,
	});
	private threadStatus: StatusInfo | null = $state.raw(null);
	sandboxCapabilities: SandboxCapabilities | null = $state.raw(null);
	status: StatusInfo = $derived.by(() => {
		const status = this.threadStatus ?? this.configStatus;
		return this.sandboxCapabilities?.available === false &&
			(this.threadStatus === null || status.sandboxFallback != null)
			? { ...status, sandbox: "off" }
			: status;
	});
	requestedSandboxMode: SandboxMode | null = $derived(
		this.activeThreadId === null
			? this.draftSandboxMode
			: (this.threadSandboxOverrides[this.activeThreadId] ?? null),
	);
	usage: Readonly<Record<string, TokenUsage>> = $state.raw({});
	topologies: Readonly<Record<string, TopologyReadResult>> = $state.raw({});
	statusHide: readonly string[] = $state.raw([]);
	userAgent: string | null = $state(null);
	keywords: readonly KeywordDefinition[] = $state.raw([]);
	advisor: AdvisorSummary = $state({ kind: "unknown" });
	requests: readonly ServerRequest[] = $state.raw([]);
	shownRequestId: RequestId | null = $state(null);
	private readonly observedQuestions = new SvelteMap<
		string,
		SvelteMap<string, QuestionFact>
	>();
	questionFacts: ReadonlyMap<string, QuestionFact> = $derived(
		this.activeThreadId === null
			? noQuestions
			: (this.observedQuestions.get(this.activeThreadId) ?? noQuestions),
	);
	readonly questionDrafts: SvelteMap<RequestId, QuestionDraft> =
		new SvelteMap();
	questionSubmissions: ReadonlyMap<RequestId, QuestionSubmission> = $state.raw(
		new Map(),
	);
	patchChanges: PatchChanges = $state.raw({});
	knownChildren: KnownChildThreads = $state.raw({});
	queuedFollowups: readonly string[] = $state.raw([]);
	sentTexts: readonly string[] = $state.raw([]);
	loadingThreads: boolean = $state(false);
	nextThreadCursor: string | null = $state(null);
	loadingTranscript: boolean = $state(false);
	startingThread: boolean = $state(false);
	notices: readonly Notice[] = $state.raw([]);
	private refusalId: number | null = null;
	private pendingResume: string | null = null;
	private resuming: { threadId: string; picks: EffortPicks } | null = null;
	private settingsNoticeId: number = $state(0);
	settingsConflict: boolean = $state(false);
	settingsFailure: Notice | undefined = $derived(
		this.notices.find((notice) => notice.id === this.settingsNoticeId),
	);
	statusSeq: Readonly<Record<string, number>> = $state.raw({});
	retryWaits: Readonly<Record<string, RetryWait>> = $state.raw({});
	running: boolean = $derived(this.transcript.turnStatus === "inProgress");
	private effortPicks: EffortPicks = $state.raw(noEffortPicks);
	effortPick: EffortPick | null = $derived(
		this.activeThreadId === null
			? null
			: pickForTurn(
					this.effortPicks,
					this.activeThreadId,
					this.transcript.turnId,
					this.running,
				),
	);
	reviewNote: string | null = $state(null);
	threadTurnOutcomes: ThreadTurnOutcomes = $state.raw(new Map());
	verbosity: Verbosity = $state("medium");
	notificationsEnabled: boolean = $state(false);
	settingsVersion: string = $state("");
	settingValues: readonly SettingValue[] = $state.raw([]);
	panel: PanelKind | null = $state(null);
	openedPanels: Partial<Record<PanelKind, true>> = $state({});
	loginProviders: readonly LoginProvider[] = $state.raw([]);
	loginFocus: string | null = $state(null);
	private deciderLogin: string | null = null;
	login: LoginFlow | null = $state.raw(null);
	panelTurnId: string | null = $state(null);
	flowTarget: { readonly symbol?: string; readonly path?: string } | null =
		$state(null);
	composerInsertion: { readonly id: number; readonly text: string } | null =
		$state(null);
	desktopNotifications: DesktopNotifications = $state(
		desktopState(notificationPermission()),
	);

	topology: TopologyReadResult | null = $derived(
		this.activeThreadId === null
			? null
			: (this.topologies[this.activeThreadId] ?? null),
	);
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
			this.shownRequestId,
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
		const rev = this.transcriptStructureRevision;
		const sent = this.sentTexts;
		if (rev === this.cachedHistoryRev && sent === this.cachedHistorySent) {
			return this.cachedHistory;
		}
		this.cachedHistoryRev = rev;
		this.cachedHistorySent = sent;
		this.cachedHistory = collectHistoryTexts(
			untrack(() => this._transcript),
			sent,
		);
		return this.cachedHistory;
	});
	changedFiles: readonly ChangedFileEntry[] = $derived.by(() => {
		const rev = this.transcriptStructureRevision;
		if (rev === this.cachedFilesRev) {
			return this.cachedFiles;
		}
		this.cachedFilesRev = rev;
		this.cachedFiles = collectChangedFiles(
			untrack(() => this._transcript.items),
		);
		return this.cachedFiles;
	});

	get transcript(): TranscriptState {
		return this._transcript;
	}

	set transcript(next: TranscriptState) {
		this.assignTranscript(next, true);
	}

	private assignTranscript(next: TranscriptState, structural: boolean): void {
		const previous = this._transcript;
		this._transcript = next;
		if (
			structural &&
			(next.threadId !== previous.threadId || next.items !== previous.items)
		) {
			this.transcriptStructureRevision += 1;
		}
	}

	constructor(
		dial: (url: string, handlers: RpcHandlers) => RpcPort,
		applyThemeSetting: (setting: ThemeSetting) => void = applyThemeToPage,
	) {
		this.applyThemeSetting = applyThemeSetting;
		this.conn = new ConnectionDriver(dial, {
			getState: () => this.connection,
			setState: (state) => {
				this.connection = state;
				if (state === "disconnected") this.releaseQuestionDrafts();
			},
			setUserAgent: (userAgent) => {
				this.userAgent = userAgent;
			},
			notify: (tone, text, actions) => this.pushNotice(tone, text, actions),
			dismiss: (id) => this.dismiss(id),
			clearErrors: () => this.clearErrors(),
			resetOnConnect: () => {
				this.pendingResume = null;
				this.clearSettingsFailure();
				this.nextThreadCursor = null;
				this.clearConnectionRequests();
				this.sandboxCapabilities = null;
				this.notificationsEnabled = false;
			},
			bumpSelection: () => this.beginSelection("idle"),
			onInitialized: (generation) => this.loadInitialData(generation),
			onNotification: (notification) => this.handleNotification(notification),
			onRequest: (request) => {
				if (this.questionDrafts.has(request.id)) return;
				if (isQuestionRequest(request) && request.expiresAt !== undefined) {
					if (this.requests.some((open) => open.id === request.id)) return;
					this.questionDrafts.set(request.id, new QuestionDraft(request));
				}
				this.requests = trackRequest(this.requests, request);
				if (isQuestionRequest(request)) this.recordQuestion(request, null);
				this.syncShownRequest();
				this.notifyAttention("waiting", request.threadId);
			},
		});
		this.effects = {
			threadStarted: (notification) => {
				this.upsertThread(notification.thread);
			},
			threadStatus: (notification) => {
				const updated = withThreadStatus(
					this.threads,
					this.statusSeq,
					notification.threadId,
					notification.seq,
					notification.status,
					notification.activeFlags,
				);
				if (updated === null) return;
				this.statusSeq = updated.statusSeq;
				this.threads = updated.threads;
			},
			turnEffort: (notification) => {
				if (this.resuming?.threadId === notification.threadId) {
					this.resuming.picks = withTurnPick(
						this.resuming.picks,
						notification.threadId,
						notification.turnId,
						notification.pick,
					);
				}
				if (
					notification.threadId !== this.activeThreadId ||
					notification.turnId !== this.transcript.turnId ||
					!this.running
				)
					return;
				this.effortPicks = withTurnPick(
					noEffortPicks,
					notification.threadId,
					notification.turnId,
					notification.pick,
				);
			},
			retryWait: (notification) => {
				this.retryWaits = nextRetryWaits(
					this.retryWaits,
					notification.threadId,
					notification.turnId,
					notification.remainingMs,
				);
			},
			tokenUsage: (notification) => {
				this.usage = {
					...this.usage,
					[notification.threadId]: notification.usage,
				};
			},
			threadName: (notification) => {
				this.threads = withThreadName(
					this.threads,
					notification.threadId,
					notification.name,
				);
			},
			advisorNote: (notification) => {
				if (notification.threadId === this.activeThreadId) {
					void this.loadAdvisor(notification.threadId);
				}
			},
			requestResolved: (notification) => {
				const request = this.requests.find(
					(entry) =>
						entry.id === notification.requestId &&
						entry.threadId === notification.threadId,
				);
				if (request === undefined) return;
				if (isQuestionRequest(request))
					this.recordQuestion(request, notification.resolution);
				const submitted = this.questionDrafts.has(request.id)
					? null
					: this.questionSubmissions.has(request.id);
				this.settleRequest(request);
				const text = resolutionNotice(notification.resolution, submitted);
				if (text !== null) this.notify("info", text);
			},
			threadWarning: ({ threadId, message }) => {
				if (threadId === this.activeThreadId) this.notify("warning", message);
			},
			requestWarning: (notification) => {
				const submission = this.questionSubmissions.get(notification.requestId);
				const request = this.requests.find(
					(open) => open.id === notification.requestId,
				);
				if (
					submission?.correction !== null ||
					request?.threadId !== notification.threadId
				) {
					return;
				}
				if (!isQuestionRequest(request)) return;
				if (
					request.expiresAt !== undefined &&
					!matchesField(request, notification.field)
				)
					return;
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
				this.handleLoginCompleted(notification);
			},
			topologyUpdated: (notification) => {
				this.topologies = {
					...this.topologies,
					[notification.threadId]: notification.topology,
				};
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

	get modelAcceptsImages(): boolean {
		const model = this.models.find((entry) => entry.id === this.selectedModel);
		return model === undefined || model.inputModalities.includes("image");
	}

	get openedPanel(): number {
		return this.panelGeneration;
	}

	get fileSearchRoot(): string | null {
		return this.activeThreadId === null ? null : this.openCwd;
	}

	start(location: SessionLocation): void {
		this.conn.start(location);
	}

	stop(): void {
		this.conn.stop();
		this.releaseQuestionDrafts();
	}

	exit(): void {
		this.conn.exit();
		this.clearConnectionRequests();
	}

	private releaseQuestionDrafts(): void {
		for (const request of this.requests) {
			if (this.questionDrafts.has(request.id)) this.settleRequest(request);
		}
	}

	private clearConnectionRequests(): void {
		this.loadingThreads = false;
		this.requests = [];
		this.shownRequestId = null;
		this.questionSubmissions = new Map();
		this.questionDrafts.clear();
		this.observedQuestions.clear();
	}

	connect(): Promise<void> {
		return this.conn.connect();
	}

	notify(
		tone: NoticeTone,
		text: string,
		actions: readonly NoticeAction[] = [],
	): void {
		this.pushNotice(tone, text, actions);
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
		this.deciderLogin = null;
		this.clearSettingsFailure();
		this.panelGeneration += 1;
		this.panel = kind;
		if (this.openedPanels[kind] !== true) {
			this.openedPanels[kind] = true;
		}
		this.panelTurnId = turnId;
		if (kind === "login") {
			this.loadLoginProviders().catch((error: unknown) =>
				this.reportFailure("Unable to load login providers", error, () =>
					this.openPanel("login"),
				),
			);
		}
	}

	closePanel(): void {
		if (this.panel === "login") this.cancelLogin();
		this.clearSettingsFailure();
		this.panelGeneration += 1;
		this.panel = null;
		this.panelTurnId = null;
		this.flowTarget = null;
	}

	openFlow(symbol?: string, path?: string): void {
		this.flowTarget = {
			...(symbol ? { symbol } : {}),
			...(path ? { path } : {}),
		};
		this.openPanel("flow");
	}

	insertIntoComposer(text: string): void {
		if (text === "") return;
		this.composerInsertion = { id: ++this.insertSeq, text };
	}

	closePanelIf(generation: number): void {
		if (generation === this.panelGeneration) this.closePanel();
	}

	listThreads(cursor: string | null = null): Promise<ThreadListResult> {
		return fetchThreadPage(this.conn.requireClient(), cursor);
	}

	listOlderThreads(
		cursor: string,
		listed: readonly ThreadSummary[],
	): Promise<ThreadListResult> {
		const generation = this.conn.generation;
		return recoverOlderThreadPage(
			(next) => this.listThreads(next),
			() => generation === this.conn.generation,
			cursor,
			listed,
		);
	}

	async loadMoreThreads(): Promise<void> {
		const cursor = this.nextThreadCursor;
		if (
			cursor === null ||
			this.loadingThreads ||
			this.connection !== "connected"
		) {
			return;
		}
		const generation = this.conn.generation;
		if (this.threadPageNoticeId !== 0) {
			this.dismiss(this.threadPageNoticeId);
			this.threadPageNoticeId = 0;
		}
		try {
			await this.loadThreads(generation, cursor);
		} catch (error) {
			if (generation === this.conn.generation) {
				this.threadPageNoticeId = this.reportFailure(
					"Unable to load more threads",
					error,
					() => {
						if (
							generation === this.conn.generation &&
							cursor === this.nextThreadCursor
						) {
							void this.loadMoreThreads();
						}
					},
				);
			}
		}
	}

	searchThreads(
		query: string,
		signal: AbortSignal,
	): Promise<readonly ThreadSearchHit[]> {
		const generation = this.conn.generation;
		return searchThreadsRpc(
			this.conn.requireClient(),
			() => generation === this.conn.generation,
			query,
			signal,
		);
	}

	searchFiles(query: string): Promise<readonly FileMatch[]> {
		return searchFilesRpc(
			this.conn.requireClient(),
			this.fileSearchRoot,
			query,
		);
	}

	async threadTurns(): Promise<readonly TreeTurn[]> {
		const threadId = this.requireThread();
		return this.conn
			.requireClient()
			.call("dalgona/thread/tree", { threadId }, parseThreadTreeResponse);
	}

	async compactThread(): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("thread/compact/start", { threadId }, parseVoidResponse);
	}

	async clearContext(): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("thread/clear", { threadId }, parseVoidResponse);
		if (threadId === this.activeThreadId) {
			this.pushNotice("info", "Context cleared; thread history kept");
		}
	}

	async forkThread(lastTurnId: string): Promise<void> {
		const threadId = this.requireThread();
		const result = await this.conn
			.requireClient()
			.call("thread/fork", { threadId, lastTurnId }, parseThreadStartResponse);
		this.upsertThread(result.thread);
		await this.selectThread(result.thread.summary.id);
	}

	async setLeaf(turnId: string): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("dalgona/thread/leaf/set", { threadId, turnId }, parseVoidResponse);
		await this.selectThread(threadId);
	}

	async rewindTo(beforeTurnId: string): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("thread/revert", { threadId, beforeTurnId }, parseVoidResponse);
		await this.selectThread(threadId);
	}

	async refreshAdvisor(): Promise<void> {
		if (this.activeThreadId !== null) {
			await this.loadAdvisor(this.activeThreadId);
		}
	}

	async setAdvisor(enabled: boolean): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("dalgona/advisor/set", { threadId, enabled }, parseVoidResponse);
		await this.loadAdvisor(threadId);
	}

	async resetAdvisor(): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("dalgona/advisor/reset", { threadId }, parseVoidResponse);
		await this.loadAdvisor(threadId);
	}

	async readMail(): Promise<MailStatus> {
		const threadId = this.requireThread();
		return await this.conn
			.requireClient()
			.call("dalgona/mail/status", { threadId }, parseMailStatusResponse);
	}

	async setRunOnMail(runOnMail: boolean): Promise<MailStatus> {
		const threadId = this.requireThread();
		return await this.conn
			.requireClient()
			.call(
				"dalgona/mail/set",
				{ threadId, runOnMail },
				parseMailStatusResponse,
			);
	}

	async startReview(target: ReviewTarget): Promise<void> {
		const threadId = this.requireThread();
		await this.conn
			.requireClient()
			.call("review/start", { threadId, target }, parseVoidResponse);
	}

	async readItemOutput(itemId: string, offset: number): Promise<OutputPage> {
		const threadId = this.activeThreadId;
		if (threadId === null) throw new Error("No thread is open.");
		return this.conn
			.requireClient()
			.call(
				"dalgona/item/output/read",
				{ threadId, itemId, offset },
				parseOutputReadResponse,
			);
	}

	async matchKeywords(text: string): Promise<readonly KeywordMatch[]> {
		const params: JsonValue =
			this.activeThreadId === null
				? { text, kind: "prompt" }
				: { threadId: this.activeThreadId, text, kind: "prompt" };
		return this.conn
			.requireClient()
			.call("dalgona/keywords/match", params, parseKeywordMatches);
	}

	async listPresets(scope?: PresetScope): Promise<PresetListResult> {
		const targetScope =
			scope ?? (this.activeThreadId === null ? "global" : "thread");
		const params: JsonValue =
			targetScope === "global" || this.activeThreadId === null
				? {}
				: { threadId: this.activeThreadId };
		return this.conn
			.requireClient()
			.call("dalgona/preset/list", params, parsePresetListResponse);
	}

	async setPreset(
		name: string,
		scope: PresetScope = this.activeThreadId === null ? "global" : "thread",
		reset: boolean = false,
	): Promise<boolean> {
		const generation = this.conn.generation;
		const threadId = scope === "thread" ? this.requireThread() : undefined;
		const params: JsonValue = reset
			? {
					...(threadId === undefined ? {} : { threadId }),
					scope,
					reset: true,
				}
			: {
					...(threadId === undefined ? {} : { threadId }),
					name,
					scope,
				};
		await this.conn
			.requireClient()
			.call("dalgona/preset/set", params, parseVoidResponse);
		await this.loadConfig(generation).catch(() => undefined);
		await this.loadModels(generation).catch(() => undefined);
		if (scope === "global") await this.loadSettings(generation);
		return true;
	}

	async setRole(
		role: string,
		model: string,
		effort: string,
		scope: PresetScope,
		reset: boolean = false,
	): Promise<void> {
		const generation = this.conn.generation;
		const threadId = scope === "thread" ? this.requireThread() : undefined;
		const params: JsonValue = {
			scope,
			role,
			...(threadId === undefined ? {} : { threadId }),
			...(reset ? { reset: true } : roleEdits(model.trim(), effort.trim())),
		};
		const result = await this.conn
			.requireClient()
			.call("dalgona/role/set", params, parseRoleSetResponse);
		if (generation !== this.conn.generation) return;
		if (scope === "global") {
			await this.loadConfig(generation).catch(() => undefined);
		} else if (
			role === "default" &&
			threadId === this.activeThreadId &&
			this.threadStatus !== null
		) {
			const fallback = result.inherited ? this.configStatus : this.threadStatus;
			this.threadStatus = {
				...this.threadStatus,
				model: result.model ?? fallback.model,
				effort: result.effort ?? fallback.effort,
			};
			this.selectedModel = this.threadStatus.model;
		}
		await this.loadModels(generation).catch(() => undefined);
		if (scope === "global") await this.loadSettings(generation);
	}

	listDeciders(): Promise<DeciderList> {
		return this.conn
			.requireClient()
			.call("dalgona/decider/list", {}, parseDeciderListResponse);
	}

	setDecider(spec: string): Promise<DeciderList> {
		return this.conn
			.requireClient()
			.call("dalgona/decider/set", { spec }, parseDeciderSetResponse);
	}

	checkDecider(spec: string): Promise<DeciderCheck> {
		return this.conn
			.requireClient()
			.call("dalgona/decider/check", { spec }, parseDeciderCheckResponse);
	}

	openLoginFor(provider: string): void {
		this.openPanel("login");
		if (this.panel === "login") {
			this.loginFocus = provider;
			this.deciderLogin = provider;
		}
	}

	async readUsage(refresh: boolean = false): Promise<UsageReadResult> {
		const params: JsonValue = {
			...(this.activeThreadId === null
				? {}
				: { threadId: this.activeThreadId }),
			...(refresh ? { refresh: true } : {}),
		};
		return this.conn
			.requireClient()
			.call("dalgona/usage/read", params, parseUsageReadResponse);
	}

	async queryFlow(symbol?: string, path?: string): Promise<FlowQueryResult> {
		const threadId = this.requireThread();
		const params: JsonValue = {
			threadId,
			...(symbol ? { symbol } : {}),
			...(path ? { path } : {}),
		};
		return this.conn
			.requireClient()
			.call("dalgona/flow/query", params, parseFlowQueryResponse);
	}

	async searchSymbols(
		query: string,
		limit: number = 12,
	): Promise<readonly SymbolMatch[]> {
		const params: JsonValue = {
			query,
			limit,
			...(this.fileSearchRoot === null ? {} : { cwd: this.fileSearchRoot }),
		};
		return this.conn
			.requireClient()
			.call("dalgona/symbol/search", params, parseSymbolSearchResponse);
	}

	async askBtw(question: string): Promise<BtwAskResult> {
		const threadId = this.requireThread();
		return this.conn
			.requireClient()
			.call("dalgona/btw/ask", { threadId, question }, parseBtwAskResponse);
	}

	async undoFiles(dryRun: boolean): Promise<UndoFilesResult> {
		const threadId = this.requireThread();
		const params: JsonValue = {
			threadId,
			...(dryRun ? { dryRun: true } : {}),
		};
		const result = await this.conn
			.requireClient()
			.call("dalgona/thread/undoFiles", params, parseUndoFilesResponse);
		if (!dryRun) {
			await this.selectThread(threadId);
		}
		return result;
	}

	async handoffThread(goal: string = ""): Promise<HandoffResult> {
		const threadId = this.requireThread();
		const trimmed = goal.trim();
		const params: JsonValue = {
			threadId,
			...(trimmed !== "" ? { goal: trimmed } : {}),
		};
		const result = await this.conn
			.requireClient()
			.call("dalgona/thread/handoff", params, parseHandoffResponse);
		await this.loadThreads(this.conn.generation).catch(() => undefined);
		await this.selectThread(result.newThreadId);
		return result;
	}

	async readTopology(threadId?: string): Promise<TopologyReadResult> {
		const target = threadId ?? this.requireThread();
		const result = await this.conn
			.requireClient()
			.call(
				"dalgona/topology/read",
				{ threadId: target },
				parseTopologyReadResponse,
			);
		this.topologies = { ...this.topologies, [target]: result };
		return result;
	}

	async runRecipe(target: string, prompt?: string): Promise<void> {
		if (this.running) {
			this.refuseCommandWhileRunning("run");
			return;
		}
		const trimmedTarget = target.trim();
		if (trimmedTarget === "") return;
		const trimmedPrompt = prompt?.trim() ?? "";
		const params: JsonValue = {
			target: trimmedTarget,
			...(this.activeThreadId === null
				? {}
				: { threadId: this.activeThreadId }),
			...(this.openCwd !== null && this.openCwd !== ""
				? { cwd: this.openCwd }
				: {}),
			...(trimmedPrompt === "" ? {} : { prompt: trimmedPrompt }),
			operationId: newOperationId(),
		};
		try {
			const result = await this.conn
				.requireClient()
				.call("dalgona/recipe/run", params, parseRecipeRunResponse);
			this.notify("info", `Started ${result.target} (${result.status})`);
		} catch (error) {
			this.notify(
				"error",
				`Could not run ${trimmedTarget}: ${errorSentence(error)} Check the recipe and try again.`,
			);
		}
	}

	async exportThread(
		format: "markdown" | "json" = "markdown",
	): Promise<ThreadExportResult> {
		const threadId = this.requireThread();
		return this.conn
			.requireClient()
			.call(
				"dalgona/thread/export",
				{ threadId, format },
				parseThreadExportResponse,
			);
	}

	async createBugBundle(options?: {
		readonly submit?: boolean;
		readonly note?: string;
	}): Promise<BugBundleResult> {
		const trimmed = options?.note?.trim() ?? "";
		const params: JsonValue = {
			...(this.activeThreadId === null
				? {}
				: { threadId: this.activeThreadId }),
			...(options?.submit ? { submit: true } : {}),
			...(trimmed !== "" ? { note: trimmed } : {}),
		};
		return this.conn
			.requireClient()
			.call("dalgona/bug/bundle", params, parseBugBundleResponse);
	}

	async queryLsp(
		op: string,
		path: string,
		line?: number,
		col?: number,
	): Promise<LSPQueryResult> {
		const params: JsonValue = {
			op,
			path,
			...(this.fileSearchRoot === null ? {} : { cwd: this.fileSearchRoot }),
			...(line !== undefined && line > 0 ? { line } : {}),
			...(col !== undefined && col > 0 ? { col } : {}),
		};
		return this.conn
			.requireClient()
			.call("dalgona/lsp/query", params, parseLspQueryResponse);
	}

	async listMcpStatus(configVersion?: string): Promise<McpStatusListResult> {
		const params: JsonValue = {
			...(this.activeThreadId === null
				? {}
				: { threadId: this.activeThreadId }),
			...(configVersion ? { configVersion } : {}),
		};
		return this.conn
			.requireClient()
			.call("mcpServerStatus/list", params, parseMcpStatusListResponse);
	}

	async readMcpConfig(): Promise<McpConfigInventory> {
		const params: JsonValue =
			this.activeThreadId === null ? {} : { threadId: this.activeThreadId };
		return this.conn
			.requireClient()
			.call("dalgona/mcp/config/read", params, parseMcpConfigReadResponse);
	}

	async writeMcpConfig(
		expectedVersion: string,
		edits: readonly JsonValue[],
	): Promise<McpConfigWriteResult> {
		return this.conn.requireClient().call(
			"dalgona/mcp/config/write",
			{
				expectedVersion,
				edits,
				operationId: newOperationId(),
			},
			parseMcpConfigWriteResponse,
		);
	}

	async reloadMcpServers(name?: string): Promise<void> {
		const params: JsonValue = {
			...(this.activeThreadId === null
				? {}
				: { threadId: this.activeThreadId }),
			...(name ? { name } : {}),
		};
		await this.conn
			.requireClient()
			.call("dalgona/mcp/reconnect", params, parseVoidResponse);
	}

	setThreadSandboxMode(mode: SandboxMode): void {
		if (this.activeThreadId !== null) {
			this.threadSandboxOverrides = {
				...this.threadSandboxOverrides,
				[this.activeThreadId]: mode,
			};
		} else {
			this.draftSandboxMode = mode;
		}
	}

	async cycleComposerMode(): Promise<void> {
		const model = this.models.find((entry) => entry.id === this.selectedModel);
		if (model !== undefined && model.efforts.length > 0) {
			const currentIndex =
				this.status.effort === null
					? -1
					: model.efforts.indexOf(this.status.effort);
			const nextEffort =
				model.efforts[(currentIndex + 1) % model.efforts.length] ?? null;
			const saved = await this.saveModel(model.id, nextEffort);
			if (saved && nextEffort !== null) {
				this.notify("info", `Effort set to ${nextEffort}`);
			}
			return;
		}
		const cycle = ["auto", "ask", "yolo"] as const;
		const idx = cycle.indexOf(this.status.approval as (typeof cycle)[number]);
		const nextApproval = cycle[(idx + 1) % cycle.length] ?? "auto";
		await this.saveSettings([{ keyPath: "approval", value: nextApproval }]);
	}

	private beginSelection(kind: "idle" | "resume" | "start"): number {
		this.resuming = null;
		this.loadingTranscript = kind === "resume";
		this.startingThread = kind === "start";
		return ++this.selectionGeneration;
	}

	private async resumePendingThread(): Promise<void> {
		const threadId = this.pendingResume;
		if (threadId === null || this.startingThread || this.loadingTranscript)
			return;
		this.pendingResume = null;
		if (threadId === this.activeThreadId)
			await this.selectThread(threadId, "reconnect");
	}

	async selectThread(
		threadId: string,
		source: "user" | "reconnect" = "user",
	): Promise<void> {
		const selection = this.beginSelection("resume");
		const resume = { threadId, picks: noEffortPicks };
		this.resuming = resume;
		try {
			const result = await this.conn
				.requireClient()
				.call("thread/resume", { threadId }, parseThreadStartResponse);
			if (selection !== this.selectionGeneration) return;
			this.pendingResume = null;
			this.upsertThread(result.thread);
			if (threadId !== this.activeThreadId) {
				this.queuedFollowups = [];
				this.patchChanges = keepPendingPatchChanges(
					this.patchChanges,
					this.requests,
				);
			}
			this.clearRefusal();
			this.activeThreadId = threadId;
			this.openCwd = result.cwd;
			this.transcript = transcriptForThread(result.thread, this.knownChildren);
			this.syncShownRequest();
			this.advisor = { kind: "unknown" };
			if (source === "user") this.clearErrors();
			this.threadStatus = result.status;
			if (result.usage !== null) {
				this.usage = { ...this.usage, [threadId]: result.usage };
			}
			this.selectedModel = result.status.model || this.selectedModel;
			void this.loadAdvisor(threadId);
			if (result.thread.turns.length === 0) {
				await this.readThread(threadId, selection);
				if (selection !== this.selectionGeneration) return;
			}
			this.effortPicks = withSeed(resume.picks, threadId, result.turnEffort);
		} catch (error) {
			if (selection === this.selectionGeneration) {
				this.reportFailure(
					"Unable to open thread",
					error,
					() => void this.selectThread(threadId),
				);
				if (error instanceof RpcError && error.code === -32602) {
					this.clearRefusal();
					this.activeThreadId = null;
					this.threadStatus = null;
					this.transcript = emptyTranscript(null);
					this.syncShownRequest();
				}
			}
		} finally {
			if (selection === this.selectionGeneration) {
				this.resuming = null;
				this.loadingTranscript = false;
				await this.resumePendingThread();
			}
		}
	}

	async createThread(): Promise<void> {
		if (this.startingThread) return;
		const selection = this.beginSelection("start");
		try {
			const result = await this.conn
				.requireClient()
				.call(
					"thread/start",
					{ model: this.selectedModel || null },
					parseThreadStartResponse,
				);
			if (selection !== this.selectionGeneration) return;
			this.pendingResume = null;
			this.upsertThread(result.thread);
			const threadId = result.thread.summary.id;
			this.clearRefusal();
			this.activeThreadId = threadId;
			this.openCwd = result.cwd;
			this.effortPicks = noEffortPicks;
			this.transcript = transcriptForThread(result.thread);
			this.syncShownRequest();
			this.threadStatus = result.status;
			if (this.draftSandboxMode !== null) {
				this.setThreadSandboxMode(this.draftSandboxMode);
				this.draftSandboxMode = null;
			}
			if (result.usage !== null) {
				this.usage = {
					...this.usage,
					[result.thread.summary.id]: result.usage,
				};
			}
			this.selectedModel = result.status.model || this.selectedModel;
			this.queuedFollowups = [];
			this.clearErrors();
			void this.loadAdvisor(result.thread.summary.id);
		} catch (error) {
			if (selection === this.selectionGeneration) {
				const detail =
					error instanceof RpcError ? error.detail : errorMessage(error);
				this.reportFailure(
					"Unable to start thread",
					detail === "agent: no model is configured; pick one with /model"
						? "No model is configured. Choose one with /model or select a preset with /preset."
						: detail,
					() => void this.createThread(),
				);
			}
		} finally {
			if (selection === this.selectionGeneration) {
				this.startingThread = false;
				await this.resumePendingThread();
			}
		}
	}

	async sendMessage(
		text: string,
		attachments: Attachments = NO_ATTACHMENTS,
	): Promise<boolean> {
		const threadId = this.activeThreadId;
		if (threadId === null) return false;
		const generation = this.conn.generation;
		const selection = this.selectionGeneration;
		const submission = ++this.submittedTurnSeq;
		const isCurrent = () =>
			threadId === this.activeThreadId &&
			generation === this.conn.generation &&
			selection === this.selectionGeneration &&
			submission >= this.acceptedTurnSeq;
		const sandboxOverride = this.requestedSandboxMode;
		const sandboxPolicy =
			sandboxOverride === null
				? undefined
				: sandboxPolicyForMode(sandboxOverride);
		try {
			const result = await this.conn.requireClient().call(
				"turn/start",
				{
					threadId,
					input: messageInput(text, attachments),
					model: this.selectedModel || null,
					...(sandboxPolicy === undefined
						? {}
						: { sandboxPolicy: { type: sandboxPolicy.type } }),
				},
				parseTurnStartResponse,
			);
			this.sentTexts = [...this.sentTexts, text];
			if (!isCurrent()) return true;
			this.acceptedTurnSeq = submission;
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
			this.threads = withThreadPreview(this.threads, threadId, text);
			if (sandboxOverride !== null) {
				const turnId = result.turn.id;
				const currentTurn = () =>
					isCurrent() && this.transcript.turnId === turnId;
				this.refreshEffectiveSandbox(
					threadId,
					sandboxOverride,
					currentTurn,
				).catch((error: unknown) => {
					if (!currentTurn()) return;
					this.notify(
						"warning",
						`Message sent. Unable to refresh sandbox status: ${errorSentence(error)} Open /sandbox to check it.`,
					);
				});
			}
			return true;
		} catch (error) {
			this.reportFailure(
				"Unable to send message",
				error,
				() => void this.sendMessage(text, attachments),
			);
			return false;
		}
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

	runLocalShell(command: string): Promise<void> | null {
		const pending = this.runShell(command);
		return pending === null ? null : pending.then(() => undefined);
	}

	async steerMessage(
		text: string,
		attachments: Attachments = NO_ATTACHMENTS,
	): Promise<void> {
		const threadId = this.activeThreadId;
		const turnId = this.transcript.turnId;
		if (
			threadId === null ||
			threadId === "" ||
			turnId === null ||
			turnId === ""
		) {
			return;
		}
		try {
			await this.conn.requireClient().call(
				"turn/steer",
				{
					threadId,
					expectedTurnId: turnId,
					input: messageInput(text, attachments),
				},
				parseTurnSteerResponse,
			);
			if (text !== "") {
				this.sentTexts = [...this.sentTexts, text];
			}
		} catch (error) {
			this.reportFailure(
				"Unable to steer turn",
				error,
				() => void this.steerMessage(text, attachments),
			);
		}
	}

	queueFollowup(text: string): boolean {
		if (!this.running) {
			void this.sendMessage(text);
			return true;
		}
		if (this.queuedFollowups.length >= 32) {
			this.pushNotice(
				"warning",
				"Follow-up queue is full (32); wait for the active turn or press Esc",
			);
			return false;
		}
		this.queuedFollowups = [...this.queuedFollowups, text];
		return true;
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

	steerFollowup(index: number): void {
		const text = this.queuedFollowups[index];
		if (text === undefined) return;
		this.removeFollowup(index);
		void this.steerMessage(text);
	}

	async interruptTurn(
		threadId: string | null = this.activeThreadId,
		turnId: string | null = this.transcript.turnId,
	): Promise<void> {
		const current = () =>
			this.running &&
			this.activeThreadId === threadId &&
			this.transcript.turnId === turnId;
		if (threadId === null || turnId === null || !current()) return;
		try {
			await this.conn
				.requireClient()
				.call("turn/interrupt", { threadId, turnId }, parseVoidResponse);
		} catch (error) {
			if (current())
				this.reportFailure(
					"Interrupt failed",
					error,
					() => void this.interruptTurn(threadId, turnId),
				);
		}
	}

	async saveModel(model: string, effort: string | null): Promise<boolean> {
		const opened = this.panelGeneration;
		const generation = this.conn.generation;
		try {
			await this.conn
				.requireClient()
				.call(
					"config/batchWrite",
					{ edits: modelBatchEdits(model, effort) },
					parseVoidResponse,
				);
		} catch (error) {
			this.reportFailure(
				"Could not save",
				error,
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
				error,
				() => void this.loadConfig(generation),
			);
		}
		await this.loadSettings(generation);
		this.closePanelIf(opened);
		return true;
	}

	private clearSettingsFailure(): void {
		if (this.settingsNoticeId !== 0) this.dismiss(this.settingsNoticeId);
		this.settingsNoticeId = 0;
		this.settingsConflict = false;
	}

	async saveSettings(
		edits: readonly SettingEdit[],
		retry?: () => void,
		expectedVersion?: string,
	): Promise<boolean> {
		const opened = this.panelGeneration;
		const generation = this.conn.generation;
		if (retry !== undefined) this.clearSettingsFailure();
		try {
			await this.conn.requireClient().call(
				"config/batchWrite",
				{
					edits: settingsBatchEdits(edits),
					...(expectedVersion ? { expectedVersion } : {}),
				},
				parseVoidResponse,
			);
		} catch (error) {
			if (generation !== this.conn.generation) return false;
			const conflict = error instanceof RpcError && error.code === -32600;
			if (conflict) await this.loadSettings(generation);
			if (generation !== this.conn.generation) return false;
			const draftRetry = opened === this.panelGeneration ? retry : undefined;
			const noticeId = this.reportFailure(
				"Could not save settings",
				conflict
					? "Settings changed elsewhere. Review your edits and save again."
					: error,
				() => {
					if (generation !== this.conn.generation) return;
					if (draftRetry !== undefined) {
						if (opened === this.panelGeneration) draftRetry();
					} else if (conflict) {
						this.openPanel("settings");
					} else {
						void this.saveSettings(edits, undefined, expectedVersion);
					}
				},
			);
			if (draftRetry !== undefined) {
				this.settingsNoticeId = noticeId;
				this.settingsConflict = conflict;
			}
			return false;
		}
		if (generation !== this.conn.generation) return true;
		const theme = edits.find((edit) => edit.keyPath === "theme");
		if (typeof theme?.value === "string") {
			this.applyThemeSetting(parseThemeSetting(theme.value));
		}
		const notifications = edits.find(
			(edit) => edit.keyPath === "notifications",
		);
		if (typeof notifications?.value === "boolean") {
			this.notificationsEnabled = notifications.value;
		}
		await this.loadSettings(generation);
		if (generation !== this.conn.generation) return true;
		const approvalEdit = edits.find((edit) => edit.keyPath === "approval");
		const sandboxEdit = edits.find((edit) => edit.keyPath === "sandbox.mode");
		if (approvalEdit !== undefined || sandboxEdit !== undefined) {
			this.configStatus = {
				...this.configStatus,
				...(typeof approvalEdit?.value === "string"
					? { approval: approvalEdit.value }
					: {}),
				...(typeof sandboxEdit?.value === "string"
					? { sandbox: sandboxEdit.value }
					: {}),
			};
			this.notify(
				"info",
				"Settings saved. Open threads keep their approval and sandbox.",
			);
		}
		this.closePanelIf(opened);
		return true;
	}

	async loadLoginProviders(): Promise<void> {
		const generation = this.conn.generation;
		const providers = await this.conn
			.requireClient()
			.call("dalgona/auth/providers", {}, parseLoginProvidersResponse);
		if (generation !== this.conn.generation) return;
		this.loginProviders = providers;
	}

	async startLogin(
		provider: string,
		method: AuthFlowKind,
		apiKey: string = "",
	): Promise<void> {
		if (method === "apiKey") {
			await this.startAPIKeyLogin(provider, apiKey);
			return;
		}
		const staleTx = this.login?.transactionId ?? null;
		const flow = initialLoginFlow(provider, method);
		this.login = flow;
		if (staleTx !== null) {
			await this.sendLoginCancel(staleTx);
			if (this.login !== flow) return;
		}
		try {
			const target = resolveAuthTarget(this.loginProviders, provider);
			const status = await this.conn
				.requireClient()
				.call(
					"dalgona/auth/start",
					authStartParams(method, target, newOperationId()),
					parseAuthStatusResponse,
				);
			if (this.login !== flow) {
				if (liveAuthState(status.state)) {
					void this.sendLoginCancel(status.transactionId);
				}
				return;
			}
			if (!liveAuthState(status.state) && status.state !== "succeeded") {
				this.login = null;
				this.notify(
					"error",
					`Login failed: ${status.error ?? `sign-in ${status.state}`}`,
					[
						{
							label: "Try again",
							run: () => void this.startLogin(provider, method),
						},
					],
				);
				return;
			}
			this.login = applyAuthStatus(flow, status);
		} catch (error) {
			if (this.login !== flow) return;
			const text = errorMessage(error);
			this.login = null;
			this.notify("error", `Login failed: ${text}`, [
				{
					label: "Try again",
					run: () => void this.startLogin(provider, method),
				},
			]);
		}
	}

	private async startAPIKeyLogin(
		provider: string,
		apiKey: string,
	): Promise<void> {
		const existing = this.login;
		const reuseTx =
			existing !== null &&
			existing.provider === provider &&
			existing.method === "apiKey" &&
			existing.transactionId !== null
				? existing.transactionId
				: null;
		const staleTx =
			existing !== null &&
			existing.transactionId !== null &&
			existing.transactionId !== reuseTx
				? existing.transactionId
				: null;
		let active: LoginFlow =
			reuseTx !== null && existing !== null
				? { ...existing, pending: true, error: null }
				: initialLoginFlow(provider, "apiKey");
		this.login = active;
		if (staleTx !== null) {
			await this.sendLoginCancel(staleTx);
			if (this.login !== active) return;
		}
		try {
			let transactionId = reuseTx;
			if (transactionId === null) {
				const target = resolveAuthTarget(this.loginProviders, provider);
				const started = await this.conn
					.requireClient()
					.call(
						"dalgona/auth/start",
						authStartParams("apiKey", target, newOperationId()),
						parseAuthStatusResponse,
					);
				if (this.login !== active) {
					if (liveAuthState(started.state)) {
						void this.sendLoginCancel(started.transactionId);
					}
					return;
				}
				if (started.state !== "awaitingInput") {
					this.applyAPIKeyStatus(active, started);
					return;
				}
				transactionId = started.transactionId;
				active = { ...active, transactionId };
				this.login = active;
			}
			const submitted = await this.conn
				.requireClient()
				.call(
					"dalgona/auth/submit",
					authSubmitParams(transactionId, "apiKey", apiKey, newOperationId()),
					parseAuthStatusResponse,
				);
			if (this.login !== active) return;
			this.applyAPIKeyStatus(active, submitted);
		} catch (error) {
			if (this.login !== active) return;
			const text = errorMessage(error);
			const gone = /expired|not open/i.test(text);
			this.login = {
				...active,
				transactionId: gone ? null : active.transactionId,
				pending: false,
				error: text,
			};
		}
	}

	private applyAPIKeyStatus(
		active: LoginFlow,
		status: ReturnType<typeof parseAuthStatusResponse>,
	): void {
		if (status.state === "succeeded") {
			this.login = {
				...active,
				transactionId: status.transactionId,
				pending: false,
				error: null,
			};
			return;
		}
		if (!liveAuthState(status.state)) {
			this.login = {
				...active,
				transactionId: null,
				pending: false,
				error: status.error ?? "login failed",
			};
			return;
		}
		this.login = applyAuthStatus(active, status);
	}

	async submitLoginCode(value: string): Promise<void> {
		const current = this.login;
		if (
			current === null ||
			current.method !== "manualCode" ||
			current.transactionId === null ||
			current.pending
		) {
			return;
		}
		const active: LoginFlow = { ...current, pending: true, error: null };
		this.login = active;
		const kind = value.includes("://") ? "redirectUrl" : "authorizationCode";
		try {
			const status = await this.conn
				.requireClient()
				.call(
					"dalgona/auth/submit",
					authSubmitParams(
						current.transactionId,
						kind,
						value,
						newOperationId(),
					),
					parseAuthStatusResponse,
				);
			if (this.login !== active) return;
			if (status.state === "succeeded") {
				this.login = {
					...active,
					transactionId: status.transactionId,
					pending: true,
					error: null,
				};
				return;
			}
			if (!liveAuthState(status.state)) {
				this.login = null;
				if (status.state !== "cancelled") {
					this.notify(
						"error",
						`Login failed: ${status.error ?? `sign-in ${status.state}`}`,
						[
							{
								label: "Try again",
								run: () => void this.startLogin(active.provider, active.method),
							},
						],
					);
				}
				return;
			}
			this.login = applyAuthStatus(active, status);
		} catch (error) {
			if (this.login !== active) return;
			this.login = { ...active, pending: false, error: errorMessage(error) };
		}
	}

	async logoutProvider(provider: string, slotId?: string): Promise<void> {
		try {
			const target = resolveAuthTarget(this.loginProviders, provider);
			const params = authLogoutParams(target, newOperationId(), slotId);
			await this.conn
				.requireClient()
				.call("dalgona/auth/logout", params, parseAuthLogoutResponse);
			this.notify("info", `Signed out of ${provider}`);
			this.reloadModels();
			await this.loadLoginProviders();
		} catch (error) {
			this.notify(
				"error",
				`Sign out failed: ${errorSentence(error)} Open /login and try again.`,
			);
		}
	}

	cancelLogin(): void {
		const transactionId = this.login?.transactionId ?? null;
		this.login = null;
		if (transactionId !== null) void this.sendLoginCancel(transactionId);
	}

	respondApproval(request: ApprovalRequest, decision: ApprovalDecision): void {
		this.conn.requireClient().respond(request.id, { decision });
		this.settleRequest(request);
	}

	answerQuestion(
		request: QuestionRequest,
		selections: readonly QuestionSelection[],
	): void {
		this.sendQuestion(request, selections);
	}

	cancelQuestion(request: QuestionRequest): void {
		this.sendQuestion(request, null);
	}

	private sendQuestion(
		request: QuestionRequest,
		selections: readonly QuestionSelection[] | null,
	): void {
		if (!this.requests.includes(request)) return;
		if (this.questionSubmissions.get(request.id)?.correction === null) return;
		if (selections !== null && request.expiresAt !== undefined) {
			if (selections.length !== request.questions.length) return;
			if (
				!request.questions.every((question, index) => {
					const answer = selections[index];
					return answer !== undefined && validSelection(question, answer);
				})
			)
				return;
		}
		const response =
			selections === null
				? { answers: {} }
				: questionResponse(request, selections);
		if (request.expiresAt !== undefined && questionRemainingMs(request) === 0)
			return;
		this.conn.requireClient().respond(request.id, response);
		this.questionSubmissions = new Map(this.questionSubmissions).set(
			request.id,
			{ selections: selections ?? [], correction: null },
		);
	}

	async requestDesktopNotifications(): Promise<void> {
		if (notificationPermission() === undefined) return;
		await Notification.requestPermission();
		this.desktopNotifications = desktopState(notificationPermission());
	}

	notifyAttention(kind: AttentionKind, threadId: string): void {
		this.desktopNotifications = deliverAttentionNotification(
			kind,
			threadId,
			this.threads,
			this.notificationsEnabled,
		);
	}

	private pushNotice(
		tone: NoticeTone,
		text: string,
		actions: readonly NoticeAction[] = [],
	): number {
		const id = ++this.noticeSeq;
		this.notices = pushNoticeList(this.notices, id, tone, text, actions);
		return id;
	}

	private clearRefusal(): void {
		if (this.refusalId === null) return;
		this.dismiss(this.refusalId);
		this.refusalId = null;
	}

	private clearErrors(): void {
		this.notices = this.notices.filter((notice) => notice.tone !== "error");
	}

	reportFailure(action: string, error: unknown, retry: () => void): number {
		const recovery: NoticeAction =
			this.connection === "connected"
				? { label: "Try again", run: retry }
				: this.conn.reconnectAction();
		return this.pushNotice("error", `${action}: ${errorSentence(error)}`, [
			recovery,
		]);
	}

	private async loadInitialData(generation: number): Promise<void> {
		const safeLoad = (
			title: string,
			load: () => Promise<void>,
		): Promise<void> =>
			load().catch((error: unknown) => {
				if (generation === this.conn.generation) {
					this.reportFailure(title, error, () => void safeLoad(title, load));
				}
			});
		await Promise.all([
			safeLoad("Unable to load threads", () => this.loadThreads(generation)),
			safeLoad("Unable to load models", () => this.loadModels(generation)),
			safeLoad("Unable to load configuration", () =>
				this.loadConfig(generation),
			),
			safeLoad("Unable to load keywords", () => this.loadKeywords(generation)),
			this.loadSettings(generation),
			this.loadCapabilities(generation),
		]);
	}

	private async loadCapabilities(generation: number): Promise<void> {
		try {
			const result = await this.conn
				.requireClient()
				.call("dalgona/capabilities/read", {}, parseCapabilitiesReadResponse);
			if (generation !== this.conn.generation) return;
			this.sandboxCapabilities = result.sandbox;
		} catch {
			if (generation !== this.conn.generation) return;
			this.sandboxCapabilities = null;
		}
	}

	private async loadThreads(
		generation: number,
		cursor: string | null = null,
	): Promise<void> {
		const openThread = this.activeThreadId;
		if (cursor === null) this.pendingResume = openThread;
		this.loadingThreads = true;
		try {
			const result =
				cursor === null
					? await this.listThreads()
					: await this.listOlderThreads(cursor, this.threads);
			if (generation !== this.conn.generation) return;
			this.nextThreadCursor = result.nextCursor;
			if (cursor !== null) {
				this.threads = appendThreadPage(this.threads, result.threads);
				return;
			}
			const active =
				openThread === this.activeThreadId && this.pendingResume !== null
					? undefined
					: this.threads.find((thread) => thread.id === this.activeThreadId);
			this.threads =
				active === undefined
					? result.threads
					: appendThreadPage([active], result.threads);
			await this.resumePendingThread();
		} finally {
			if (generation === this.conn.generation) this.loadingThreads = false;
		}
	}

	private async loadModels(generation: number): Promise<void> {
		const result = await this.conn
			.requireClient()
			.call("model/list", { includeHidden: false }, parseModelListResponse);
		if (generation !== this.conn.generation) return;
		this.models = result;
		this.selectedModel = pickSelectedModel(result, this.selectedModel);
	}

	private async loadConfig(generation: number): Promise<void> {
		const result = await this.conn
			.requireClient()
			.call("config/read", {}, parseConfigReadResponse);
		if (generation !== this.conn.generation) return;
		this.configStatus = result;
		if (this.threadStatus !== null) {
			this.threadStatus = {
				...this.threadStatus,
				model: result.model,
				effort: result.effort,
			};
		}
		if (result.model) this.selectedModel = result.model;
	}

	private async loadSettings(generation: number): Promise<void> {
		if (generation !== this.conn.generation) return;
		const read = ++this.settingsReadSeq;
		const current = () =>
			generation === this.conn.generation && read === this.settingsReadSeq;
		try {
			const { settings, version } = await this.conn
				.requireClient()
				.call("dalgona/settings/read", {}, parseSettingsReadResponse);
			if (!current()) return;
			this.settingValues = settings;
			this.settingsVersion = version;
			this.notificationsEnabled = settings.some(
				(entry) => entry.key === "notifications" && entry.value === true,
			);
			const applied = applySettingsValues(settings, this.applyThemeSetting);
			if (applied.verbosity !== undefined) this.verbosity = applied.verbosity;
			if (applied.statusHide !== undefined)
				this.statusHide = applied.statusHide;
		} catch (error) {
			if (!current()) return;
			this.reportFailure(
				"Unable to load settings",
				error,
				() => void this.loadSettings(generation),
			);
		}
	}

	private async loadKeywords(generation: number): Promise<void> {
		const result = await this.conn
			.requireClient()
			.call("dalgona/keywords/list", {}, parseKeywordsResponse);
		if (generation !== this.conn.generation) return;
		this.keywords = result;
	}

	private async refreshEffectiveSandbox(
		threadId: string,
		requested: SandboxMode,
		isCurrent: () => boolean,
	): Promise<void> {
		if (
			requested === "off" &&
			this.threadStatus !== null &&
			this.threadStatus.sandbox !== "off"
		) {
			this.threadStatus = { ...this.threadStatus, sandbox: "off" };
		}
		const sandbox = await this.conn
			.requireClient()
			.call(
				"thread/read",
				{ threadId, includeTurns: false },
				parseEffectiveSandboxMode,
			);
		if (
			sandbox !== null &&
			isCurrent() &&
			this.threadStatus !== null &&
			this.threadStatus.sandbox !== sandbox
		) {
			this.threadStatus = { ...this.threadStatus, sandbox };
		}
	}

	private async readThread(threadId: string, selection: number): Promise<void> {
		const thread = await this.conn
			.requireClient()
			.call(
				"thread/read",
				{ threadId, includeTurns: true },
				parseThreadReadResponse,
			);
		if (selection !== this.selectionGeneration) return;
		this.threadTurnOutcomes = recordThreadTurn(
			this.threadTurnOutcomes,
			thread.summary.id,
			lastTurnStatus(thread),
		);
		this.transcript = transcriptForThread(thread, this.knownChildren);
		this.syncShownRequest();
	}

	private async loadAdvisor(threadId: string): Promise<void> {
		const advisor = await fetchAdvisor(this.conn.requireClient(), threadId);
		if (threadId === this.activeThreadId) this.advisor = advisor;
	}

	private async execShell(
		threadId: string,
		cwd: string,
		command: string,
	): Promise<ShellRun | null> {
		const result = await runShellCommand(
			this.conn.requireClient(),
			this.conn.platformFamily,
			++this.shellCount,
			cwd,
			command,
		);
		if (this.transcript.threadId !== threadId) return null;
		this.transcript = {
			...this.transcript,
			items: [...this.transcript.items, result.item],
		};
		return result.run;
	}

	private upsertThread(thread: ThreadDetail): void {
		const updated = upsertThreadDetail(
			this.threads,
			this.threadTurnOutcomes,
			thread,
		);
		this.threadTurnOutcomes = updated.threadTurnOutcomes;
		this.threads = updated.threads;
	}

	private requireThread(): string {
		if (this.activeThreadId === null) throw new Error("No thread is open.");
		return this.activeThreadId;
	}

	private refuseWhileRunning(kind: PanelKind): void {
		const name =
			slashCommands.find((command) => command.panel === kind)?.name ?? kind;
		this.refuseCommandWhileRunning(name);
	}

	refuseCommandWhileRunning(name: string): void {
		const text = `/${name} is unavailable while a turn is working; wait for it to finish or interrupt it first`;
		const threadId = this.activeThreadId;
		const turnId = this.transcript.turnId;
		this.clearRefusal();
		const id = this.pushNotice("warning", text, [
			{
				label: "Interrupt",
				run: () => void this.interruptTurn(threadId, turnId),
			},
			{ label: "Close", run: () => this.dismiss(id) },
		]);
		this.refusalId = id;
	}

	private sendLoginCancel(transactionId: string): Promise<void> {
		const client = this.conn.optionalClient;
		if (client === undefined || client === null) return Promise.resolve();
		return client
			.call("dalgona/auth/cancel", { transactionId }, parseAuthCancelResponse)
			.then(() => undefined)
			.catch(() => undefined);
	}

	private handleLoginCompleted(
		notification: Extract<AppNotification, { readonly type: "loginCompleted" }>,
	): void {
		const current = this.login;
		const resolution = resolveLoginCompletion(current, notification);
		if (resolution === null) return;
		this.login = resolution.nextFlow;
		if (resolution.retry && current !== null) {
			this.notify(
				"error",
				`Login failed: ${notification.error ?? "unknown error"}`,
				[
					{
						label: "Try again",
						run: () => void this.startLogin(current.provider, current.method),
					},
				],
			);
			return;
		}
		if (resolution.signedInProvider !== null) {
			this.reloadModels();
			const provider = resolution.signedInProvider;
			const guidance =
				this.panel === "login" && this.deciderLogin === provider
					? `. Open Presets, select Decider and choose ${provider}.`
					: "";
			this.notify("info", `Signed in to ${provider}${guidance}`);
			if (this.panel === "login") this.closePanel();
		}
	}

	private reloadModels(): void {
		this.loadModels(this.conn.generation).catch((error: unknown) =>
			this.reportFailure("Unable to load models", error, () =>
				this.reloadModels(),
			),
		);
	}

	private syncShownRequest(): void {
		this.shownRequestId = selectActiveRequest(
			this.requests,
			this.activeThreadId,
			this.transcript.childThreadIds,
			this.shownRequestId,
		).shownID;
	}

	private recordQuestion(
		request: QuestionRequest,
		resolution: string | null,
	): void {
		let facts = this.observedQuestions.get(request.threadId);
		if (facts === undefined) {
			facts = new SvelteMap<string, QuestionFact>();
			this.observedQuestions.set(request.threadId, facts);
		}
		facts.set(itemKey(request.turnId, request.itemId), {
			count: request.questions.length,
			resolution:
				resolutionNotice(resolution, null) === null ? null : resolution,
		});
	}

	private settleRequest(request: ServerRequest): void {
		this.questionDrafts.delete(request.id);
		this.requests = resolveRequest(this.requests, request.id);
		this.syncShownRequest();
		this.patchChanges = forgetPatchChanges(this.patchChanges, request);
		if (this.questionSubmissions.has(request.id)) {
			const submissions = new Map(this.questionSubmissions);
			submissions.delete(request.id);
			this.questionSubmissions = submissions;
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
		const structural =
			applied &&
			(notification.type !== "delta" ||
				update.transcript.items.length !== previous.items.length);
		this.assignTranscript(update.transcript, structural);
		this.knownChildren = update.knownChildren;
		if (update.transcript.childThreadIds !== previous.childThreadIds) {
			this.syncShownRequest();
		}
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
			this.threadTurnOutcomes = recordThreadTurn(
				this.threadTurnOutcomes,
				notification.threadId,
				notification.turn.status,
			);
		}
		if (
			(notification.type === "turnStarted" ||
				notification.type === "turnCompleted") &&
			notification.threadId === this.activeThreadId &&
			notification.turn.id === this.transcript.turnId
		) {
			this.clearRefusal();
			this.effortPicks = noEffortPicks;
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
			this.sendNextFollowup(this.activeThreadId);
		}
	}

	private sendNextFollowup(threadId: string): void {
		const next = this.queuedFollowups[0];
		if (next === undefined || this.activeThreadId !== threadId) return;
		this.queuedFollowups = dropSentFollowup(this.queuedFollowups);
		void this.sendMessage(next);
	}
}
