export type RequestId = string | number;

export type ConnectionState =
	| "idle"
	| "connecting"
	| "connected"
	| "disconnected";

export type TurnStatus = "completed" | "interrupted" | "failed" | "inProgress";

export type TerminalTurnStatus = Exclude<TurnStatus, "inProgress">;

export type ThreadTurnOutcomes = ReadonlyMap<string, TerminalTurnStatus>;

export type ThreadActivity =
	| "notLoaded"
	| "idle"
	| "systemError"
	| "active"
	| "unknown";

export interface ThreadSummary {
	readonly id: string;
	readonly title: string;
	readonly preview: string;
	readonly status: ThreadActivity;
	readonly activeFlags?: readonly string[];
	readonly updatedAt: number;
	readonly model: string | null;
	readonly cwd: string;
}

export interface RetryWait {
	readonly turnId: string;
	readonly remainingMs: number;
}

export interface ASTSymbolDelta {
	readonly kind: string;
	readonly name: string;
	readonly change: string;
	readonly signatureBefore?: string;
	readonly signatureAfter?: string;
	readonly line: number;
}

export interface ASTDiffSummary {
	readonly path: string;
	readonly language: string;
	readonly changedLines: number;
	readonly collapseBody: boolean;
	readonly symbols: readonly ASTSymbolDelta[];
	readonly importsAdded: readonly string[];
	readonly importsRemoved: readonly string[];
	readonly callsChanged: readonly string[];
}

export interface FileChange {
	readonly path: string;
	readonly diff: string;
	readonly kind: string;
	readonly additions?: number;
	readonly deletions?: number;
	readonly diffOmitted: boolean;
	readonly astSummary?: ASTDiffSummary;
}

export type JsonValue =
	| null
	| boolean
	| number
	| string
	| readonly JsonValue[]
	| { readonly [key: string]: JsonValue };

export interface ReviewJudge {
	readonly part: number;
	readonly by: string;
	readonly fallback?: string;
}

export interface EditReview {
	readonly verdict: "clean" | "uncertain" | "flagged" | "error";
	readonly summary: string;
	readonly by?: string;
	readonly fallback?: string;
	readonly judges?: readonly ReviewJudge[];
}

interface OutputSpill {
	readonly path: string;
	readonly bytes: number;
	readonly sha256: string;
}

export interface OutputPage {
	readonly text: string;
	readonly offset: number;
	readonly next: number;
	readonly total: number;
}

export type TranscriptItem = { readonly turnId?: string } & (
	| {
			readonly id: string;
			readonly kind: "userMessage";
			readonly text: string;
			readonly turnId: string;
			readonly keywords: readonly KeywordMatch[];
	  }
	| {
			readonly id: string;
			readonly kind: "agentMessage";
			readonly text: string;
			readonly complete: boolean;
	  }
	| {
			readonly id: string;
			readonly kind: "reasoning";
			readonly text: string;
			readonly complete: boolean;
			readonly durationMs?: number | null;
	  }
	| {
			readonly id: string;
			readonly kind: "commandExecution";
			readonly command: string;
			readonly output: string;
			readonly outputTruncated?: boolean;
			readonly status: string;
			readonly exitCode: number | null;
			readonly durationMs: number | null;
			readonly spill?: OutputSpill;
	  }
	| {
			readonly id: string;
			readonly kind: "fileChange";
			readonly decline?: {
				readonly paths: readonly string[];
				readonly reason: string;
			};
			readonly changes: readonly FileChange[];
			readonly status: string;
			readonly review: EditReview | null;
	  }
	| {
			readonly id: string;
			readonly kind: "toolCall";
			readonly name: string;
			readonly arguments: JsonValue;
			readonly output: string;
			readonly status: string;
			readonly durationMs: number | null;
			readonly spill?: OutputSpill;
	  }
	| { readonly id: string; readonly kind: "plan"; readonly text: string }
	| {
			readonly id: string;
			readonly kind: "advisorNote";
			readonly advisor: string;
			readonly severity: string;
			readonly note: string;
	  }
	| { readonly id: string; readonly kind: "contextCompaction" }
	| {
			readonly id: string;
			readonly kind: "unsupported";
			readonly label: string;
	  }
);

export interface TurnSnapshot {
	readonly id: string;
	readonly status: TurnStatus;
	readonly items: readonly TranscriptItem[];
	readonly error: string | null;
	readonly startedAtMs?: number | null;
}

export interface ThreadDetail {
	readonly summary: ThreadSummary;
	readonly turns: readonly TurnSnapshot[];
}

export type PlanStepStatus = "pending" | "inProgress" | "completed";

export interface PlanStep {
	readonly step: string;
	readonly status: PlanStepStatus;
}

export interface TurnPlan {
	readonly turnId: string;
	readonly explanation: string | null;
	readonly steps: readonly PlanStep[];
}

export interface TranscriptState {
	readonly threadId: string | null;
	readonly turnId: string | null;
	readonly turnStatus: TurnStatus | null;
	readonly items: readonly TranscriptItem[];
	readonly itemIndex?: ReadonlyMap<string, number>;
	readonly error: string | null;
	readonly plan: TurnPlan | null;
	readonly childThreadIds: readonly string[];
	readonly turnStartedAtMs: number | null;
	readonly turnReview: EditReview | null;
	readonly consecutiveVerificationFailures: number;
	readonly lastTurnVerified: boolean;
	readonly lastOutcomeTurnId: string | null;
}

export type AdvisorStatus = "idle" | "reviewing" | "halted" | "disabled";

export interface AdvisorState {
	readonly name: string;
	readonly model: string;
	readonly status: AdvisorStatus;
	readonly notes: number;
}

export interface MailStatus {
	readonly runOnMail: boolean;
	readonly pending: number;
	readonly autoTurns: number;
	readonly heldReason: string;
}

export type AdvisorSummary =
	| { readonly kind: "loaded"; readonly advisors: readonly AdvisorState[] }
	| { readonly kind: "off" | "unavailable" | "unknown" };

export interface TreeTurn {
	readonly turnId: string;
	readonly parentTurnId: string | null;
	readonly preview: string;
	readonly active: boolean;
}

export type ReviewTarget =
	| { readonly type: "uncommittedChanges" }
	| { readonly type: "baseBranch"; readonly branch: string }
	| { readonly type: "commit"; readonly sha: string }
	| { readonly type: "custom"; readonly instructions: string };

export type AppNotification =
	| { readonly type: "threadStarted"; readonly thread: ThreadDetail }
	| {
			readonly type: "threadStatus";
			readonly threadId: string;
			readonly seq: number;
			readonly status: ThreadActivity;
			readonly activeFlags: readonly string[];
	  }
	| {
			readonly type: "threadName";
			readonly threadId: string;
			readonly name: string;
	  }
	| {
			readonly type: "turnStarted" | "turnCompleted";
			readonly threadId: string;
			readonly turn: TurnSnapshot;
	  }
	| {
			readonly type: "turnEffort";
			readonly threadId: string;
			readonly turnId: string;
			readonly pick: EffortPick;
	  }
	| {
			readonly type: "retryWait";
			readonly threadId: string;
			readonly turnId: string;
			readonly remainingMs: number;
	  }
	| {
			readonly type: "itemStarted" | "itemCompleted";
			readonly threadId: string;
			readonly turnId: string;
			readonly item: TranscriptItem;
	  }
	| {
			readonly type: "delta";
			readonly channel: "agent" | "reasoning" | "command";
			readonly threadId: string;
			readonly turnId: string;
			readonly itemId: string;
			readonly delta: string;
	  }
	| {
			readonly type: "error";
			readonly threadId: string;
			readonly turnId: string;
			readonly message: string;
			readonly willRetry: boolean;
	  }
	| {
			readonly type: "plan";
			readonly threadId: string;
			readonly turnId: string;
			readonly explanation: string | null;
			readonly steps: readonly PlanStep[];
	  }
	| { readonly type: "advisorNote"; readonly threadId: string }
	| {
			readonly type: "childSpawned";
			readonly threadId: string;
			readonly childId: string;
	  }
	| {
			readonly type: "toolJudged";
			readonly threadId: string;
			readonly turnId: string;
			readonly itemId: string;
			readonly review: EditReview;
	  }
	| {
			readonly type: "turnJudged";
			readonly threadId: string;
			readonly turnId: string;
			readonly review: EditReview;
	  }
	| {
			readonly type: "tokenUsage";
			readonly threadId: string;
			readonly turnId: string;
			readonly usage: TokenUsage;
	  }
	| {
			readonly type: "fileChangesUpdated";
			readonly threadId: string;
			readonly itemId: string;
			readonly changes: readonly FileChange[];
	  }
	| {
			readonly type: "requestResolved";
			readonly threadId: string;
			readonly requestId: RequestId;
			readonly resolution: string | null;
	  }
	| {
			readonly type: "threadWarning";
			readonly threadId: string;
			readonly message: string;
	  }
	| {
			readonly type: "requestWarning";
			readonly threadId: string;
			readonly requestId: RequestId;
			readonly field: string;
			readonly reason: string;
			readonly message: string;
	  }
	| {
			readonly type: "loginCompleted";
			readonly transactionId: string;
			readonly target: AuthTarget;
			readonly provider: string;
			readonly state: AuthState;
			readonly success: boolean;
			readonly error: string | null;
	  }
	| {
			readonly type: "topologyUpdated";
			readonly threadId: string;
			readonly topology: TopologyReadResult;
	  };

export type AuthTargetKind = "provider" | "mcp" | "reporter";

export interface AuthTarget {
	readonly kind: AuthTargetKind;
	readonly id?: string;
	readonly name?: string;
	readonly threadId?: string;
}

export type AuthFlowKind =
	| "apiKey"
	| "browserCallback"
	| "manualCode"
	| "deviceCode"
	| "cursorDeepLink";

export type AuthState =
	| "awaitingInput"
	| "waiting"
	| "exchanging"
	| "succeeded"
	| "failed"
	| "cancelled"
	| "expired";

export type AuthCancelStatus = "cancelled" | "completed" | "notFound";

export type AuthGroup = "signedIn" | "providers" | "runners";

export interface AuthSlotSummary {
	readonly id?: string;
	readonly index: number;
	readonly label: string;
	readonly kind?: string;
	readonly source?: string;
	readonly status?: string;
	readonly active?: boolean;
}

export interface LoginProvider {
	readonly id: string;
	readonly kind?: AuthTarget["kind"];
	readonly target?: AuthTarget;
	readonly displayName: string;
	readonly signedIn: boolean;
	readonly accountLabel: string | null;
	readonly flows: readonly AuthFlowKind[];
	readonly unavailableReason: string | null;
	readonly group?: AuthGroup;
	readonly order?: number;
	readonly aliases?: readonly string[];
	readonly slots?: readonly AuthSlotSummary[];
	readonly keyHint?: string;
}

export interface AuthChallenge {
	readonly kind: AuthFlowKind;
	readonly authorizationUrl: string | null;
	readonly verificationUrl: string | null;
	readonly userCode: string | null;
	readonly prompt: string | null;
	readonly expiresAt: string;
}

export interface AuthStatus {
	readonly transactionId: string;
	readonly target: AuthTarget;
	readonly state: AuthState;
	readonly challenge: AuthChallenge | null;
	readonly error: string | null;
	readonly expiresAt: string;
}

export interface LoginFlow {
	readonly provider: string;
	readonly method: AuthFlowKind;
	readonly transactionId: string | null;
	readonly authorizationUrl: string | null;
	readonly verificationUrl: string | null;
	readonly userCode: string | null;
	readonly prompt: string | null;
	readonly error: string | null;
	readonly pending: boolean;
}

export interface ModelOption {
	readonly id: string;
	readonly label: string;
	readonly description: string;
	readonly hidden: boolean;
	readonly efforts: readonly string[];
	readonly defaultEffort: string | null;
	readonly presets: readonly ModelPreset[];
	readonly inputModalities: readonly string[];
}

export type ModelPreset = "default" | "smol" | "slow";

export type SandboxMode = "read-only" | "workspace-write" | "off";

export type SandboxNetwork = "allow" | "deny";

export type SandboxOnUnavailable =
	| "adaptive"
	| "ask"
	| "prompt-each"
	| "allow"
	| "fail";

export type SandboxPolicyType =
	| "readOnly"
	| "workspaceWrite"
	| "dangerFullAccess";

export interface SandboxPolicy {
	readonly type: SandboxPolicyType;
	readonly writableRoots?: readonly string[];
	readonly networkAccess?: boolean;
}

export interface SandboxCapabilities {
	readonly backend: string;
	readonly available: boolean;
	readonly unavailableCause?: string;
	readonly modes?: readonly string[];
	readonly networkEnforcement: string;
	readonly networkDetail?: string;
	readonly socketIsolation?: string;
	readonly outerSandbox?: boolean;
	readonly outerSandboxReason?: string;
	readonly detail?: string;
}

export interface CapabilitiesReadResult {
	readonly sandbox: SandboxCapabilities | null;
}

export interface SandboxFallback {
	readonly cause: string;
	readonly choice: string | null;
}

export interface StatusInfo {
	readonly model: string;
	readonly approval: string;
	readonly sandbox: string;
	readonly effort: string | null;
	readonly sandboxFallback?: SandboxFallback | null;
}

export interface TokenBreakdown {
	readonly totalTokens: number;
	readonly inputTokens: number;
	readonly cachedInputTokens: number;
	readonly cacheWriteInputTokens: number;
	readonly outputTokens: number;
	readonly reasoningOutputTokens: number;
}

export interface TokenUsage {
	readonly last: TokenBreakdown;
	readonly total: TokenBreakdown;
	readonly contextWindow: number | null;
	readonly estimatedContextTokens: number | null;
}

export interface ThreadListResult {
	readonly threads: readonly ThreadSummary[];
	readonly nextCursor: string | null;
}

export interface EffortPick {
	readonly effort: string | null;
	readonly auto: boolean;
}

export interface ThreadStartResult {
	readonly cwd: string;
	readonly thread: ThreadDetail;
	readonly status: StatusInfo;
	readonly turnEffort: EffortPick | null;
	readonly usage: TokenUsage | null;
}

export interface TurnStartResult {
	readonly turn: TurnSnapshot;
}

export interface TurnSteerResult {
	readonly turnId: string;
}

export interface InitializeInfo {
	readonly userAgent: string;
	readonly platformFamily: string;
	readonly platformOs: string;
}

export interface CommandExecResult {
	readonly exitCode: number;
	readonly stdout: string;
	readonly stderr: string;
}

export interface KeywordDefinition {
	readonly word: string;
}

export interface KeywordMatch {
	readonly word: string;
	readonly byteRange: { readonly start: number; readonly end: number };
}

export interface FileMatch {
	readonly fileName: string;
	readonly path: string;
	readonly root: string;
}

export type ApprovalDecision =
	| "accept"
	| "acceptForSession"
	| "decline"
	| "cancel";

export interface ApprovalRequest {
	readonly id: RequestId;
	readonly method:
		| "item/commandExecution/requestApproval"
		| "item/fileChange/requestApproval";
	readonly threadId: string;
	readonly turnId: string;
	readonly itemId: string;
	readonly title: string;
	readonly detail: string;
	readonly reason: string | null;
	readonly escalated?: boolean;
}

export type SandboxQuestionKind = "sandbox_choice" | "sandbox_root_grant";

export type SandboxOptionId =
	| "accept"
	| "dangerously_accept"
	| "grant_once"
	| "grant_thread"
	| "deny";

export interface QuestionOption {
	readonly id?: SandboxOptionId | (string & {});
	readonly label: string;
	readonly description: string;
	readonly preview: string | null;
}

export interface QuestionItem {
	readonly id: string;
	readonly kind?: SandboxQuestionKind | (string & {});
	readonly header: string;
	readonly question: string;
	readonly options: readonly QuestionOption[];
	readonly multiSelect: boolean;
	readonly isOther: boolean;
}

export const QUESTION_METHOD = "item/tool/requestUserInput" as const;

export interface QuestionFact {
	readonly count: number;
	readonly resolution: string | null;
}

interface QuestionEnvelope {
	readonly id: RequestId;
	readonly method: typeof QUESTION_METHOD;
	readonly threadId: string;
	readonly turnId: string;
	readonly itemId: string;
}

export type QuestionInput =
	| "choice"
	| "boolean"
	| "text"
	| "textarea"
	| "date"
	| "number"
	| "range"
	| "email"
	| "url";

export interface StructuredQuestion extends QuestionItem {
	readonly input: QuestionInput;
	readonly context: string;
	readonly placeholder: string;
	readonly min: number | undefined;
	readonly max: number | undefined;
	readonly default: {
		readonly picks: readonly string[];
		readonly text: string;
	};
	readonly options: readonly (QuestionOption & { readonly id: string })[];
}

export interface StructuredQuestionRequest extends QuestionEnvelope {
	readonly expiresAt: number;
	readonly serverTime: number;
	readonly receivedAt: number;
	readonly questions: readonly StructuredQuestion[];
}

export type QuestionRequest =
	| StructuredQuestionRequest
	| (QuestionEnvelope & {
			readonly expiresAt?: never;
			readonly questions: readonly QuestionItem[];
	  });

export interface QuestionSelection {
	readonly picked: readonly string[];
	readonly other: string;
	readonly skipped?: boolean;
	readonly text?: string;
	readonly note?: string;
	readonly optionNotes?: Readonly<Record<string, string>>;
}

export interface QuestionCorrection {
	readonly field: string;
	readonly reason: string;
	readonly message: string;
}

export interface QuestionSubmission {
	readonly selections: readonly QuestionSelection[];
	readonly correction: QuestionCorrection | null;
}

export type ServerRequest = ApprovalRequest | QuestionRequest;

export interface RpcHandlers {
	readonly onNotification: (notification: AppNotification) => void;
	readonly onRequest: (request: ApprovalRequest) => void;
	readonly onQuestion: (request: QuestionRequest) => void;
	readonly onStateChange: (state: ConnectionState) => void;
	readonly onError: (message: string) => void;
}

export type NoticeTone = "error" | "warning" | "info";

export interface NoticeAction {
	readonly label: string;
	readonly run: () => void;
}

export interface Notice {
	readonly id: number;
	readonly tone: NoticeTone;
	readonly text: string;
	readonly actions: readonly NoticeAction[];
}

export interface WaitingElsewhere {
	readonly count: number;
	readonly threadId: string | null;
}

export interface PresetRoleSpec {
	readonly model: string;
	readonly effort?: string;
	readonly fallbacks?: readonly string[];
}

export type PresetScope = "thread" | "global";

export type PresetRole = "default" | "slow" | "smol" | "advisor";

export interface RoleOverrideState {
	readonly role: PresetRole | string;
	readonly model?: string;
	readonly effort?: string;
	readonly inherited: boolean;
	readonly scope?: PresetScope;
}

export interface PresetItem {
	readonly name: string;
	readonly default: string;
	readonly slow: string;
	readonly smol: string;
	readonly advisor?: string;
	readonly active: boolean;
	readonly builtin: boolean;
	readonly roles?: Readonly<Record<string, PresetRoleSpec>>;
}

export interface PresetListResult {
	readonly active: string;
	readonly presets: readonly PresetItem[];
	readonly scope?: PresetScope;
	readonly globalActive?: string;
	readonly threadPreset?: string;
	readonly presetInherited?: boolean;
	readonly advisor?: string;
	readonly roles?: Readonly<Record<string, RoleOverrideState>>;
}

export interface RoleSetResult {
	readonly scope: PresetScope;
	readonly threadId?: string;
	readonly role: PresetRole | string;
	readonly model?: string;
	readonly effort?: string;
	readonly inherited: boolean;
	readonly active?: string;
	readonly roles?: Readonly<Record<string, RoleOverrideState>>;
}

export type QuotaKind = "windows" | "balance" | "localOnly" | "unavailable";

export interface QuotaWindow {
	readonly id?: string;
	readonly label: string;
	readonly usedPct?: number;
	readonly hasUsedPct?: boolean;
	readonly used?: number;
	readonly limit?: number;
	readonly remaining?: number;
	readonly unit?: string;
	readonly resetsAt?: string;
	readonly exhausted?: boolean;
}

export interface QuotaBalance {
	readonly amount: number;
	readonly used?: number;
	readonly limit?: number;
	readonly hasLimit?: boolean;
	readonly currency?: string;
	readonly unit?: string;
	readonly formatted?: string;
}

export interface ProviderQuotaSnapshot {
	readonly provider: string;
	readonly account?: string;
	readonly kind?: QuotaKind;
	readonly status: string;
	readonly plan?: string;
	readonly usedPct: number;
	readonly remaining?: string;
	readonly resetsAt?: string;
	readonly cachedAt?: string;
	readonly windows?: readonly QuotaWindow[];
	readonly balance?: QuotaBalance;
}

export interface ModelSpendRow {
	readonly provider: string;
	readonly model: string;
	readonly inputTokens: number;
	readonly outputTokens: number;
	readonly cachedTokens: number;
	readonly costUsd: string;
}

export interface UsageReadResult {
	readonly reservePct: number;
	readonly totalCostUsd: string;
	readonly threadCostUsd: string;
	readonly models: readonly ModelSpendRow[];
	readonly quotas: readonly ProviderQuotaSnapshot[];
}

export interface FlowCaller {
	readonly path: string;
	readonly line: number;
	readonly symbol: string;
	readonly updated: boolean;
	readonly snippet: string;
}

export interface FlowQueryResult {
	readonly symbols: readonly string[];
	readonly updated: readonly FlowCaller[];
	readonly untouched: readonly FlowCaller[];
}

export interface SymbolMatch {
	readonly name: string;
	readonly kind: string;
	readonly path: string;
	readonly line: number;
	readonly endLine: number;
}

export interface BtwAskResult {
	readonly answer: string;
	readonly model?: string;
}

export interface UndoFileEntry {
	readonly path: string;
	readonly restoredSha: string;
}

export interface UndoFilesResult {
	readonly turnId: string;
	readonly files: readonly UndoFileEntry[];
}

export interface HandoffResult {
	readonly newThreadId: string;
	readonly brief: string;
}

export interface TopologyNode {
	readonly id: string;
	readonly label: string;
	readonly role?: string;
	readonly model?: string;
	readonly state: string;
	readonly needs?: readonly string[];
	readonly writes?: readonly string[];
	readonly summary?: string;
	readonly durationMs?: number;
}

export interface TopologyEdge {
	readonly from: string;
	readonly to: string;
	readonly kind: string;
}

export interface TopologyReadResult {
	readonly recipe?: string;
	readonly activeCount: number;
	readonly doneCount: number;
	readonly failedCount: number;
	readonly d2Source: string;
	readonly nodes: readonly TopologyNode[];
	readonly edges: readonly TopologyEdge[];
}

export type RecipeRunStatus = "started" | "running" | "completed" | "failed";

export interface RecipeRunResult {
	readonly runId: string;
	readonly threadId: string;
	readonly target: string;
	readonly status: RecipeRunStatus;
}

export interface ThreadExportResult {
	readonly content: string;
	readonly filename: string;
}

export interface BugBundleResult {
	readonly bundlePath: string;
	readonly issueUrl?: string;
	readonly redactedCount: number;
}

export interface LSPLocation {
	readonly path: string;
	readonly line: number;
	readonly col: number;
	readonly text?: string;
}

export interface LSPQueryResult {
	readonly available: boolean;
	readonly hover?: string;
	readonly locations?: readonly LSPLocation[];
	readonly diagnostics?: readonly string[];
}

export interface McpToolInfo {
	readonly name: string;
	readonly description: string;
}

export interface McpServerRuntime {
	readonly name: string;
	readonly source: string;
	readonly authStatus: string;
	readonly tools: readonly McpToolInfo[];
	readonly runtimeStatus: string;
	readonly toolsError?: string;
}

export interface McpStatusListResult {
	readonly data: readonly McpServerRuntime[];
	readonly nextCursor: string | null;
	readonly configVersion: string | null;
}

export interface McpConfigEntry {
	readonly name: string;
	readonly source: string;
	readonly editable: boolean;
	readonly effective: boolean;
	readonly kind: string;
	readonly target: string;
}

export interface McpConfigInventory {
	readonly version: string;
	readonly servers: readonly McpConfigEntry[];
	readonly trustedWorkspace: boolean;
}

export interface McpConfigWriteResult {
	readonly version: string;
	readonly restartRequiredServers: readonly string[];
}
