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
	parsePresetListResponse,
	parseRecipeRunResponse,
	parseRoleSetResponse,
	parseSettingsReadResponse,
	parseThreadListResponse,
	parseThreadReadResponse,
	parseThreadSearchResponse,
	parseThreadStartResponse,
	parseThreadTreeResponse,
	parseTurnStartResponse,
	parseTurnSteerResponse,
	parseUsageReadResponse,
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

const dalgonaSchemaFiles = import.meta.glob(
	"../../../internal/dal/rpc/testdata/dalgona-schema/*.json",
	{
		eager: true,
		import: "default",
	},
) as Record<string, Schema>;

const dalgonaSchemas = Object.values(dalgonaSchemaFiles);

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
	turnEffort: null,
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
		threadId: "thread-1",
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
		escalated: false,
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
			title: "dalgona/turn/effort",
			fixture: {
				auto: true,
				effort: "high",
				threadId: "thread-1",
				turnId: "turn-1",
			},
			parsed: {
				type: "turnEffort",
				threadId: "thread-1",
				turnId: "turn-1",
				pick: { effort: "high", auto: true },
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
		{
			title: "dalgona/topology/updated",
			fixture: {
				threadId: "thread-1",
				recipe: "fanout",
				activeCount: 1,
				doneCount: 2,
				failedCount: 0,
				d2Source: "a -> b",
				nodes: [{ id: "a", label: "Worker A", state: "working" }],
				edges: [{ from: "a", to: "b", kind: "needs" }],
			},
			parsed: {
				type: "topologyUpdated",
				threadId: "thread-1",
				topology: {
					recipe: "fanout",
					activeCount: 1,
					doneCount: 2,
					failedCount: 0,
					d2Source: "a -> b",
					nodes: [{ id: "a", label: "Worker A", state: "working" }],
					edges: [{ from: "a", to: "b", kind: "needs" }],
				},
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

	it("rejects nested topology fallback in dalgona/topology/updated", () => {
		const nested: JsonObject = {
			threadId: "thread-1",
			topology: {
				recipe: "fanout",
				activeCount: 1,
				doneCount: 0,
				failedCount: 0,
				d2Source: "a -> b",
				nodes: [],
				edges: [],
			},
		};
		expect(
			validatorFor(dalgonaSchemas, "dalgona/topology/updated")(nested),
		).toBe(false);
		expect(
			parseNotification({
				method: "dalgona/topology/updated",
				params: nested,
			}),
		).toBeNull();
		expect(
			parseNotification({
				method: "dalgona/topology/updated",
				params: {
					threadId: "thread-1",
					activeCount: 0,
					doneCount: 0,
					failedCount: 0,
					d2Source: "",
					nodes: [],
					edges: [],
					topology: {},
				},
			}),
		).toBeNull();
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

	it("dalgona/settings/read preserves the revision and accepts older unversioned settings", () => {
		const title = "dalgona/settings/read result";
		const row = {
			key: "theme",
			value: "night",
			defaultValue: "auto",
			options: ["auto", "night"],
		};
		const version = "0123456789abcdef".repeat(4);
		const settings = [{ key: "theme", value: "night" }];
		const payload = { settings: [row], version };
		expect(validatorFor(dalgonaSchemas, title)(payload)).toBe(true);
		expect(parseSettingsReadResponse(payload)).toEqual({ settings, version });
		expect(parseSettingsReadResponse({ settings: [row] })).toEqual({
			settings,
			version: "",
		});
		const missing = thrownBy(() => parseSettingsReadResponse({ version }));
		expect(missing).toMatchObject({ name: "InvalidPayload" });
		const schema = schemaTitled(dalgonaSchemas, title);
		const { settings: settingsProperty } = schema.properties ?? {};
		const keys = settingsProperty?.items?.required ?? [];
		expect(keys.length).toBeGreaterThan(0);
		for (const key of keys) {
			const incomplete = { settings: [without(row, key)], version };
			const error = thrownBy(() => parseSettingsReadResponse(incomplete));
			expect(error, key).toMatchObject({ name: "InvalidPayload" });
		}
	});

	it("dalgona/settings/read rejects non-boolean terminal motion and non-string icon choices", () => {
		const motion = {
			key: "reduce_motion",
			defaultValue: false,
			options: [true, false],
		};
		const icons = { key: "icons", value: "auto", defaultValue: "auto" };
		for (const row of [
			{ ...motion, value: "false" },
			{ ...motion, value: 0 },
			{ ...icons, options: ["auto", false] },
			{ ...icons, options: "ascii" },
		]) {
			expect(
				thrownBy(() => parseSettingsReadResponse({ settings: [row] })),
			).toMatchObject({ name: "InvalidPayload" });
		}
	});

	it("dalgona/settings/read rejects malformed revisions instead of treating them as absent", () => {
		for (const version of [
			null,
			12,
			"",
			"0".repeat(63),
			"f".repeat(65),
			"g".repeat(64),
			"A".repeat(64),
		]) {
			const payload = { settings: [], version };
			expect(thrownBy(() => parseSettingsReadResponse(payload))).toMatchObject({
				name: "InvalidPayload",
			});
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
					kind: "provider",
					target: { kind: "provider", id: "openai" },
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
		{
			title: "dalgona/role/set result",
			rows: null,
			fixture: {
				scope: "thread",
				threadId: "thread-1",
				role: "slow",
				model: "gpt-5-pro",
				effort: "high",
				inherited: false,
				active: "balanced",
				roles: {
					slow: {
						role: "slow",
						model: "gpt-5-pro",
						effort: "high",
						inherited: false,
						scope: "thread",
					},
				},
			},
			parse: parseRoleSetResponse,
			parsed: {
				scope: "thread",
				threadId: "thread-1",
				role: "slow",
				model: "gpt-5-pro",
				effort: "high",
				inherited: false,
				active: "balanced",
				roles: {
					slow: {
						role: "slow",
						model: "gpt-5-pro",
						effort: "high",
						inherited: false,
						scope: "thread",
					},
				},
			},
		},
		{
			title: "dalgona/recipe/run result",
			rows: null,
			fixture: {
				runId: "run-1",
				threadId: "thread-1",
				target: "review",
				status: "started",
			},
			parse: parseRecipeRunResponse,
			parsed: {
				runId: "run-1",
				threadId: "thread-1",
				target: "review",
				status: "started",
			},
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

	it("validates grouped auth providers, four-kind usage, and scoped presets against dalgona schemas", () => {
		const authPayload: JsonObject = {
			targets: [
				{
					target: { kind: "provider", id: "openai" },
					displayName: "OpenAI",
					signedIn: true,
					accountLabel: "work",
					flows: ["browserCallback", "apiKey"],
					group: "signedIn",
					order: 0,
					aliases: ["chatgpt", "codex"],
					slots: [
						{
							id: "slot-1",
							index: 0,
							label: "work@example.com",
							kind: "oauth",
							source: "store",
							status: "active",
							active: true,
						},
					],
				},
			],
		};
		expect(
			validatorFor(
				dalgonaSchemas,
				"dalgona/auth/providers result",
			)(authPayload),
		).toBe(true);
		expect(parseLoginProvidersResponse(authPayload)).toEqual([
			{
				id: "openai",
				kind: "provider",
				target: { kind: "provider", id: "openai" },
				displayName: "OpenAI",
				signedIn: true,
				accountLabel: "work",
				flows: ["browserCallback", "apiKey"],
				unavailableReason: null,
				group: "signedIn",
				order: 0,
				aliases: ["chatgpt", "codex"],
				slots: [
					{
						id: "slot-1",
						index: 0,
						label: "work@example.com",
						kind: "oauth",
						source: "store",
						status: "active",
						active: true,
					},
				],
			},
		]);

		const usagePayload: JsonObject = {
			reservePct: 40,
			totalCostUsd: "4.20",
			threadCostUsd: "0.75",
			models: [
				{
					provider: "openai",
					model: "gpt-5",
					inputTokens: 1000,
					outputTokens: 250,
					cachedTokens: 100,
					costUsd: "0.75",
				},
			],
			quotas: [
				{
					provider: "openai",
					kind: "windows",
					status: "ok",
					plan: "Pro",
					usedPct: 45,
					windows: [
						{
							id: "5h",
							label: "5h",
							usedPct: 45,
							hasUsedPct: true,
							used: 45,
							limit: 100,
							remaining: 55,
							unit: "%",
							resetsAt: "2027-01-01T05:00:00Z",
							exhausted: false,
						},
						{
							id: "7d",
							label: "7d",
							usedPct: 20,
							hasUsedPct: true,
							resetsAt: "2027-01-07T00:00:00Z",
						},
					],
				},
				{
					provider: "openrouter",
					kind: "balance",
					status: "ok",
					usedPct: 25,
					balance: {
						amount: 15,
						used: 5,
						limit: 20,
						hasLimit: true,
						currency: "USD",
						unit: "usd",
						formatted: "$15.00",
					},
				},
				{
					provider: "ollama",
					kind: "localOnly",
					status: "local",
					usedPct: 0,
				},
				{
					provider: "anthropic",
					kind: "unavailable",
					status: "auth_required",
					usedPct: 0,
				},
			],
		};
		expect(
			validatorFor(dalgonaSchemas, "dalgona/usage/read result")(usagePayload),
		).toBe(true);
		expect(parseUsageReadResponse(usagePayload)).toMatchObject({
			reservePct: 40,
			totalCostUsd: "4.20",
			threadCostUsd: "0.75",
		});

		const presetPayload: JsonObject = {
			active: "balanced",
			scope: "thread",
			globalActive: "fast",
			threadPreset: "balanced",
			presetInherited: false,
			advisor: "gpt-5-pro",
			presets: [
				{
					name: "balanced",
					default: "gpt-5",
					slow: "gpt-5-pro",
					smol: "gpt-5-mini",
					advisor: "gpt-5-pro",
					active: true,
					builtin: true,
				},
			],
			roles: {
				default: {
					role: "default",
					model: "gpt-5",
					effort: "medium",
					inherited: true,
					scope: "global",
				},
				advisor: {
					role: "advisor",
					model: "gpt-5-pro",
					inherited: false,
					scope: "thread",
				},
			},
		};
		const presetSchema =
			dalgonaSchemaFiles[
				"../../../internal/dal/rpc/testdata/dalgona-schema/dalgona.preset.list.result.json"
			];
		if (presetSchema === undefined) {
			throw new Error("missing dalgona.preset.list.result.json schema");
		}
		expect(ajv.compile(presetSchema)(presetPayload)).toBe(true);
		expect(parsePresetListResponse(presetPayload)).toMatchObject({
			active: "balanced",
			scope: "thread",
			globalActive: "fast",
			threadPreset: "balanced",
			presetInherited: false,
			advisor: "gpt-5-pro",
		});
	});
});
