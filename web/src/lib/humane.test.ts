import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import {
	formatAstDiffHeader,
	formatSymbolDelta,
	hasStructuralDelta,
	shouldCollapseAstDiff,
} from "./ast-diff";
import {
	buildMentionCandidates,
	clearLocalDraft,
	loadLocalDraft,
	modelScopeQuery,
	parseMentionQuery,
	saveLocalDraft,
	searchHistoryReverse,
} from "./composer-power";
import { type RpcPort, Session } from "./session.svelte";
import {
	buildSubagentDockSnapshot,
	createDockThrottler,
	formatDockSummary,
	SUBAGENT_DOCK_THROTTLE_MS,
} from "./subagent-dock";
import type {
	AppNotification,
	ASTDiffSummary,
	JsonValue,
	ModelOption,
	RpcHandlers,
	ThreadSummary,
} from "./types";
import {
	parseAstDiffSummary,
	parseBtwAskResponse,
	parseBugBundleResponse,
	parseFlowQueryResponse,
	parseHandoffResponse,
	parseLspQueryResponse,
	parseMcpConfigReadResponse,
	parseMcpConfigWriteResponse,
	parseMcpStatusListResponse,
	parsePresetListResponse,
	parseSymbolSearchResponse,
	parseThreadExportResponse,
	parseTopologyReadResponse,
	parseUndoFilesResponse,
	parseUsageReadResponse,
} from "./validation";

describe("AST structural diff helpers", () => {
	const largeSummary: ASTDiffSummary = {
		path: "internal/dal/diff.go",
		language: "go",
		changedLines: 44,
		collapseBody: true,
		symbols: [
			{
				kind: "func",
				name: "Parse",
				change: "signature",
				signatureBefore: "Parse(s string)",
				signatureAfter: "Parse(s string, strict bool)",
				line: 18,
			},
			{
				kind: "func",
				name: "Format",
				change: "added",
				line: 55,
			},
		],
		importsAdded: ["strings"],
		importsRemoved: [],
		callsChanged: ["Parse"],
	};

	test("formats structural summary header and symbol deltas", () => {
		expect(hasStructuralDelta(largeSummary)).toBe(true);
		expect(shouldCollapseAstDiff(largeSummary)).toBe(true);
		expect(formatAstDiffHeader(largeSummary)).toBe(
			"+1 symbol · ~1 sig · +1 import · 1 call",
		);
		const first = largeSummary.symbols[0];
		if (first === undefined) throw new Error("missing symbol");
		expect(formatSymbolDelta(first)).toContain(
			"~ func Parse (Parse(s string) -> Parse(s string, strict bool)) L18",
		);
	});

	test("never collapses small predicate diffs when collapseBody is false", () => {
		const predicateDiff: ASTDiffSummary = {
			...largeSummary,
			changedLines: 3,
			collapseBody: false,
		};
		expect(hasStructuralDelta(predicateDiff)).toBe(true);
		expect(shouldCollapseAstDiff(predicateDiff)).toBe(false);
	});
});

describe("Subagent dock throttling and priority", () => {
	test("coalesces bursts to 150ms while bypassing immediately for urgent waiting state", () => {
		vi.useFakeTimers();
		try {
			let clock = 1000;
			const emitted: string[] = [];
			const throttler = createDockThrottler<string>(
				(val) => emitted.push(val),
				SUBAGENT_DOCK_THROTTLE_MS,
				() => clock,
			);
			throttler.push("tick-1", false);
			expect(emitted).toEqual(["tick-1"]);

			clock += 40;
			throttler.push("tick-2", false);
			clock += 40;
			throttler.push("tick-3", false);
			expect(emitted).toEqual(["tick-1"]);

			clock += 80;
			vi.advanceTimersByTime(150);
			expect(emitted).toEqual(["tick-1", "tick-3"]);

			clock += 20;
			throttler.push("waiting-now", true);
			expect(emitted).toEqual(["tick-1", "tick-3", "waiting-now"]);
			throttler.cancel();
		} finally {
			vi.useRealTimers();
		}
	});

	test("sorts waiting subagents ahead of working and done", () => {
		const threads: ThreadSummary[] = [
			{
				id: "c1",
				title: "Builder",
				preview: "",
				status: "active",
				updatedAt: 1,
				model: null,
				cwd: "/repo",
			},
			{
				id: "c2",
				title: "Reviewer",
				preview: "",
				status: "idle",
				updatedAt: 2,
				model: null,
				cwd: "/repo",
			},
		];
		const snap = buildSubagentDockSnapshot(
			["c1", "c2"],
			threads,
			new Set(["c2"]),
		);
		expect(snap.entries.map((entry) => [entry.id, entry.state])).toEqual([
			["c2", "waiting"],
			["c1", "working"],
		]);
		expect(formatDockSummary(snap)).toBe("1 waiting · 1 working");
	});
});

describe("Power Pack composer helpers", () => {
	test("parses @path:L1-L2, @folder/, and @Symbol queries cleanly", () => {
		expect(parseMentionQuery("src/app.ts:10-25")).toEqual({
			fileQuery: "src/app.ts",
			lineRange: ":10-25",
			folderHint: true,
			symbolQuery: null,
		});
		expect(parseMentionQuery("ParseDiff")).toEqual({
			fileQuery: "ParseDiff",
			lineRange: "",
			folderHint: false,
			symbolQuery: "ParseDiff",
		});

		const folderCandidates = buildMentionCandidates(
			"src/lib/",
			[{ fileName: "diff.ts", path: "src/lib/diff.ts", root: "/w" }],
			[],
			[],
			20,
		);
		expect(folderCandidates[0]).toMatchObject({
			kind: "folder",
			insertText: "@src/lib/ ",
		});

		const rangeCandidates = buildMentionCandidates(
			"src/lib/diff.ts:L1-L9",
			[{ fileName: "diff.ts", path: "src/lib/diff.ts", root: "/w" }],
			[],
			[],
			20,
		);
		expect(rangeCandidates[0]).toMatchObject({
			kind: "file",
			insertText: "@src/lib/diff.ts:L1-L9 ",
		});

		const symbolCandidates = buildMentionCandidates(
			"ParseDiff",
			[],
			[
				{
					name: "ParseDiff",
					kind: "function",
					path: "src/lib/diff.ts",
					line: 12,
					endLine: 44,
				},
				{
					name: "MaxDiffBytes",
					kind: "const",
					path: "src/lib/diff.ts",
					line: 7,
					endLine: 7,
				},
				{
					name: "DiffHeader",
					kind: "type",
					path: "src/lib/diff.ts",
					line: 3,
					endLine: 0,
				},
				{
					name: "DiffModule",
					kind: "module",
					path: "src/lib/diff.ts",
					line: 0,
					endLine: 0,
				},
				{
					name: "VirtualSym",
					kind: "function",
					path: "",
					line: 5,
					endLine: 9,
				},
			],
			[],
			20,
		);
		expect(symbolCandidates).toMatchObject([
			{
				kind: "symbol",
				primary: "ParseDiff",
				insertText: "@src/lib/diff.ts:L12-L44 ",
			},
			{
				kind: "symbol",
				primary: "MaxDiffBytes",
				insertText: "@src/lib/diff.ts:L7 ",
			},
			{
				kind: "symbol",
				primary: "DiffHeader",
				insertText: "@src/lib/diff.ts:L3 ",
			},
			{
				kind: "symbol",
				primary: "DiffModule",
				insertText: "@src/lib/diff.ts ",
			},
			{
				kind: "symbol",
				primary: "VirtualSym",
				insertText: "@VirtualSym ",
			},
		]);
	});

	const catalog = (id: string, label: string, hidden = false): ModelOption => ({
		id,
		label,
		description: "",
		hidden,
		efforts: [],
		defaultEffort: null,
		presets: [],
		inputModalities: [],
	});
	const models = [
		catalog("openai/gpt-5", "GPT 5"),
		catalog("openai/gpt-5-mini", "GPT 5 Mini"),
		catalog("anthropic/claude-hidden", "Hidden Claude", true),
		catalog("anthropic/claude-opus-5-5", "Claude Opus"),
	];
	const kinds = (rows: readonly { readonly kind: string }[]) =>
		rows.map((row) => row.kind);

	test("a bare @ lists no model", () => {
		expect(buildMentionCandidates("", [], [], models, 20)).toEqual([]);
	});

	test("@m: lists visible models only, in model-list order, and inserts the ID without the scope prefix", () => {
		expect(modelScopeQuery("m:op")).toBe("op");
		expect(modelScopeQuery("src/m:")).toBeNull();
		const files = [{ fileName: "m.ts", path: "m.ts", root: "/w" }];
		const rows = buildMentionCandidates("m:", files, [], models, 20);
		expect(rows.map((row) => row.primary)).toEqual([
			"openai/gpt-5",
			"openai/gpt-5-mini",
			"anthropic/claude-opus-5-5",
		]);
		expect(rows[0]?.insertText).toBe("@openai/gpt-5 ");
		const narrowed = buildMentionCandidates("m:opus", files, [], models, 20);
		expect(narrowed.map((row) => row.primary)).toEqual([
			"anthropic/claude-opus-5-5",
		]);
	});

	test("an open query adds models after files and before symbols, never a hidden one", () => {
		const files = [{ fileName: "gpt.ts", path: "src/gpt.ts", root: "/w" }];
		const symbols = [
			{
				name: "gptHelper",
				kind: "function",
				path: "src/gpt.ts",
				line: 3,
				endLine: 4,
			},
		];
		const rows = buildMentionCandidates("gpt", files, symbols, models, 20);
		expect(kinds(rows)).toEqual(["file", "model", "model", "symbol"]);
		expect(buildMentionCandidates("hidden", [], [], models, 20)).toEqual([]);
		expect(buildMentionCandidates("claude-h", [], [], models, 20)).toEqual([]);
	});

	test("an open query offers a model only on an exact, prefix or substring match and at most four", () => {
		expect(buildMentionCandidates("gp5", [], [], models, 20)).toEqual([]);
		expect(buildMentionCandidates("gpt-5mini", [], [], models, 20)).toEqual([]);
		const many = Array.from({ length: 7 }, (_, index) =>
			catalog(`p/model-${index}`, `Model ${index}`),
		);
		expect(buildMentionCandidates("model", [], [], many, 20)).toHaveLength(4);
		expect(buildMentionCandidates("m:", [], [], many, 20)).toHaveLength(7);
	});

	test("matching models are always kept: files fill the rest of the cap and symbols take what is left", () => {
		const files = Array.from({ length: 20 }, (_, index) => ({
			fileName: `gpt${index}.ts`,
			path: `src/gpt${index}.ts`,
			root: "/w",
		}));
		const symbols = [
			{
				name: "gptSym",
				kind: "function",
				path: "src/x.ts",
				line: 1,
				endLine: 2,
			},
		];
		const rows = buildMentionCandidates("gpt", files, symbols, models, 20);
		expect(rows).toHaveLength(20);
		expect(kinds(rows)).toEqual([
			...Array.from({ length: 18 }, () => "file"),
			"model",
			"model",
		]);
		expect(rows[0]?.primary).toBe("gpt0.ts");
		const fewer = buildMentionCandidates(
			"gpt",
			files.slice(0, 5),
			symbols,
			models,
			20,
		);
		expect(kinds(fewer)).toEqual([
			"file",
			"file",
			"file",
			"file",
			"file",
			"model",
			"model",
			"symbol",
		]);
	});

	test("file results keep the server order and only built folders are ranked", () => {
		const files = [
			{ fileName: "z.ts", path: "src/z.ts", root: "/w" },
			{ fileName: "a.ts", path: "lib/a.ts", root: "/w" },
			{ fileName: "m.ts", path: "src/m.ts", root: "/w" },
		];
		const rows = buildMentionCandidates("s", files, [], [], 20);
		expect(
			rows.filter((row) => row.kind === "file").map((row) => row.primary),
		).toEqual(["z.ts", "a.ts", "m.ts"]);
		const folders = buildMentionCandidates("lib/", files, [], [], 20);
		expect(folders[0]).toMatchObject({ kind: "folder", primary: "lib/" });
	});

	test("reverse history ranks a prefix above a subsequence and keeps recency on ties", () => {
		const list = ["a_b_c old", "abc newest", "xabc"];
		expect(searchHistoryReverse(list, "abc").map(({ item }) => item)).toEqual([
			"abc newest",
			"xabc",
			"a_b_c old",
		]);
		expect(
			searchHistoryReverse(["abc one", "abc two"], "abc").map(
				({ item }) => item,
			),
		).toEqual(["abc two", "abc one"]);
		expect(searchHistoryReverse(list, "acb")).toEqual([]);
	});

	test("searches prompt history newest-first and deduplicates", () => {
		const list = ["fix build", "add test", "fix lint", "add test"];
		expect(searchHistoryReverse(list, "").map(({ item }) => item)).toEqual([
			"add test",
			"fix lint",
			"fix build",
		]);
		expect(searchHistoryReverse(list, "FIX").map(({ item }) => item)).toEqual([
			"fix lint",
			"fix build",
		]);
	});

	test("saves, restores, and clears drafts via localStorage", () => {
		const map = new Map<string, string>();
		vi.stubGlobal("localStorage", {
			getItem: (k: string) => map.get(k) ?? null,
			setItem: (k: string, v: string) => {
				map.set(k, v);
			},
			removeItem: (k: string) => {
				map.delete(k);
			},
		});
		try {
			saveLocalDraft("t-1", "draft prompt");
			expect(loadLocalDraft("t-1")).toBe("draft prompt");
			clearLocalDraft("t-1");
			expect(loadLocalDraft("t-1")).toBe("");
		} finally {
			vi.unstubAllGlobals();
		}
	});
});

describe("Humane Harness JSON-RPC payload parsers", () => {
	test("validates every new dalgona/* and MCP wire payload", () => {
		const reviewerKey = "reviewer";
		expect(
			parsePresetListResponse({
				active: "balanced",
				presets: [
					{
						name: "balanced",
						default: "gpt-5",
						slow: "gpt-5-pro",
						smol: "gpt-5-mini",
						active: true,
						builtin: true,
						roles: { reviewer: { model: "claude-4", effort: "high" } },
					},
				],
			}).presets[0]?.roles?.[reviewerKey]?.effort,
		).toBe("high");

		expect(
			parseUsageReadResponse({
				reservePct: 82,
				totalCostUsd: "1.25",
				threadCostUsd: "0.40",
				models: [
					{
						provider: "openai",
						model: "gpt-5",
						inputTokens: 1000,
						outputTokens: 200,
						cachedTokens: 300,
						costUsd: "0.40",
					},
				],
				quotas: [
					{
						provider: "anthropic",
						status: "ok",
						usedPct: 45,
						remaining: "55%",
					},
					{
						provider: "mistral",
						status: "unavailable",
						usedPct: 0,
					},
				],
			}).quotas,
		).toHaveLength(2);

		expect(
			parseFlowQueryResponse({
				symbols: ["Parse"],
				updated: [
					{
						path: "a.go",
						line: 10,
						symbol: "Parse",
						updated: true,
						snippet: "Parse(x, true)",
					},
				],
				untouched: [
					{
						path: "b.go",
						line: 22,
						symbol: "Parse",
						updated: false,
						snippet: "Parse(y)",
					},
				],
			}).untouched[0]?.path,
		).toBe("b.go");

		expect(
			parseSymbolSearchResponse({
				symbols: [
					{ name: "Parse", kind: "func", path: "a.go", line: 1, endLine: 9 },
				],
			})[0]?.name,
		).toBe("Parse");

		expect(
			parseBtwAskResponse({ answer: "It uses LRU.", model: "smol" }),
		).toEqual({ answer: "It uses LRU.", model: "smol" });

		expect(
			parseUndoFilesResponse({
				turnId: "turn-9",
				files: [{ path: "a.go", restoredSha: "abc123def456" }],
			}).files[0]?.path,
		).toBe("a.go");

		expect(
			parseHandoffResponse({ newThreadId: "t-next", brief: "Summary" })
				.newThreadId,
		).toBe("t-next");

		expect(
			parseTopologyReadResponse({
				recipe: "diamond",
				activeCount: 1,
				doneCount: 2,
				failedCount: 0,
				d2Source: "a -> b",
				nodes: [{ id: "a", label: "Lane A", state: "working" }],
				edges: [{ from: "a", to: "b", kind: "needs" }],
			}).nodes[0]?.id,
		).toBe("a");

		expect(
			parseThreadExportResponse({ content: "# Thread", filename: "t1.md" })
				.filename,
		).toBe("t1.md");

		expect(
			parseBugBundleResponse({
				bundlePath: "/tmp/bug.zip",
				redactedCount: 4,
			}).redactedCount,
		).toBe(4);

		expect(
			parseLspQueryResponse({
				available: true,
				hover: "func Parse()",
				locations: [{ path: "a.go", line: 1, col: 1 }],
				diagnostics: [],
			}).available,
		).toBe(true);

		expect(
			parseMcpStatusListResponse({
				data: [
					{
						name: "docs",
						source: "user",
						authStatus: "ok",
						runtimeStatus: "ready",
						tools: {
							search: { name: "search", description: "Search docs" },
						},
					},
				],
				configVersion: "v1",
			}).data[0]?.tools[0]?.name,
		).toBe("search");

		expect(
			parseMcpConfigReadResponse({
				version: "v1",
				trustedWorkspace: true,
				servers: [
					{
						name: "docs",
						source: "user",
						editable: true,
						effective: true,
						config: { kind: "stdio", command: "docs-mcp", args: ["--stdio"] },
					},
				],
			}).servers[0]?.target,
		).toBe("docs-mcp --stdio");

		expect(
			parseMcpConfigWriteResponse({
				version: "v2",
				restartRequiredServers: ["docs"],
			}).version,
		).toBe("v2");

		expect(
			parseAstDiffSummary({
				path: "a.go",
				language: "go",
				changedLines: 10,
				collapseBody: false,
				symbols: [],
				importsAdded: [],
				importsRemoved: [],
				callsChanged: [],
			})?.language,
		).toBe("go");
	});
});

describe("Session humane-harness RPC integration", () => {
	const location = {
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	};

	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("askBtw calls dalgona/btw/ask and never mutates transcript, sentTexts, or history", async () => {
		const called: { method: string; params: JsonValue }[] = [];
		const dial = (_url: string, handlers: RpcHandlers): RpcPort => {
			return {
				open(): Promise<void> {
					handlers.onStateChange("connected");
					return Promise.resolve();
				},
				notify() {},
				call<T>(
					method: string,
					params: JsonValue,
					parse: (value: unknown) => T,
				): Promise<T> {
					called.push({ method, params });
					if (method === "initialize") {
						return Promise.resolve(
							parse({
								userAgent: "dalgona/0.1",
								codexHome: "/home",
								platformFamily: "unix",
								platformOs: "linux",
							}),
						);
					}
					if (method === "thread/list") {
						return Promise.resolve(
							parse({
								data: [
									{
										id: "t1",
										updatedAt: 1,
										status: { type: "idle" },
										turns: [],
										cwd: "/repo",
									},
								],
								nextCursor: null,
							}),
						);
					}
					if (method === "thread/resume") {
						return Promise.resolve(
							parse({
								thread: {
									id: "t1",
									updatedAt: 1,
									status: { type: "idle" },
									turns: [],
									cwd: "/repo",
								},
								model: "gpt-5",
								approvalsReviewer: "user",
								modelProvider: "openai",
								approvalPolicy: "on-request",
								sandbox: "workspace-write",
								cwd: "/repo",
							}),
						);
					}
					if (method === "thread/read") {
						return Promise.resolve(
							parse({
								thread: {
									id: "t1",
									updatedAt: 1,
									status: { type: "idle" },
									turns: [],
									cwd: "/repo",
								},
							}),
						);
					}
					if (method === "model/list") {
						return Promise.resolve(parse({ data: [] }));
					}
					if (method === "config/read") {
						return Promise.resolve(parse({ config: {}, origins: {} }));
					}
					if (method === "dalgona/keywords/list") {
						return Promise.resolve(parse([]));
					}
					if (method === "dalgona/settings/read") {
						return Promise.resolve(
							parse({ version: "a".repeat(64), settings: [] }),
						);
					}
					if (method === "dalgona/advisor/status") {
						return Promise.resolve(parse([]));
					}
					if (method === "dalgona/btw/ask") {
						return Promise.resolve(
							parse({ answer: "Side answer", model: "smol" }),
						);
					}
					if (method === "command/exec") {
						return Promise.resolve(
							parse({ exitCode: 0, stdout: "clean\n", stderr: "" }),
						);
					}
					return Promise.resolve(parse({}));
				},
				respond() {},
				close() {},
			};
		};

		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t1");
		const beforeItems = [...session.transcript.items];
		const beforeHistory = [...session.history];

		const reply = await session.askBtw("What does this module do?");
		expect(reply).toEqual({ answer: "Side answer", model: "smol" });
		expect(session.transcript.items).toEqual(beforeItems);
		expect(session.sentTexts).toEqual([]);
		expect(session.history).toEqual(beforeHistory);
		expect(
			called.some(
				(entry) =>
					entry.method === "dalgona/btw/ask" &&
					JSON.stringify(entry.params).includes("What does this module do?"),
			),
		).toBe(true);

		await session.runLocalShell("git status");
		expect(session.transcript.items.at(-1)).toMatchObject({
			kind: "commandExecution",
			command: "git status",
			output: "clean",
		});

		await session.reloadMcpServers();
		expect(called.filter((entry) => entry.method.includes("mcp"))).toEqual([
			{ method: "dalgona/mcp/reconnect", params: { threadId: "t1" } },
		]);
		session.stop();
	});

	test("routes all 13 humane RPC methods through RpcPort, preserves projections during deltas, and propagates errors", async () => {
		const called: { method: string; params: JsonValue }[] = [];
		const ports: { deliver: (n: AppNotification) => void }[] = [];
		let failUndo = false;
		const dial = (_url: string, handlers: RpcHandlers): RpcPort => {
			ports.push({
				deliver: (notification) => handlers.onNotification(notification),
			});
			return {
				open(): Promise<void> {
					handlers.onStateChange("connected");
					return Promise.resolve();
				},
				notify() {},
				call<T>(
					method: string,
					params: JsonValue,
					parse: (value: unknown) => T,
				): Promise<T> {
					called.push({ method, params });
					switch (method) {
						case "initialize":
							return Promise.resolve(
								parse({
									userAgent: "dalgona/0.1",
									codexHome: "/home",
									platformFamily: "unix",
									platformOs: "linux",
								}),
							);
						case "thread/list":
							return Promise.resolve(
								parse({
									data: [
										{
											id: "t1",
											updatedAt: 1,
											status: { type: "idle" },
											turns: [],
											cwd: "/repo",
										},
										{
											id: "t2",
											updatedAt: 2,
											status: { type: "idle" },
											turns: [],
											cwd: "/repo",
										},
									],
									nextCursor: null,
								}),
							);
						case "thread/resume": {
							const threadId = (params as { threadId: string }).threadId;
							return Promise.resolve(
								parse({
									thread: {
										id: threadId,
										updatedAt: 2,
										status: { type: "idle" },
										turns: [],
										cwd: "/repo",
									},
									model: "gpt-5",
									approvalsReviewer: "user",
									modelProvider: "openai",
									approvalPolicy: "on-request",
									sandbox: "workspace-write",
									cwd: "/repo",
								}),
							);
						}
						case "thread/read": {
							const threadId = (params as { threadId: string }).threadId;
							return Promise.resolve(
								parse({
									thread: {
										id: threadId,
										updatedAt: 2,
										status: { type: "idle" },
										turns: [
											{
												id: "turn-0",
												status: "completed",
												error: null,
												items: [
													{
														type: "userMessage",
														id: "u-0",
														content: [{ type: "text", text: "prior prompt" }],
													},
													{
														type: "fileChange",
														id: "fc-0",
														status: "completed",
														changes: [
															{
																path: "src/app.ts",
																kind: { type: "update" },
																diff: "@@ -1 +1 @@\n-a\n+b\n",
															},
														],
													},
												],
											},
										],
										cwd: "/repo",
									},
								}),
							);
						}
						case "model/list":
							return Promise.resolve(parse({ data: [] }));
						case "config/read":
							return Promise.resolve(parse({ config: {}, origins: {} }));
						case "dalgona/keywords/list":
							return Promise.resolve(parse([]));
						case "dalgona/settings/read":
							return Promise.resolve(
								parse({ version: "a".repeat(64), settings: [] }),
							);
						case "dalgona/advisor/status":
							return Promise.resolve(parse([]));
						case "dalgona/preset/list":
							return Promise.resolve(
								parse({
									active: "balanced",
									presets: [
										{
											name: "balanced",
											default: "gpt-5",
											slow: "gpt-5-pro",
											smol: "gpt-5-mini",
											active: true,
											builtin: true,
										},
									],
								}),
							);
						case "dalgona/preset/set":
							return Promise.resolve(parse({}));
						case "dalgona/usage/read":
							return Promise.resolve(
								parse({
									reservePct: 80,
									totalCostUsd: "1.00",
									threadCostUsd: "0.25",
									models: [],
									quotas: [],
								}),
							);
						case "dalgona/flow/query":
							return Promise.resolve(
								parse({ symbols: ["Build"], updated: [], untouched: [] }),
							);
						case "dalgona/symbol/search":
							return Promise.resolve(
								parse({
									symbols: [
										{
											name: "Build",
											kind: "func",
											path: "main.go",
											line: 5,
											endLine: 18,
										},
									],
								}),
							);
						case "dalgona/thread/undoFiles":
							if (failUndo) return Promise.reject(new Error("undo failed"));
							return Promise.resolve(
								parse({
									turnId: "turn-0",
									files: [{ path: "src/app.ts", restoredSha: "abc123" }],
								}),
							);
						case "dalgona/thread/handoff":
							return Promise.resolve(
								parse({ newThreadId: "t2", brief: "Handed off" }),
							);
						case "dalgona/topology/read":
							return Promise.resolve(
								parse({
									recipe: "fanout",
									activeCount: 1,
									doneCount: 0,
									failedCount: 0,
									d2Source: "a -> b",
									nodes: [],
									edges: [],
								}),
							);
						case "dalgona/thread/export":
							return Promise.resolve(
								parse({ content: "# Transcript", filename: "t1.md" }),
							);
						case "dalgona/bug/bundle":
							return Promise.resolve(
								parse({
									bundlePath: "/tmp/bug.zip",
									redactedCount: 2,
									issueUrl: "https://github.com/gosuda/dalgona/issues/9",
								}),
							);
						case "mcpServerStatus/list":
							return Promise.resolve(
								parse({ data: [], nextCursor: null, configVersion: "v1" }),
							);
						case "dalgona/mcp/config/read":
							return Promise.resolve(
								parse({ version: "v1", trustedWorkspace: true, servers: [] }),
							);
						case "dalgona/mcp/config/write":
							return Promise.resolve(
								parse({ version: "v2", restartRequiredServers: ["docs"] }),
							);
						default:
							return Promise.resolve(parse({}));
					}
				},
				respond() {},
				close() {},
			};
		};

		const session = new Session(dial, () => {});
		await expect(session.queryFlow("Build")).rejects.toThrow(
			"No thread is open.",
		);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		expect((await session.listPresets()).active).toBe("balanced");
		expect((await session.readUsage()).reservePct).toBe(80);
		expect(
			(await session.createBugBundle({ note: "  help  " })).bundlePath,
		).toBe("/tmp/bug.zip");

		await session.selectThread("t1");
		const historyBeforeDelta = session.history;
		const filesBeforeDelta = session.changedFiles;
		expect(historyBeforeDelta).toEqual(["prior prompt"]);
		expect(filesBeforeDelta.map((entry) => entry.path)).toEqual(["src/app.ts"]);

		ports[0]?.deliver({
			type: "itemStarted",
			threadId: "t1",
			turnId: "turn-1",
			item: { id: "a1", kind: "agentMessage", text: "", complete: false },
		});
		const historyAfterStart = session.history;
		const filesAfterStart = session.changedFiles;

		ports[0]?.deliver({
			type: "delta",
			threadId: "t1",
			turnId: "turn-1",
			itemId: "a1",
			channel: "agent",
			delta: "chunk-1",
		});
		ports[0]?.deliver({
			type: "delta",
			threadId: "t1",
			turnId: "turn-1",
			itemId: "a1",
			channel: "agent",
			delta: " chunk-2",
		});
		expect(session.history).toBe(historyAfterStart);
		expect(session.changedFiles).toBe(filesAfterStart);

		ports[0]?.deliver({
			type: "itemCompleted",
			threadId: "t1",
			turnId: "turn-1",
			item: {
				id: "fc-1",
				kind: "fileChange",
				status: "completed",
				changes: [
					{
						path: "src/next.ts",
						kind: "add",
						diff: "@@ -0,0 +1 @@\n+export {};\n",
						diffOmitted: false,
					},
				],
				review: null,
			},
		});
		expect(session.changedFiles).not.toBe(filesAfterStart);
		expect(session.changedFiles.map((entry) => entry.path)).toEqual([
			"src/app.ts",
			"src/next.ts",
		]);

		expect(await session.setPreset("balanced")).toBe(true);
		expect(called.some((entry) => entry.method === "dalgona/preset/set")).toBe(
			true,
		);
		expect((await session.readUsage(true)).totalCostUsd).toBe("1.00");
		expect((await session.queryFlow("Build", "main.go")).symbols).toEqual([
			"Build",
		]);
		expect((await session.searchSymbols("Build", 8))[0]?.name).toBe("Build");

		const dryRun = await session.undoFiles(true);
		expect(dryRun.files[0]?.restoredSha).toBe("abc123");
		const resumeBeforeApply = called.filter(
			(entry) => entry.method === "thread/resume",
		).length;
		await session.undoFiles(false);
		expect(
			called.filter((entry) => entry.method === "thread/resume").length,
		).toBe(resumeBeforeApply + 1);

		failUndo = true;
		await expect(session.undoFiles(true)).rejects.toThrow("undo failed");

		expect((await session.readTopology()).recipe).toBe("fanout");
		expect((await session.exportThread("json")).filename).toBe("t1.md");
		expect(
			(
				await session.createBugBundle({
					submit: true,
					note: "crash log",
				})
			).issueUrl,
		).toBe("https://github.com/gosuda/dalgona/issues/9");
		expect((await session.listMcpStatus("v1")).configVersion).toBe("v1");
		expect((await session.readMcpConfig()).version).toBe("v1");
		const wrote = await session.writeMcpConfig("v1", [
			{ op: "add", name: "x" },
		]);
		expect(wrote).toEqual({ version: "v2", restartRequiredServers: ["docs"] });

		const handoff = await session.handoffThread("  finish tests ");
		expect(handoff.newThreadId).toBe("t2");
		expect(session.activeThreadId).toBe("t2");

		const writeCall = called.find(
			(entry) => entry.method === "dalgona/mcp/config/write",
		);
		expect(writeCall?.params).toMatchObject({
			expectedVersion: "v1",
			edits: [{ op: "add", name: "x" }],
		});
		expect(
			called.find((entry) => entry.method === "dalgona/flow/query")?.params,
		).toEqual({ threadId: "t1", symbol: "Build", path: "main.go" });
		expect(
			called.find((entry) => entry.method === "dalgona/symbol/search")?.params,
		).toEqual({ query: "Build", limit: 8, cwd: "/repo" });
		expect(
			called.find((entry) => entry.method === "dalgona/thread/export")?.params,
		).toEqual({ threadId: "t1", format: "json" });
		expect(
			called.find((entry) => entry.method === "dalgona/thread/handoff")?.params,
		).toEqual({ threadId: "t1", goal: "finish tests" });

		session.stop();
	});
});
