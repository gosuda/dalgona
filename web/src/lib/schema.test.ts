import Ajv, { type ValidateFunction } from "ajv";
import { describe, expect, it } from "vitest";
import { parseQuestionRequest } from "./question.js";
import type { JsonValue } from "./types.js";
import {
	parseAdvisorStatusResponse,
	parseApprovalRequest,
	parseAuthCancelResponse,
	parseAuthLogoutResponse,
	parseAuthStatusResponse,
	parseCommandExecResponse,
	parseConfigReadResponse,
	parseFuzzyFileSearchResponse,
	parseInitializeResponse,
	parseKeywordMatches,
	parseKeywordsResponse,
	parseLoginProvidersResponse,
	parseMailStatusResponse,
	parseModelListResponse,
	parseNotification,
	parseOutputReadResponse,
	parseSettingsReadResponse,
	parseThreadListResponse,
	parseThreadReadResponse,
	parseThreadSearchResponse,
	parseThreadStartResponse,
	parseThreadTreeResponse,
	parseTurnStartResponse,
	parseTurnSteerResponse,
} from "./validation.js";

interface Rows {
	readonly required?: readonly string[];
}

interface Schema {
	readonly title?: string;
	readonly required?: readonly string[];
	readonly items?: Rows;
	readonly properties?: Readonly<Record<string, { readonly items?: Rows }>>;
	readonly oneOf?: readonly Rows[];
}

type JsonObject = { readonly [key: string]: JsonValue };

const codexSchemas = Object.values(
	import.meta.glob(
		"../../../internal/dal/rpc/testdata/codex-schema/**/*.json",
		{
			eager: true,
			import: "default",
		},
	),
) as Schema[];

const dalgonaSchemas = Object.values(
	import.meta.glob("../../../internal/dal/rpc/testdata/dalgona-schema/*.json", {
		eager: true,
		import: "default",
	}),
) as Schema[];

const ajv = new Ajv({ strict: false, validateFormats: false });
const validators = new Map<string, ValidateFunction>();

function schemaTitled(schemas: readonly Schema[], title: string): Schema {
	const matches = schemas.filter((schema) => schema.title === title);
	const [only] = matches;
	if (matches.length !== 1 || only === undefined) {
		throw new Error(
			`expected one schema titled ${title}, found ${matches.length}`,
		);
	}
	return only;
}

function validatorFor(
	schemas: readonly Schema[],
	title: string,
): ValidateFunction {
	const cached = validators.get(title);
	if (cached !== undefined) {
		return cached;
	}
	const validate = ajv.compile(schemaTitled(schemas, title));
	validators.set(title, validate);
	return validate;
}

function without(fixture: JsonObject, key: string): JsonObject {
	return Object.fromEntries(
		Object.entries(fixture).filter(([name]) => name !== key),
	);
}

function thrownBy(run: () => unknown): Error | null {
	try {
		run();
		return null;
	} catch (error) {
		return error instanceof Error ? error : new Error(String(error));
	}
}

const thread = {
	cliVersion: "0.1.0",
	createdAt: 1,
	cwd: "/work",
	ephemeral: false,
	id: "thread-1",
	modelProvider: "openai",
	preview: "hello",
	projectId: "project-1",
	sessionId: "session-1",
	source: "cli",
	status: { type: "idle" },
	turns: [],
	updatedAt: 2,
};

const turn = { id: "turn-1", items: [], status: "completed" };

const agentItem = { id: "item-1", text: "hi", type: "agentMessage" };

const sandbox = {
	type: "workspaceWrite",
	writableRoots: [],
	networkAccess: false,
	excludeTmpdirEnvVar: false,
	excludeSlashTmp: false,
};

const model = {
	defaultReasoningEffort: "medium",
	description: "A model",
	displayName: "GPT",
	hidden: false,
	id: "gpt-test",
	inputModalities: ["text", "image"],
	isDefault: true,
	model: "gpt-test",
	supportedReasoningEfforts: [],
};

const threadResponse = {
	approvalPolicy: "never",
	approvalsReviewer: "user",
	cwd: "/work",
	model: "gpt-test",
	modelProvider: "openai",
	sandbox,
	thread,
};

type Kind = "notification" | "question" | "request" | "response";

interface CodexCase {
	readonly kind: Kind;
	readonly title: string;
	readonly fixture: JsonObject;
	readonly parse: (value: JsonValue) => object | null;
}

function notification(
	method: string,
	title: string,
	fixture: JsonObject,
): CodexCase {
	return {
		kind: "notification",
		title,
		fixture,
		parse: (params) => parseNotification({ method, params }),
	};
}

function request(
	method: string,
	title: string,
	fixture: JsonObject,
): CodexCase {
	return {
		kind: "request",
		title,
		fixture,
		parse: (params) => parseApprovalRequest(method, "req-1", params),
	};
}

function response(
	title: string,
	fixture: JsonObject,
	parse: (value: JsonValue) => object | null,
): CodexCase {
	return { kind: "response", title, fixture, parse };
}

const codexCases: readonly CodexCase[] = [
	notification("thread/started", "ThreadStartedNotification", { thread }),
	notification("thread/status/changed", "ThreadStatusChangedNotification", {
		status: { type: "idle" },
		threadId: "thread-1",
	}),
	notification("thread/name/updated", "ThreadNameUpdatedNotification", {
		threadId: "thread-1",
		threadName: "Plan",
	}),
	notification("turn/started", "TurnStartedNotification", {
		threadId: "thread-1",
		turn,
	}),
	notification("turn/completed", "TurnCompletedNotification", {
		threadId: "thread-1",
		turn,
	}),
	notification("item/started", "ItemStartedNotification", {
		item: agentItem,
		startedAtMs: 1,
		threadId: "thread-1",
		turnId: "turn-1",
	}),
	notification("item/completed", "ItemCompletedNotification", {
		completedAtMs: 2,
		item: agentItem,
		threadId: "thread-1",
		turnId: "turn-1",
	}),
	notification("item/agentMessage/delta", "AgentMessageDeltaNotification", {
		delta: "hi",
		itemId: "item-1",
		threadId: "thread-1",
		turnId: "turn-1",
	}),
	notification("item/reasoning/textDelta", "ReasoningTextDeltaNotification", {
		contentIndex: 0,
		delta: "think",
		itemId: "item-2",
		threadId: "thread-1",
		turnId: "turn-1",
	}),
	notification(
		"item/commandExecution/outputDelta",
		"CommandExecutionOutputDeltaNotification",
		{
			delta: "ok\n",
			itemId: "item-3",
			threadId: "thread-1",
			turnId: "turn-1",
		},
	),
	notification("error", "ErrorNotification", {
		error: { message: "boom" },
		threadId: "thread-1",
		turnId: "turn-1",
		willRetry: false,
	}),
	notification("turn/plan/updated", "TurnPlanUpdatedNotification", {
		explanation: null,
		plan: [{ status: "completed", step: "read" }],
		threadId: "thread-1",
		turnId: "turn-1",
	}),
	notification(
		"thread/tokenUsage/updated",
		"ThreadTokenUsageUpdatedNotification",
		{
			threadId: "thread-1",
			turnId: "turn-1",
			tokenUsage: {
				last: {
					totalTokens: 8,
					inputTokens: 5,
					cachedInputTokens: 0,
					cacheWriteInputTokens: 0,
					outputTokens: 3,
					reasoningOutputTokens: 0,
				},
				total: {
					totalTokens: 8,
					inputTokens: 5,
					cachedInputTokens: 0,
					cacheWriteInputTokens: 0,
					outputTokens: 3,
					reasoningOutputTokens: 0,
				},
				modelContextWindow: 200000,
				estimatedContextTokens: 2179,
			},
		},
	),
	notification("serverRequest/resolved", "ServerRequestResolvedNotification", {
		requestId: "req-1",
		threadId: "thread-1",
	}),
	notification("warning", "WarningNotification", {
		message: "invalid text: answers.q1.answers[0]: text_too_large",
		threadId: "thread-1",
		requestId: "req-1",
		reason: "text_too_large",
		field: "answers.q1.answers[0]",
	}),
	request(
		"item/commandExecution/requestApproval",
		"CommandExecutionRequestApprovalParams",
		{
			command: "ls",
			itemId: "item-4",
			startedAtMs: 3,
			threadId: "thread-1",
			turnId: "turn-1",
		},
	),
	request(
		"item/fileChange/requestApproval",
		"FileChangeRequestApprovalParams",
		{
			grantRoot: "/work",
			itemId: "item-5",
			startedAtMs: 4,
			threadId: "thread-1",
			turnId: "turn-1",
		},
	),
	{
		kind: "question",
		title: "ToolRequestUserInputParams",
		fixture: {
			isBlocking: true,
			itemId: "item-6",
			questions: [
				{
					header: "Database",
					id: "q1",
					isOther: false,
					options: [{ description: "Relational", label: "Postgres" }],
					question: "Which database?",
				},
			],
			threadId: "thread-1",
			turnId: "turn-1",
		},
		parse: (params) => parseQuestionRequest("req-1", params),
	},
	response(
		"InitializeResponse",
		{
			codexHome: "/home/dev/.codex",
			platformFamily: "unix",
			platformOs: "linux",
			userAgent: "dalgona/0.1.0",
		},
		parseInitializeResponse,
	),
	response(
		"ThreadListResponse",
		{ data: [], nextCursor: null },
		parseThreadListResponse,
	),
	response("ThreadStartResponse", threadResponse, parseThreadStartResponse),
	response("ThreadResumeResponse", threadResponse, parseThreadStartResponse),
	response("ThreadReadResponse", { thread }, parseThreadReadResponse),
	response("TurnStartResponse", { turn }, parseTurnStartResponse),
	response("TurnSteerResponse", { turnId: "turn-1" }, parseTurnSteerResponse),
	response("ModelListResponse", { data: [model] }, parseModelListResponse),
	response(
		"ConfigReadResponse",
		{ config: {}, origins: {} },
		parseConfigReadResponse,
	),
	response(
		"FuzzyFileSearchResponse",
		{
			files: [
				{
					file_name: "model.go",
					indices: null,
					match_type: "file",
					path: "pkg/model.go",
					root: "/work",
					score: 42,
				},
			],
		},
		parseFuzzyFileSearchResponse,
	),
	response(
		"CommandExecResponse",
		{ exitCode: 0, stderr: "", stdout: "hi\n" },
		parseCommandExecResponse,
	),
];

const helloThread = {
	summary: {
		id: "thread-1",
		title: "hello",
		preview: "hello",
		status: "idle",
		activeFlags: [],
		updatedAt: 2,
		model: null,
		cwd: "/work",
	},
	turns: [],
};

const completedTurn = {
	id: "turn-1",
	status: "completed",
	items: [],
	error: null,
	startedAtMs: null,
};

const agentMessage = {
	id: "item-1",
	kind: "agentMessage",
	text: "hi",
};

const threadStartValue = {
	cwd: "/work",
	thread: helloThread,
	status: {
		model: "gpt-test",
		approval: "yolo",
		sandbox: "workspace-write",
		effort: null,
	},
	usage: null,
};

const expectedParsed: Readonly<Record<string, JsonValue>> = {
	ThreadStartedNotification: { type: "threadStarted", thread: helloThread },
	ThreadStatusChangedNotification: {
		type: "threadStatus",
		threadId: "thread-1",
		seq: 0,
		status: "idle",
		activeFlags: [],
	},
	ThreadNameUpdatedNotification: {
		type: "threadName",
		threadId: "thread-1",
		name: "Plan",
	},
	TurnStartedNotification: {
		type: "turnStarted",
		threadId: "thread-1",
		turn: completedTurn,
	},
	TurnCompletedNotification: {
		type: "turnCompleted",
		threadId: "thread-1",
		turn: completedTurn,
	},
	ItemStartedNotification: {
		type: "itemStarted",
		threadId: "thread-1",
		turnId: "turn-1",
		item: { ...agentMessage, complete: false },
	},
	ItemCompletedNotification: {
		type: "itemCompleted",
		threadId: "thread-1",
		turnId: "turn-1",
		item: { ...agentMessage, complete: true },
	},
	AgentMessageDeltaNotification: {
		type: "delta",
		channel: "agent",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-1",
		delta: "hi",
	},
	ReasoningTextDeltaNotification: {
		type: "delta",
		channel: "reasoning",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-2",
		delta: "think",
	},
	CommandExecutionOutputDeltaNotification: {
		type: "delta",
		channel: "command",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-3",
		delta: "ok\n",
	},
	ErrorNotification: {
		type: "error",
		threadId: "thread-1",
		turnId: "turn-1",
		message: "boom",
		willRetry: false,
	},
	TurnPlanUpdatedNotification: {
		type: "plan",
		threadId: "thread-1",
		turnId: "turn-1",
		explanation: null,
		steps: [{ step: "read", status: "completed" }],
	},
	ServerRequestResolvedNotification: {
		type: "requestResolved",
		requestId: "req-1",
		resolution: null,
	},
	WarningNotification: {
		type: "requestWarning",
		threadId: "thread-1",
		requestId: "req-1",
		field: "answers.q1.answers[0]",
		reason: "text_too_large",
		message: "invalid text: answers.q1.answers[0]: text_too_large",
	},
	CommandExecutionRequestApprovalParams: {
		id: "req-1",
		method: "item/commandExecution/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-4",
		title: "Run command?",
		detail: "ls",
		reason: null,
	},
	FileChangeRequestApprovalParams: {
		id: "req-1",
		method: "item/fileChange/requestApproval",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-5",
		title: "Apply file changes?",
		detail: "",
		reason: null,
	},
	ToolRequestUserInputParams: {
		id: "req-1",
		method: "item/tool/requestUserInput",
		threadId: "thread-1",
		turnId: "turn-1",
		itemId: "item-6",
		questions: [
			{
				id: "q1",
				header: "Database",
				question: "Which database?",
				options: [
					{ label: "Postgres", description: "Relational", preview: null },
				],
				multiSelect: false,
				isOther: false,
			},
		],
	},
	InitializeResponse: {
		userAgent: "dalgona/0.1.0",
		platformFamily: "unix",
		platformOs: "linux",
	},
	ThreadListResponse: { threads: [], nextCursor: null },
	ThreadStartResponse: threadStartValue,
	ThreadResumeResponse: threadStartValue,
	ThreadReadResponse: helloThread,
	FuzzyFileSearchResponse: [
		{ fileName: "model.go", path: "pkg/model.go", root: "/work" },
	],
	TurnStartResponse: { turn: completedTurn },
	TurnSteerResponse: { turnId: "turn-1" },
	ThreadTokenUsageUpdatedNotification: {
		type: "tokenUsage",
		threadId: "thread-1",
		turnId: "turn-1",
		usage: {
			last: {
				totalTokens: 8,
				inputTokens: 5,
				cachedInputTokens: 0,
				cacheWriteInputTokens: 0,
				outputTokens: 3,
				reasoningOutputTokens: 0,
			},
			total: {
				totalTokens: 8,
				inputTokens: 5,
				cachedInputTokens: 0,
				cacheWriteInputTokens: 0,
				outputTokens: 3,
				reasoningOutputTokens: 0,
			},
			contextWindow: 200000,
			estimatedContextTokens: 2179,
		},
	},
	ModelListResponse: [
		{
			id: "gpt-test",
			label: "GPT",
			description: "A model",
			hidden: false,
			efforts: [],
			defaultEffort: "medium",
			presets: [],
			inputModalities: ["text", "image"],
		},
	],
	ConfigReadResponse: {
		model: "",
		approval: "auto",
		sandbox: "read-only",
		effort: null,
	},
	CommandExecResponse: { exitCode: 0, stderr: "", stdout: "hi\n" },
};

describe("codex schema conformance", () => {
	it("every fixture is a valid Codex payload", () => {
		for (const testCase of codexCases) {
			const validate = validatorFor(codexSchemas, testCase.title);
			expect(validate(testCase.fixture), testCase.title).toBe(true);
		}
	}, 30_000);

	it("each parser returns the stated value for its valid fixture", () => {
		for (const testCase of codexCases) {
			expect(testCase.title in expectedParsed, testCase.title).toBe(true);
			expect(testCase.parse(testCase.fixture), testCase.title).toEqual(
				expectedParsed[testCase.title],
			);
		}
	});

	it("each parser rejects a payload missing a required member", () => {
		for (const testCase of codexCases) {
			const validate = validatorFor(codexSchemas, testCase.title);
			const required =
				schemaTitled(codexSchemas, testCase.title).required ?? [];
			expect(required.length, testCase.title).toBeGreaterThan(0);
			for (const key of required) {
				const payload = without(testCase.fixture, key);
				const label = `${testCase.title} without ${key}`;
				expect(validate(payload), label).toBe(false);
				if (testCase.kind === "notification" || testCase.kind === "question") {
					expect(testCase.parse(payload), label).toBeNull();
				} else {
					expect(
						thrownBy(() => testCase.parse(payload)),
						label,
					).toMatchObject({
						name: "InvalidPayload",
					});
				}
			}
		}
	});
});

const advisorNote = {
	advisor: "advisor",
	delivery: "steer",
	note: "stop and run the tests",
	severity: "blocker",
	threadId: "thread-1",
};

const childSpawned = { childId: "child-1", cwd: "/work", threadId: "thread-1" };

const advisorStatus: JsonValue = [
	{
		model: "gpt-test",
		name: "advisor",
		notes: 0,
		status: "idle",
		usage: { inputTokens: 0, outputTokens: 0 },
	},
];

const keywords: JsonValue = [{ hue: [0, 330], word: "ultrathink" }];

const mailStatus = {
	autoTurns: 1,
	heldReason: "Mail held: turn interrupted; send a message to continue",
	pending: 2,
	runOnMail: true,
};

describe("dalgona schema conformance", () => {
	const dalgonaFixtures: readonly {
		readonly title: string;
		readonly fixture: JsonValue;
	}[] = [
		{ fixture: advisorNote, title: "dalgona/advisor/note" },
		{
			fixture: { threadId: "thread-1" },
			title: "dalgona/advisor/reset params",
		},
		{ fixture: {}, title: "dalgona/advisor/reset result" },
		{
			fixture: { enabled: true, threadId: "thread-1" },
			title: "dalgona/advisor/set params",
		},
		{ fixture: {}, title: "dalgona/advisor/set result" },
		{
			fixture: { threadId: "thread-1" },
			title: "dalgona/advisor/status params",
		},
		{ fixture: advisorStatus, title: "dalgona/advisor/status result" },
		{ fixture: {}, title: "dalgona/keywords/list params" },
		{
			fixture: { runOnMail: true, threadId: "thread-1" },
			title: "dalgona/mail/set params",
		},
		{ fixture: mailStatus, title: "dalgona/mail/set result" },
		{
			fixture: { threadId: "thread-1" },
			title: "dalgona/mail/status params",
		},
		{ fixture: mailStatus, title: "dalgona/mail/status result" },
		{ fixture: keywords, title: "dalgona/keywords/list result" },
		{
			fixture: { remainingMs: 1000, threadId: "thread-1", turnId: "turn-1" },
			title: "dalgona/retry/wait",
		},
		{ fixture: childSpawned, title: "dalgona/thread/childSpawned" },
		{
			fixture: { threadId: "thread-1", turnId: "turn-1" },
			title: "dalgona/thread/leaf/set params",
		},
		{ fixture: {}, title: "dalgona/thread/leaf/set result" },
		{ fixture: { threadId: "thread-1" }, title: "dalgona/thread/tree params" },
		{
			fixture: {
				turns: [
					{
						turnId: "turn-1",
						parentTurnId: null,
						preview: "first prompt",
						active: true,
					},
				],
			},
			title: "dalgona/thread/tree result",
		},
		{ fixture: {}, title: "dalgona/auth/providers params" },
		{
			fixture: {
				target: { kind: "provider", id: "openai" },
				flow: "apiKey",
				operationId: "01961f34-8d0f-7a2b-8c3d-1234567890ab",
			},
			title: "dalgona/auth/start params",
		},
		{
			fixture: {
				transactionId: "tx-1",
				response: { kind: "apiKey", value: "sk-test" },
				operationId: "01961f34-8d0f-7a2b-8c3d-1234567890ac",
			},
			title: "dalgona/auth/submit params",
		},
		{
			fixture: { transactionId: "tx-1" },
			title: "dalgona/auth/status params",
		},
		{
			fixture: { transactionId: "tx-1" },
			title: "dalgona/auth/cancel params",
		},
		{
			fixture: {
				target: { kind: "provider", id: "openai" },
				operationId: "01961f34-8d0f-7a2b-8c3d-1234567890ad",
			},
			title: "dalgona/auth/logout params",
		},
	];

	it("validates each dalgona fixture against its schema", () => {
		for (const { title, fixture } of dalgonaFixtures) {
			const validate = validatorFor(dalgonaSchemas, title);
			expect(validate(fixture), title).toBe(true);
		}
	});

	const judged = {
		by: "gpt-test",
		paths: ["a.go"],
		summary: "ok",
		threadId: "thread-1",
		turnId: "turn-1",
		verdict: "clean",
	};

	const notices: readonly {
		readonly title: string;
		readonly fixture: JsonObject;
		readonly parsed: JsonValue;
	}[] = [
		{
			title: "dalgona/advisor/note",
			fixture: advisorNote,
			parsed: { type: "advisorNote", threadId: "thread-1" },
		},
		{
			title: "dalgona/thread/childSpawned",
			fixture: childSpawned,
			parsed: {
				type: "childSpawned",
				threadId: "thread-1",
				childId: "child-1",
			},
		},
		{
			title: "dalgona/retry/wait",
			fixture: { remainingMs: 1000, threadId: "thread-1", turnId: "turn-1" },
			parsed: {
				type: "retryWait",
				threadId: "thread-1",
				turnId: "turn-1",
				remainingMs: 1000,
			},
		},
		{
			title: "dalgona/tool/judged",
			fixture: { ...judged, itemId: "item-1" },
			parsed: {
				type: "toolJudged",
				threadId: "thread-1",
				turnId: "turn-1",
				itemId: "item-1",
				review: { verdict: "clean", summary: "ok", by: "gpt-test" },
			},
		},
		{
			title: "dalgona/turn/judged",
			fixture: judged,
			parsed: {
				type: "turnJudged",
				threadId: "thread-1",
				turnId: "turn-1",
				review: { verdict: "clean", summary: "ok", by: "gpt-test" },
			},
		},
		{
			title: "dalgona/auth/completed",
			fixture: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "openai" },
				provider: "openai",
				state: "failed",
				success: false,
				error: "openai did not accept the API key; it was not saved",
			},
			parsed: {
				type: "loginCompleted",
				transactionId: "tx-1",
				target: { kind: "provider", id: "openai" },
				provider: "openai",
				state: "failed",
				success: false,
				error: "openai did not accept the API key; it was not saved",
			},
		},
	];

	it("parses each dalgona notification and rejects one missing a required member", () => {
		for (const { title, fixture, parsed } of notices) {
			expect(validatorFor(dalgonaSchemas, title)(fixture), title).toBe(true);
			expect(
				parseNotification({ method: title, params: fixture }),
				title,
			).toEqual(parsed);
			const required = schemaTitled(dalgonaSchemas, title).required ?? [];
			expect(required.length, title).toBeGreaterThan(0);
			for (const key of required) {
				expect(
					parseNotification({ method: title, params: without(fixture, key) }),
					`${title} without ${key}`,
				).toBeNull();
			}
		}
	});

	it("rejects non-terminal states and empty identifiers in dalgona/auth/completed", () => {
		const valid: JsonObject = {
			transactionId: "tx-1",
			target: { kind: "provider", id: "openai" },
			provider: "openai",
			state: "succeeded",
			success: true,
		};
		const invalid: readonly JsonObject[] = [
			{ ...valid, state: "awaitingInput" },
			{ ...valid, state: "waiting" },
			{ ...valid, state: "exchanging" },
			{ ...valid, transactionId: "" },
			{ ...valid, provider: "" },
		];
		const validate = validatorFor(dalgonaSchemas, "dalgona/auth/completed");
		for (const params of invalid) {
			expect(validate(params), JSON.stringify(params)).toBe(false);
			expect(
				parseNotification({ method: "dalgona/auth/completed", params }),
				JSON.stringify(params),
			).toBeNull();
		}
	});

	const results: readonly {
		readonly title: string;
		readonly rows: string | null;
		readonly fixture: JsonValue;
		readonly parse: (value: JsonValue) => unknown;
		readonly parsed: JsonValue;
	}[] = [
		{
			title: "dalgona/advisor/status result",
			rows: null,
			fixture: advisorStatus,
			parse: parseAdvisorStatusResponse,
			parsed: [
				{ name: "advisor", model: "gpt-test", status: "idle", notes: 0 },
			],
		},
		{
			title: "dalgona/mail/status result",
			rows: null,
			fixture: mailStatus,
			parse: parseMailStatusResponse,
			parsed: mailStatus,
		},
		{
			title: "dalgona/keywords/list result",
			rows: null,
			fixture: keywords,
			parse: parseKeywordsResponse,
			parsed: [{ word: "ultrathink" }],
		},
		{
			title: "dalgona/keywords/match result",
			rows: "matches",
			fixture: {
				matches: [
					{
						word: "ultrathink",
						byteRange: { start: 0, end: 10 },
						hue: [0, 330],
						summary: "think harder",
					},
				],
			},
			parse: parseKeywordMatches,
			parsed: [{ word: "ultrathink", byteRange: { start: 0, end: 10 } }],
		},
		{
			title: "dalgona/settings/read result",
			rows: "settings",
			fixture: {
				settings: [
					{
						key: "theme",
						value: "dark",
						defaultValue: "light",
						options: ["light", "dark"],
					},
				],
			},
			parse: parseSettingsReadResponse,
			parsed: [{ key: "theme", value: "dark" }],
		},
		{
			title: "dalgona/item/output/read result",
			rows: null,
			fixture: { text: "ok", offset: 0, next: 2, total: 2 },
			parse: parseOutputReadResponse,
			parsed: { text: "ok", offset: 0, next: 2, total: 2 },
		},
		{
			title: "dalgona/thread/search result",
			rows: "data",
			fixture: {
				data: [
					{
						threadId: "thread-1",
						name: "Plan",
						preview: "hello",
						cwd: "/work",
						updatedAt: 2,
						seq: 1,
						kind: "user",
						snippet: "hello",
						matches: 1,
					},
				],
			},
			parse: parseThreadSearchResponse,
			parsed: [
				{
					threadId: "thread-1",
					name: "Plan",
					preview: "hello",
					snippet: "hello",
					matches: 1,
				},
			],
		},
		{
			title: "dalgona/thread/tree result",
			rows: "turns",
			fixture: {
				turns: [
					{
						turnId: "turn-1",
						parentTurnId: null,
						preview: "first prompt",
						active: true,
					},
				],
			},
			parse: parseThreadTreeResponse,
			parsed: [
				{
					turnId: "turn-1",
					parentTurnId: null,
					preview: "first prompt",
					active: true,
				},
			],
		},
		{
			title: "dalgona/auth/providers result",
			rows: "targets",
			fixture: {
				targets: [
					{
						target: { kind: "provider", id: "openai" },
						displayName: "OpenAI",
						signedIn: false,
						flows: ["apiKey"],
					},
				],
			},
			parse: parseLoginProvidersResponse,
			parsed: [
				{
					id: "openai",
					displayName: "OpenAI",
					signedIn: false,
					accountLabel: null,
					flows: ["apiKey"],
					unavailableReason: null,
				},
			],
		},
		{
			title: "dalgona/auth/start result",
			rows: null,
			fixture: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "chatgpt" },
				state: "waiting",
				challenge: {
					kind: "deviceCode",
					verificationUrl: "https://auth.test/d",
					userCode: "ABCD-1234",
					expiresAt: "2027-01-15T08:00:00.000Z",
				},
				expiresAt: "2027-01-15T08:01:00.000Z",
			},
			parse: parseAuthStatusResponse,
			parsed: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "chatgpt" },
				state: "waiting",
				challenge: {
					kind: "deviceCode",
					authorizationUrl: null,
					verificationUrl: "https://auth.test/d",
					userCode: "ABCD-1234",
					prompt: null,
					expiresAt: "2027-01-15T08:00:00.000Z",
				},
				error: null,
				expiresAt: "2027-01-15T08:01:00.000Z",
			},
		},
		{
			title: "dalgona/auth/submit result",
			rows: null,
			fixture: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "openai" },
				state: "succeeded",
				expiresAt: "2027-01-15T08:01:00.000Z",
			},
			parse: parseAuthStatusResponse,
			parsed: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "openai" },
				state: "succeeded",
				challenge: null,
				error: null,
				expiresAt: "2027-01-15T08:01:00.000Z",
			},
		},
		{
			title: "dalgona/auth/status result",
			rows: null,
			fixture: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "openai" },
				state: "awaitingInput",
				expiresAt: "2027-01-15T08:01:00.000Z",
			},
			parse: parseAuthStatusResponse,
			parsed: {
				transactionId: "tx-1",
				target: { kind: "provider", id: "openai" },
				state: "awaitingInput",
				challenge: null,
				error: null,
				expiresAt: "2027-01-15T08:01:00.000Z",
			},
		},
		{
			title: "dalgona/auth/cancel result",
			rows: null,
			fixture: { status: "cancelled" },
			parse: parseAuthCancelResponse,
			parsed: "cancelled",
		},
		{
			title: "dalgona/auth/logout result",
			rows: null,
			fixture: { signedIn: false },
			parse: parseAuthLogoutResponse,
			parsed: false,
		},
	];

	function firstRow(list: JsonValue | undefined, title: string): JsonObject {
		const row = Array.isArray(list) ? list[0] : undefined;
		if (row === undefined || row === null || typeof row !== "object") {
			throw new Error(`${title} fixture holds no row`);
		}
		return row as JsonObject;
	}

	it("each dalgona result parser returns the stated value and rejects a missing required member", () => {
		for (const { title, rows, fixture, parse, parsed } of results) {
			expect(validatorFor(dalgonaSchemas, title)(fixture), title).toBe(true);
			expect(parse(fixture), title).toEqual(parsed);
			const schema = schemaTitled(dalgonaSchemas, title);
			const body = Array.isArray(fixture) ? null : (fixture as JsonObject);
			const outer = schema.required ?? [];
			const inner =
				(rows === null ? schema.items : schema.properties?.[rows]?.items)
					?.required ?? [];
			expect(outer.length + inner.length, title).toBeGreaterThan(0);
			expect(outer.length > 0, title).toBe(body !== null);
			expect(inner.length > 0, title).toBe(rows !== null || body === null);
			for (const key of outer) {
				if (body === null) throw new Error(`${title} fixture is a list`);
				expect(
					thrownBy(() => parse(without(body, key))),
					`${title} without ${key}`,
				).toMatchObject({ name: "InvalidPayload" });
			}
			for (const key of inner) {
				const row = without(
					firstRow(
						body === null || rows === null ? fixture : body[rows],
						title,
					),
					key,
				);
				const payload =
					body === null || rows === null ? [row] : { ...body, [rows]: [row] };
				expect(
					thrownBy(() => parse(payload)),
					`${title} row without ${key}`,
				).toMatchObject({ name: "InvalidPayload" });
			}
		}
	});
});
