import type { Attachments, ShellRun } from "./attachments";
import type { PanelKind } from "./commands";
import { threadTitle } from "./labels";
import type { AttentionKind, DesktopNotifications } from "./notifications";
import {
	activeRequest,
	itemsAwaitingApproval,
	type KnownChildThreads,
	type PatchChanges,
	patchChangesFor,
	requestsElsewhere,
} from "./reducer";
import { ConnectionManager } from "./session/connection.svelte";
import { LoginStore } from "./session/login.svelte";
import { NoticeStore } from "./session/notices.svelte";
import { RequestStore } from "./session/requests.svelte";
import { ThreadStore } from "./session/threads.svelte";
import { TranscriptStore } from "./session/transcript.svelte";
import type { RpcPort, SessionLocation } from "./session/types";
import { applyThemeToPage, WorkspaceStore } from "./session/workspace.svelte";
import type { SettingEdit } from "./settings";
import type { ThemeSetting } from "./theme/theme";
import type {
	AdvisorSummary,
	ApprovalDecision,
	ApprovalRequest,
	ConnectionState,
	FileChange,
	FileMatch,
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
	ThreadListResult,
	ThreadSummary,
	TokenUsage,
	TranscriptState,
	TreeTurn,
	WaitingElsewhere,
} from "./types";
import type { SettingValue, ThreadSearchHit } from "./validation";
import type { Verbosity } from "./verbosity";

export type { RpcPort };

export class Session {
	private readonly noticeStore: NoticeStore;
	private readonly connectionManager: ConnectionManager;
	private readonly requestStore: RequestStore;
	private readonly loginStore: LoginStore;
	private readonly workspaceStore: WorkspaceStore;
	private readonly threadStore: ThreadStore;
	private readonly transcriptStore: TranscriptStore;

	running: boolean = $derived.by(
		() => this.transcriptStore.transcript.turnStatus === "inProgress",
	);
	retryRemainingMs: number | null = $derived.by(() => {
		const activeThreadId = this.threadStore.activeThreadId;
		const wait =
			activeThreadId === null
				? undefined
				: this.transcriptStore.retryWaits[activeThreadId];
		if (
			wait === undefined ||
			wait.turnId !== this.transcriptStore.transcript.turnId
		) {
			return null;
		}
		return wait.remainingMs;
	});
	currentRequest: ServerRequest | null = $derived.by(() =>
		activeRequest(
			this.requestStore.requests,
			this.threadStore.activeThreadId,
			this.transcriptStore.transcript.childThreadIds,
		),
	);
	waitingElsewhere: WaitingElsewhere = $derived.by(() => {
		const waiting = requestsElsewhere(
			this.requestStore.requests,
			this.threadStore.activeThreadId,
			this.transcriptStore.transcript.childThreadIds,
		);
		return { count: waiting.length, threadId: waiting[0]?.threadId ?? null };
	});
	awaitingApproval: ReadonlySet<string> = $derived.by(() =>
		itemsAwaitingApproval(
			this.requestStore.requests,
			this.threadStore.activeThreadId,
			this.transcriptStore.transcript.childThreadIds,
		),
	);
	approvalChanges: readonly FileChange[] = $derived.by(() => {
		const request = this.currentRequest;
		if (request === null) return [];
		const changes = patchChangesFor(
			this.requestStore.patchChanges,
			request.threadId,
			request.itemId,
		);
		if (changes !== null) return changes;
		const item = this.transcriptStore.transcript.items.find(
			(entry) => entry.id === request.itemId && entry.turnId === request.turnId,
		);
		return item?.kind === "fileChange" ? item.changes : [];
	});
	activeTitle: string = $derived.by(() => {
		const thread = this.threadStore.threads.find(
			(entry) => entry.id === this.threadStore.activeThreadId,
		);
		return thread === undefined ? "No thread selected" : threadTitle(thread);
	});
	history: readonly string[] = $derived.by(() => {
		const texts: string[] = [];
		const prompts = this.transcriptStore.transcript.items.flatMap((item) =>
			item.kind === "userMessage" ? [item.text] : [],
		);
		for (const text of prompts) {
			if (text !== "" && texts[texts.length - 1] !== text) texts.push(text);
		}
		for (const text of this.transcriptStore.sentTexts) {
			if (text !== "" && !texts.includes(text)) texts.push(text);
		}
		return texts;
	});

	constructor(
		dial: (url: string, handlers: RpcHandlers) => RpcPort,
		applyThemeSetting: (setting: ThemeSetting) => void = applyThemeToPage,
	) {
		this.noticeStore = new NoticeStore();
		this.connectionManager = new ConnectionManager({
			dial,
			notices: this.noticeStore,
			resetOnConnect: () => {
				this.threadStore.resetForConnect();
				this.requestStore.resetForConnect();
			},
			bumpSelection: () => {
				this.threadStore.bumpSelection();
			},
			onInitialize: async (generation) => {
				await Promise.all([
					this.connectionManager.safeLoad(
						generation,
						"Unable to load threads",
						() => this.threadStore.loadThreads(generation),
					),
					this.connectionManager.safeLoad(
						generation,
						"Unable to load models",
						() => this.workspaceStore.loadModels(generation),
					),
					this.connectionManager.safeLoad(
						generation,
						"Unable to load configuration",
						() => this.workspaceStore.loadConfig(generation),
					),
					this.connectionManager.safeLoad(
						generation,
						"Unable to load keywords",
						() => this.workspaceStore.loadKeywords(generation),
					),
					this.connectionManager.safeLoad(
						generation,
						"Unable to load settings",
						() => this.workspaceStore.loadSettings(generation),
					),
				]);
			},
			onNotification: (notification) => {
				this.transcriptStore.handleNotification(notification);
			},
			onRequest: (request) => {
				this.requestStore.trackIncoming(request);
			},
		});
		this.requestStore = new RequestStore(this.connectionManager, (threadId) =>
			this.notifyAttention("waiting", threadId),
		);
		this.loginStore = new LoginStore(this.connectionManager, () => {
			this.workspaceStore.reloadModels();
			if (this.workspaceStore.panel === "login") {
				this.workspaceStore.closePanel();
			}
		});
		this.workspaceStore = new WorkspaceStore(
			this.connectionManager,
			{
				isRunning: () => this.running,
				activeThreadId: () => this.threadStore.activeThreadId,
				cancelLogin: () => this.loginStore.cancel(),
				loadLoginProviders: () => this.loginStore.loadProviders(),
				interruptTurn: () => this.transcriptStore.interruptTurn(),
			},
			applyThemeSetting,
		);
		this.threadStore = new ThreadStore(this.connectionManager, {
			listThreads: (cursor) => this.listThreads(cursor),
			selectThread: (threadId) => this.selectThread(threadId),
			createThread: () => this.createThread(),
			loadMoreThreads: () => this.loadMoreThreads(),
			getKnownChildren: () => this.transcriptStore.knownChildren,
			setTranscript: (transcript) => {
				this.transcriptStore.transcript = transcript;
			},
			keepPendingPatchChanges: () => this.requestStore.keepPending(),
			clearQueuedFollowups: () => {
				this.transcriptStore.queuedFollowups = [];
			},
			applyOpenedStatus: (status) => {
				this.workspaceStore.status = status;
				this.workspaceStore.selectedModel =
					status.model || this.workspaceStore.selectedModel;
			},
			selectedModelOrNull: () => this.workspaceStore.selectedModel || null,
		});
		this.transcriptStore = new TranscriptStore(this.connectionManager, {
			threads: this.threadStore,
			requests: this.requestStore,
			login: this.loginStore,
			selectedModelOrNull: () => this.workspaceStore.selectedModel || null,
			sendMessage: (text, attachments) => this.sendMessage(text, attachments),
			notifyAttention: (kind, threadId) => this.notifyAttention(kind, threadId),
		});
	}

	get connection(): ConnectionState {
		return this.connectionManager.state;
	}
	set connection(value: ConnectionState) {
		this.connectionManager.state = value;
	}

	get userAgent(): string | null {
		return this.connectionManager.userAgent;
	}
	set userAgent(value: string | null) {
		this.connectionManager.userAgent = value;
	}

	get threads(): readonly ThreadSummary[] {
		return this.threadStore.threads;
	}
	set threads(value: readonly ThreadSummary[]) {
		this.threadStore.threads = value;
	}

	get activeThreadId(): string | null {
		return this.threadStore.activeThreadId;
	}
	set activeThreadId(value: string | null) {
		this.threadStore.activeThreadId = value;
	}

	get transcript(): TranscriptState {
		return this.transcriptStore.transcript;
	}
	set transcript(value: TranscriptState) {
		this.transcriptStore.transcript = value;
	}

	get transcriptRevision(): number {
		return this.transcriptStore.transcriptRevision;
	}
	set transcriptRevision(value: number) {
		this.transcriptStore.transcriptRevision = value;
	}

	get models(): readonly ModelOption[] {
		return this.workspaceStore.models;
	}
	set models(value: readonly ModelOption[]) {
		this.workspaceStore.models = value;
	}

	get modelAcceptsImages(): boolean {
		return this.workspaceStore.modelAcceptsImages;
	}

	get selectedModel(): string {
		return this.workspaceStore.selectedModel;
	}
	set selectedModel(value: string) {
		this.workspaceStore.selectedModel = value;
	}

	get status(): StatusInfo {
		return this.workspaceStore.status;
	}
	set status(value: StatusInfo) {
		this.workspaceStore.status = value;
	}

	get usage(): Readonly<Record<string, TokenUsage>> {
		return this.threadStore.usage;
	}
	set usage(value: Readonly<Record<string, TokenUsage>>) {
		this.threadStore.usage = value;
	}

	get statusHide(): readonly string[] {
		return this.workspaceStore.statusHide;
	}
	set statusHide(value: readonly string[]) {
		this.workspaceStore.statusHide = value;
	}

	get keywords(): readonly KeywordDefinition[] {
		return this.workspaceStore.keywords;
	}
	set keywords(value: readonly KeywordDefinition[]) {
		this.workspaceStore.keywords = value;
	}

	get advisor(): AdvisorSummary {
		return this.threadStore.advisor;
	}
	set advisor(value: AdvisorSummary) {
		this.threadStore.advisor = value;
	}

	get requests(): readonly ServerRequest[] {
		return this.requestStore.requests;
	}
	set requests(value: readonly ServerRequest[]) {
		this.requestStore.requests = value;
	}

	get timedOutQuestions(): ReadonlySet<string> {
		return this.requestStore.timedOutQuestions;
	}
	set timedOutQuestions(value: ReadonlySet<string>) {
		this.requestStore.timedOutQuestions = value;
	}

	get questionSubmissions(): ReadonlyMap<RequestId, QuestionSubmission> {
		return this.requestStore.questionSubmissions;
	}
	set questionSubmissions(value: ReadonlyMap<RequestId, QuestionSubmission>) {
		this.requestStore.questionSubmissions = value;
	}

	get patchChanges(): PatchChanges {
		return this.requestStore.patchChanges;
	}
	set patchChanges(value: PatchChanges) {
		this.requestStore.patchChanges = value;
	}

	get knownChildren(): KnownChildThreads {
		return this.transcriptStore.knownChildren;
	}
	set knownChildren(value: KnownChildThreads) {
		this.transcriptStore.knownChildren = value;
	}

	get queuedFollowups(): readonly string[] {
		return this.transcriptStore.queuedFollowups;
	}
	set queuedFollowups(value: readonly string[]) {
		this.transcriptStore.queuedFollowups = value;
	}

	get sentTexts(): readonly string[] {
		return this.transcriptStore.sentTexts;
	}
	set sentTexts(value: readonly string[]) {
		this.transcriptStore.sentTexts = value;
	}

	get loadingThreads(): boolean {
		return this.threadStore.loadingThreads;
	}
	set loadingThreads(value: boolean) {
		this.threadStore.loadingThreads = value;
	}

	get nextThreadCursor(): string | null {
		return this.threadStore.nextThreadCursor;
	}
	set nextThreadCursor(value: string | null) {
		this.threadStore.nextThreadCursor = value;
	}

	get loadingTranscript(): boolean {
		return this.threadStore.loadingTranscript;
	}
	set loadingTranscript(value: boolean) {
		this.threadStore.loadingTranscript = value;
	}

	get startingThread(): boolean {
		return this.threadStore.startingThread;
	}
	set startingThread(value: boolean) {
		this.threadStore.startingThread = value;
	}

	get notices(): readonly Notice[] {
		return this.noticeStore.notices;
	}
	set notices(value: readonly Notice[]) {
		this.noticeStore.notices = value;
	}

	get statusSeq(): Readonly<Record<string, number>> {
		return this.threadStore.statusSeq;
	}
	set statusSeq(value: Readonly<Record<string, number>>) {
		this.threadStore.statusSeq = value;
	}

	get retryWaits(): Readonly<Record<string, RetryWait>> {
		return this.transcriptStore.retryWaits;
	}
	set retryWaits(value: Readonly<Record<string, RetryWait>>) {
		this.transcriptStore.retryWaits = value;
	}

	get reviewNote(): string | null {
		return this.transcriptStore.reviewNote;
	}
	set reviewNote(value: string | null) {
		this.transcriptStore.reviewNote = value;
	}

	get completedThreadIds(): ReadonlySet<string> {
		return this.threadStore.completedThreadIds;
	}
	set completedThreadIds(value: ReadonlySet<string>) {
		this.threadStore.completedThreadIds = value;
	}

	get verbosity(): Verbosity {
		return this.workspaceStore.verbosity;
	}
	set verbosity(value: Verbosity) {
		this.workspaceStore.verbosity = value;
	}

	get settingValues(): readonly SettingValue[] {
		return this.workspaceStore.settingValues;
	}
	set settingValues(value: readonly SettingValue[]) {
		this.workspaceStore.settingValues = value;
	}

	get panel(): PanelKind | null {
		return this.workspaceStore.panel;
	}
	set panel(value: PanelKind | null) {
		this.workspaceStore.panel = value;
	}

	get openedPanel(): number {
		return this.workspaceStore.openedPanel;
	}

	get loginProviders(): readonly LoginProvider[] {
		return this.loginStore.providers;
	}
	set loginProviders(value: readonly LoginProvider[]) {
		this.loginStore.providers = value;
	}

	get login(): LoginFlow | null {
		return this.loginStore.flow;
	}
	set login(value: LoginFlow | null) {
		this.loginStore.flow = value;
	}

	get panelTurnId(): string | null {
		return this.workspaceStore.panelTurnId;
	}
	set panelTurnId(value: string | null) {
		this.workspaceStore.panelTurnId = value;
	}

	get desktopNotifications(): DesktopNotifications {
		return this.noticeStore.desktopNotifications;
	}
	set desktopNotifications(value: DesktopNotifications) {
		this.noticeStore.desktopNotifications = value;
	}

	get fileSearchRoot(): string | null {
		return this.threadStore.fileSearchRoot;
	}

	start(location: SessionLocation): void {
		this.connectionManager.start(location);
	}

	stop(): void {
		this.connectionManager.stop();
	}

	connect(): Promise<void> {
		return this.connectionManager.connect();
	}

	notify(
		tone: NoticeTone,
		text: string,
		actions: readonly NoticeAction[] = [],
	): void {
		this.noticeStore.notify(tone, text, actions);
	}

	dismiss(id: number): void {
		this.noticeStore.dismiss(id);
	}

	openPanel(kind: PanelKind, turnId: string | null = null): void {
		this.workspaceStore.openPanel(kind, turnId);
	}

	closePanel(): void {
		this.workspaceStore.closePanel();
	}

	closePanelIf(generation: number): void {
		this.workspaceStore.closePanelIf(generation);
	}

	listThreads(cursor: string | null = null): Promise<ThreadListResult> {
		return this.threadStore.listThreads(cursor);
	}

	listOlderThreads(
		cursor: string,
		listed: readonly ThreadSummary[],
	): Promise<ThreadListResult> {
		return this.threadStore.listOlderThreads(cursor, listed);
	}

	loadMoreThreads(): Promise<void> {
		return this.threadStore.loadMoreThreads();
	}

	searchThreads(
		query: string,
		signal: AbortSignal,
	): Promise<readonly ThreadSearchHit[]> {
		return this.threadStore.searchThreads(query, signal);
	}

	threadTurns(): Promise<readonly TreeTurn[]> {
		return this.threadStore.threadTurns();
	}

	compactThread(): Promise<void> {
		return this.threadStore.compactThread();
	}

	forkThread(lastTurnId: string): Promise<void> {
		return this.threadStore.forkThread(lastTurnId);
	}

	setLeaf(turnId: string): Promise<void> {
		return this.threadStore.setLeaf(turnId);
	}

	rewindTo(beforeTurnId: string): Promise<void> {
		return this.threadStore.rewindTo(beforeTurnId);
	}

	refreshAdvisor(): Promise<void> {
		return this.threadStore.refreshAdvisor();
	}

	setAdvisor(enabled: boolean): Promise<void> {
		return this.threadStore.setAdvisor(enabled);
	}

	resetAdvisor(): Promise<void> {
		return this.threadStore.resetAdvisor();
	}

	readMail(): Promise<MailStatus> {
		return this.threadStore.readMail();
	}

	setRunOnMail(runOnMail: boolean): Promise<MailStatus> {
		return this.threadStore.setRunOnMail(runOnMail);
	}

	startReview(target: ReviewTarget): Promise<void> {
		return this.threadStore.startReview(target);
	}

	readItemOutput(itemId: string, offset: number): Promise<OutputPage> {
		return this.transcriptStore.readItemOutput(itemId, offset);
	}

	matchKeywords(text: string): Promise<readonly KeywordMatch[]> {
		return this.workspaceStore.matchKeywords(text);
	}

	searchFiles(query: string): Promise<readonly FileMatch[]> {
		return this.threadStore.searchFiles(query);
	}

	selectThread(threadId: string): Promise<void> {
		return this.threadStore.selectThread(threadId);
	}

	createThread(): Promise<void> {
		return this.threadStore.createThread();
	}

	sendMessage(text: string, attachments?: Attachments): Promise<boolean> {
		return this.transcriptStore.sendMessage(text, attachments);
	}

	runShell(command: string): Promise<ShellRun | null> | null {
		return this.transcriptStore.runShell(command);
	}

	steerMessage(text: string): Promise<void> {
		return this.transcriptStore.steerMessage(text);
	}

	queueFollowup(text: string): void {
		this.transcriptStore.queueFollowup(text);
	}

	editFollowup(index: number): string | undefined {
		return this.transcriptStore.editFollowup(index);
	}

	removeFollowup(index: number): void {
		this.transcriptStore.removeFollowup(index);
	}

	interruptTurn(): Promise<void> {
		return this.transcriptStore.interruptTurn();
	}

	saveModel(model: string, effort: string | null): Promise<boolean> {
		return this.workspaceStore.saveModel(model, effort);
	}

	saveSettings(edits: readonly SettingEdit[]): Promise<boolean> {
		return this.workspaceStore.saveSettings(edits);
	}

	loadLoginProviders(): Promise<void> {
		return this.loginStore.loadProviders();
	}

	startLogin(
		provider: string,
		method: LoginMethod,
		apiKey: string = "",
	): Promise<void> {
		return this.loginStore.start(provider, method, apiKey);
	}

	cancelLogin(): void {
		this.loginStore.cancel();
	}

	respondApproval(request: ApprovalRequest, decision: ApprovalDecision): void {
		this.requestStore.respondApproval(request, decision);
	}

	answerQuestion(
		request: QuestionRequest,
		selections: readonly QuestionSelection[],
	): void {
		this.requestStore.answerQuestion(request, selections);
	}

	cancelQuestion(request: QuestionRequest): void {
		this.requestStore.cancelQuestion(request);
	}

	requestDesktopNotifications(): Promise<void> {
		return this.noticeStore.requestDesktopNotifications();
	}

	notifyAttention(kind: AttentionKind, threadId: string): void {
		this.noticeStore.notifyAttention(kind, threadId, this.threadStore.threads);
	}
}
