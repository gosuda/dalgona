import { describe, expect, it } from "vitest";
import {
	InvalidPayload,
	parseAdvisorStatusResponse,
	parseAuthStatusResponse,
	parseBugBundleResponse,
	parseFlowQueryResponse,
	parseHandoffResponse,
	parseLoginProvidersResponse,
	parseMcpConfigReadResponse,
	parseMcpConfigWriteResponse,
	parseMcpStatusListResponse,
	parseModelListResponse,
	parseNotification,
	parsePresetListResponse,
	parseRecipeRunResponse,
	parseRoleSetResponse,
	parseSymbolSearchResponse,
	parseThreadExportResponse,
	parseTopologyReadResponse,
	parseUndoFilesResponse,
	parseUsageReadResponse,
} from "./validation.js";

describe("notification validation", () => {
	it("reads a user item whose image entries pass 4096 bytes inline", () => {
		const label = "n".repeat(4096);
		const images = Array.from({ length: 10 }, (_, index) => ({
			type: "image",
			url: `dalgona-blob:${index}`,
			mime: "image/png",
			bytes: 2048,
			name: label,
			altText: label,
		}));
		expect(JSON.stringify(images).length).toBeGreaterThan(4096);
		expect(
			parseNotification({
				method: "item/completed",
				params: {
					completedAtMs: 2,
					threadId: "thread-1",
					turnId: "turn-1",
					item: {
						type: "userMessage",
						id: "item-1",
						content: [{ type: "text", text: "look" }, ...images],
					},
				},
			}),
		).toEqual({
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				kind: "userMessage",
				id: "item-1",
				text: "look",
				turnId: "",
				keywords: [],
			},
		});
	});

	it("keeps only a warning that names a request", () => {
		expect(
			parseNotification({
				method: "warning",
				params: { message: "The sandbox is not available.", threadId: null },
			}),
		).toBeNull();
		expect(
			parseNotification({
				method: "warning",
				params: {
					message: "invalid text",
					threadId: "thread-1",
					requestId: 7,
					reason: "text_too_large",
				},
			}),
		).toBeNull();
		expect(
			parseNotification({
				method: "warning",
				params: {
					message: "invalid text",
					threadId: "thread-1",
					requestId: 7,
					reason: "disallowed_control",
					field: "answers.q1.answers[0]",
				},
			}),
		).toEqual({
			type: "requestWarning",
			threadId: "thread-1",
			requestId: 7,
			field: "answers.q1.answers[0]",
			reason: "disallowed_control",
			message: "invalid text",
		});
	});

	it("rejects a delta without a string item id", () => {
		expect(
			parseNotification({
				method: "item/agentMessage/delta",
				params: {
					threadId: "thread-1",
					turnId: "turn-1",
					itemId: 7,
					delta: "text",
				},
			}),
		).toBeNull();
	});

	it("parses an advisor dynamicToolCall item as an advisor note", () => {
		expect(
			parseNotification({
				method: "item/completed",
				params: {
					threadId: "thread-1",
					turnId: "turn-1",
					completedAtMs: 2,
					item: {
						type: "dynamicToolCall",
						id: "adv-1",
						tool: "advisor",
						namespace: null,
						arguments: {
							advisor: "advisor",
							severity: "blocker",
							delivery: "steer",
						},
						status: "completed",
						contentItems: [
							{ type: "inputText", text: "stop and run the tests" },
						],
						success: true,
						durationMs: 1,
					},
				},
			}),
		).toEqual({
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				id: "adv-1",
				kind: "advisorNote",
				advisor: "advisor",
				severity: "blocker",
				note: "stop and run the tests",
			},
		});
	});

	it("reads other dynamic tool output from contentItems", () => {
		const parsed = parseNotification({
			method: "item/completed",
			params: {
				threadId: "thread-1",
				completedAtMs: 2,
				turnId: "turn-1",
				item: {
					type: "dynamicToolCall",
					id: "tool-1",
					tool: "eval",
					arguments: {},
					status: "failed",
					contentItems: [{ type: "inputText", text: "boom" }],
				},
			},
		});
		expect(parsed).toMatchObject({
			item: {
				kind: "toolCall",
				name: "eval",
				output: "boom",
				status: "failed",
			},
		});
	});

	it("parses turn/plan/updated and rejects an unknown step status", () => {
		expect(
			parseNotification({
				method: "turn/plan/updated",
				params: {
					threadId: "thread-1",
					turnId: "turn-1",
					explanation: null,
					plan: [
						{ step: "read", status: "completed" },
						{ step: "fix", status: "inProgress" },
					],
				},
			}),
		).toEqual({
			type: "plan",
			threadId: "thread-1",
			turnId: "turn-1",
			explanation: null,
			steps: [
				{ step: "read", status: "completed" },
				{ step: "fix", status: "inProgress" },
			],
		});
		expect(() =>
			parseNotification({
				method: "turn/plan/updated",
				params: {
					threadId: "thread-1",
					turnId: "turn-1",
					plan: [{ step: "x", status: "done" }],
				},
			}),
		).toThrow("invalid plan step");
	});

	it("parses every valid advisor status and rejects unknown statuses on complete rows", () => {
		const usage = { inputTokens: 1, outputTokens: 2 };
		const validStatuses = ["idle", "reviewing", "halted", "disabled"] as const;
		const parsed = parseAdvisorStatusResponse(
			validStatuses.map((status, index) => ({
				name: `advisor-${index}`,
				model: "gpt",
				status,
				notes: index,
				usage,
			})),
		);
		expect(parsed).toEqual(
			validStatuses.map((status, index) => ({
				name: `advisor-${index}`,
				model: "gpt",
				status,
				notes: index,
			})),
		);
		for (const badStatus of ["asleep", "", null, "toString", 1]) {
			expect(() =>
				parseAdvisorStatusResponse([
					{
						name: "advisor",
						model: "gpt",
						status: badStatus,
						notes: 0,
						usage,
					},
				]),
			).toThrow("invalid advisor status");
		}
	});

	it("reads the seq of a thread status and defaults it to zero", () => {
		expect(
			parseNotification({
				method: "thread/status/changed",
				params: { threadId: "thread-1", seq: 7, status: { type: "idle" } },
			}),
		).toMatchObject({ type: "threadStatus", threadId: "thread-1", seq: 7 });
		expect(
			parseNotification({
				method: "thread/status/changed",
				params: { threadId: "thread-1", status: { type: "idle" } },
			}),
		).toMatchObject({ type: "threadStatus", threadId: "thread-1", seq: 0 });
	});

	it("keeps the active flags of a thread status", () => {
		expect(
			parseNotification({
				method: "thread/status/changed",
				params: {
					threadId: "thread-1",
					seq: 8,
					status: { type: "active", activeFlags: ["waitingOnUserInput"] },
				},
			}),
		).toMatchObject({
			type: "threadStatus",
			status: "active",
			activeFlags: ["waitingOnUserInput"],
		});
	});

	it("reads the start of a turn in milliseconds", () => {
		expect(
			parseNotification({
				method: "turn/started",
				params: {
					threadId: "thread-1",
					turn: {
						id: "turn-1",
						status: "inProgress",
						items: [],
						error: null,
						startedAt: 1794391200,
					},
				},
			}),
		).toMatchObject({
			type: "turnStarted",
			turn: { id: "turn-1", startedAtMs: 1794391200000 },
		});
	});

	it("parses a token usage update and returns null for a malformed one", () => {
		const breakdown = {
			totalTokens: 8,
			inputTokens: 5,
			cachedInputTokens: 0,
			cacheWriteInputTokens: 0,
			outputTokens: 3,
			reasoningOutputTokens: 0,
		};
		const params = (tokenUsage: unknown) => ({
			method: "thread/tokenUsage/updated",
			params: { threadId: "thread-1", turnId: "turn-1", tokenUsage },
		});
		expect(
			parseNotification(
				params({ last: breakdown, total: breakdown, modelContextWindow: 200 }),
			),
		).toMatchObject({ type: "tokenUsage", usage: { contextWindow: 200 } });
		expect(
			parseNotification(
				params({
					last: {
						...breakdown,
						inputTokens: 7032,
						totalTokens: 7032,
						outputTokens: 0,
					},
					total: breakdown,
					modelContextWindow: 32000,
					estimatedContextTokens: 2179,
				}),
			),
		).toMatchObject({
			type: "tokenUsage",
			usage: { contextWindow: 32000, estimatedContextTokens: 2179 },
		});
		expect(
			parseNotification(
				params({
					last: breakdown,
					total: breakdown,
					modelContextWindow: 200,
					estimatedContextTokens: 0,
				}),
			),
		).toMatchObject({ usage: { estimatedContextTokens: 0 } });
		expect(
			parseNotification(
				params({
					last: breakdown,
					total: breakdown,
					modelContextWindow: 200,
					estimatedContextTokens: null,
				}),
			),
		).toMatchObject({ usage: { estimatedContextTokens: null } });
		expect(
			parseNotification(
				params({
					last: {
						...breakdown,
						inputTokens: 7032,
						totalTokens: 7032,
						outputTokens: 0,
					},
					total: breakdown,
					modelContextWindow: 32000,
				}),
			),
		).toMatchObject({ usage: { estimatedContextTokens: null } });
		for (const malformed of ["2179", -1, 1.5, Number.NaN, Infinity]) {
			expect(
				parseNotification(
					params({
						last: breakdown,
						total: breakdown,
						modelContextWindow: 200,
						estimatedContextTokens: malformed,
					}),
				),
			).toBeNull();
		}
		expect(parseNotification(params({ total: breakdown }))).toBeNull();
		expect(parseNotification(params({ last: breakdown }))).toBeNull();
		expect(
			parseNotification(
				params({ last: { ...breakdown, inputTokens: "5" }, total: breakdown }),
			),
		).toBeNull();
	});
});

describe("output spill validation", () => {
	const completedCommand = (outputSpill: unknown) =>
		parseNotification({
			method: "item/completed",
			params: {
				threadId: "thread-1",
				turnId: "turn-1",
				completedAtMs: 3,
				item: {
					type: "commandExecution",
					id: "cmd-1",
					command: "cat big.txt",
					aggregatedOutput: "preview",
					status: "completed",
					exitCode: 0,
					durationMs: 5,
					...(outputSpill === undefined ? {} : { outputSpill }),
				},
			},
		});

	it("accepts a command result without an output spill", () => {
		expect(completedCommand(undefined)).toEqual({
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				id: "cmd-1",
				kind: "commandExecution",
				command: "cat big.txt",
				output: "preview",
				status: "completed",
				exitCode: 0,
				durationMs: 5,
			},
		});
	});

	it("accepts a well-formed output spill", () => {
		const spill = { path: "blobs/abc", bytes: 8, sha256: "0".repeat(64) };
		expect(completedCommand(spill)).toEqual({
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				id: "cmd-1",
				kind: "commandExecution",
				command: "cat big.txt",
				output: "preview",
				status: "completed",
				exitCode: 0,
				durationMs: 5,
				spill,
			},
		});
	});

	it("rejects an output spill with a string byte count", () => {
		expect(() =>
			completedCommand({
				path: "blobs/abc",
				bytes: "8",
				sha256: "0".repeat(64),
			}),
		).toThrow("invalid item");
	});

	it("rejects an output spill without a sha256", () => {
		expect(() => completedCommand({ path: "blobs/abc", bytes: 8 })).toThrow(
			"invalid item",
		);
	});

	it("rejects a non-object output spill", () => {
		expect(() => completedCommand("blobs/abc")).toThrow("invalid item");
	});
});

describe("file change validation", () => {
	const completedFileChange = (changes: unknown) =>
		parseNotification({
			method: "item/completed",
			params: {
				threadId: "thread-1",
				turnId: "turn-1",
				completedAtMs: 3,
				item: {
					type: "fileChange",
					id: "fc-1",
					changes,
					status: "completed",
				},
			},
		});

	it("reads additions, deletions and diffOmitted of a file change", () => {
		const diff = "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-one\n+uno\n";
		expect(
			completedFileChange([
				{
					path: "a.txt",
					kind: { type: "update" },
					diff,
					additions: 1,
					deletions: 1,
				},
			]),
		).toEqual({
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				id: "fc-1",
				kind: "fileChange",
				status: "completed",
				changes: [
					{
						path: "a.txt",
						kind: "update",
						diff,
						additions: 1,
						deletions: 1,
						diffOmitted: false,
					},
				],
				review: null,
			},
		});
	});

	it("leaves the counts unset when the server sends none", () => {
		const parsed = completedFileChange([
			{ path: "a.txt", kind: { type: "update" }, diff: "" },
		]);
		expect(parsed?.type === "itemCompleted" && parsed.item).toMatchObject({
			kind: "fileChange",
			changes: [{ path: "a.txt", kind: "update", diff: "" }],
		});
		if (parsed?.type !== "itemCompleted" || parsed.item.kind !== "fileChange") {
			throw new Error("expected a file change item");
		}
		expect(parsed.item.changes[0]).toStrictEqual({
			path: "a.txt",
			kind: "update",
			diff: "",
			diffOmitted: false,
		});
	});

	it("reads diffOmitted true with an empty diff and no counts", () => {
		const parsed = completedFileChange([
			{
				path: "big.bin",
				kind: { type: "update" },
				diff: "",
				diffOmitted: true,
			},
		]);
		if (parsed?.type !== "itemCompleted" || parsed.item.kind !== "fileChange") {
			throw new Error("expected a file change item");
		}
		expect(parsed.item.changes[0]).toStrictEqual({
			path: "big.bin",
			kind: "update",
			diff: "",
			diffOmitted: true,
		});
	});

	it("skips a file change whose counts are not integers", () => {
		expect(
			completedFileChange([
				{
					path: "a.txt",
					kind: { type: "update" },
					diff: "-one\n+uno\n",
					additions: "1",
					deletions: 1,
				},
			]),
		).toMatchObject({ item: { changes: [] } });
	});
});

describe("edit review validation", () => {
	it("parses dalgona/turn/judged into a turn verdict", () => {
		expect(
			parseNotification({
				method: "dalgona/turn/judged",
				params: {
					threadId: "thread-1",
					turnId: "turn-3",
					verdict: "uncertain",
					summary: "Uncertain: incomplete",
					paths: [],
					by: "gpt-test",
				},
			}),
		).toEqual({
			type: "turnJudged",
			threadId: "thread-1",
			turnId: "turn-3",
			review: {
				verdict: "uncertain",
				summary: "Uncertain: incomplete",
				by: "gpt-test",
			},
		});
	});

	it("rejects an unknown verdict", () => {
		expect(
			parseNotification({
				method: "dalgona/tool/judged",
				params: {
					threadId: "thread-1",
					turnId: "turn-3",
					itemId: "call-7",
					verdict: "ok",
					summary: "ok",
					paths: [],
					by: "gpt-test",
				},
			}),
		).toBeNull();
		expect(
			parseNotification({
				method: "dalgona/turn/judged",
				params: {
					threadId: "thread-1",
					turnId: "turn-3",
					verdict: "ok",
					summary: "ok",
					paths: [],
					by: "gpt-test",
				},
			}),
		).toBeNull();
	});
});

describe("live file-change approval", () => {
	it("reads file changes from a live file-change approval", () => {
		const diff =
			"--- a/b.txt\n+++ b/b.txt\n@@ -1,2 +1,2 @@\n alpha\n-beta\n+gamma\n";
		expect(
			parseNotification({
				method: "item/fileChange/patchUpdated",
				params: {
					threadId: "thread-1",
					turnId: "turn-2",
					itemId: "fc-2",
					changes: [
						{
							path: "b.txt",
							kind: { type: "update" },
							diff,
							additions: 1,
							deletions: 1,
						},
					],
				},
			}),
		).toEqual({
			type: "fileChangesUpdated",
			threadId: "thread-1",
			itemId: "fc-2",
			changes: [
				{
					path: "b.txt",
					kind: "update",
					diff,
					diffOmitted: false,
					additions: 1,
					deletions: 1,
				},
			],
		});
	});
});

describe("model list input modalities", () => {
	it("treats a model without inputModalities as text only", () => {
		const [model] = parseModelListResponse({
			data: [{ id: "plain", model: "plain" }],
		});
		expect(model?.inputModalities).toEqual(["text"]);
	});
});

describe("URL scheme validation", () => {
	const authBase = {
		transactionId: "tx-1",
		target: { kind: "provider", id: "openai" },
		state: "waiting",
		expiresAt: "2027-01-15T08:01:00.000Z",
	};

	it("accepts https, http, and cursor deep links only for cursorDeepLink", () => {
		expect(
			parseAuthStatusResponse({
				...authBase,
				challenge: {
					kind: "browserCallback",
					authorizationUrl: "https://auth.example/start",
					expiresAt: "2027-01-15T08:00:00.000Z",
				},
			}).challenge?.authorizationUrl,
		).toBe("https://auth.example/start");

		expect(
			parseAuthStatusResponse({
				...authBase,
				challenge: {
					kind: "deviceCode",
					verificationUrl: "http://127.0.0.1:8080/verify",
					userCode: "ABCD-1234",
					expiresAt: "2027-01-15T08:00:00.000Z",
				},
			}).challenge?.verificationUrl,
		).toBe("http://127.0.0.1:8080/verify");

		expect(
			parseAuthStatusResponse({
				...authBase,
				challenge: {
					kind: "cursorDeepLink",
					authorizationUrl: "cursor://anysphere.cursor-retrieval/login?p=1",
					expiresAt: "2027-01-15T08:00:00.000Z",
				},
			}).challenge?.authorizationUrl,
		).toBe("cursor://anysphere.cursor-retrieval/login?p=1");
	});

	it.each([
		["browserCallback", "authorizationUrl", "javascript:alert(1)"],
		[
			"browserCallback",
			"authorizationUrl",
			"data:text/html,<script>1</script>",
		],
		["browserCallback", "authorizationUrl", "cursor://evil/open"],
		["browserCallback", "authorizationUrl", "/relative/login"],
		["browserCallback", "authorizationUrl", ""],
		["deviceCode", "verificationUrl", "javascript:alert(1)"],
		["deviceCode", "verificationUrl", "data:text/plain,code"],
		["deviceCode", "verificationUrl", "cursor://evil/device"],
		["cursorDeepLink", "verificationUrl", "cursor://evil/device"],
	] as const)("rejects %s %s with disallowed URL %s", (kind, field, url) => {
		expect(() =>
			parseAuthStatusResponse({
				...authBase,
				challenge: {
					kind,
					[field]: url,
					expiresAt: "2027-01-15T08:00:00.000Z",
				},
			}),
		).toThrow(InvalidPayload);
	});

	it("validates issueUrl scheme in parseBugBundleResponse", () => {
		expect(
			parseBugBundleResponse({
				bundlePath: "/tmp/bundle.zip",
				redactedCount: 2,
				issueUrl: "https://github.com/gosuda/dalgona/issues/42",
			}).issueUrl,
		).toBe("https://github.com/gosuda/dalgona/issues/42");
		expect(
			parseBugBundleResponse({
				bundlePath: "/tmp/bundle.zip",
				redactedCount: 2,
				issueUrl: "",
			}).issueUrl,
		).toBeUndefined();
		for (const bad of [
			"javascript:alert(1)",
			"data:text/html,xss",
			"cursor://open",
			"file:///etc/passwd",
			"/relative/issue",
		]) {
			expect(() =>
				parseBugBundleResponse({
					bundlePath: "/tmp/bundle.zip",
					redactedCount: 2,
					issueUrl: bad,
				}),
			).toThrow(InvalidPayload);
		}
	});
});

describe("humane panel response parsers", () => {
	it("parses valid payloads and optional fields across all 12 humane response parsers", () => {
		const presets = parsePresetListResponse({
			active: "fast",
			presets: [
				{
					name: "fast",
					default: "gpt-5",
					slow: "gpt-5-pro",
					smol: "gpt-5-mini",
					active: true,
					builtin: true,
					roles: {
						worker: {
							model: "gpt-5",
							effort: "low",
							fallbacks: ["gpt-5-mini"],
						},
					},
				},
			],
		});
		expect(presets.active).toBe("fast");
		const workerKey = "worker";
		expect(presets.presets[0]?.roles?.[workerKey]?.fallbacks).toEqual([
			"gpt-5-mini",
		]);

		const usage = parseUsageReadResponse({
			reservePct: 75,
			totalCostUsd: "2.10",
			threadCostUsd: "0.50",
			models: [
				{
					provider: "openai",
					model: "gpt-5",
					inputTokens: 100,
					outputTokens: 50,
					cachedTokens: 20,
					costUsd: "0.50",
				},
			],
			quotas: [
				{
					provider: "openai",
					status: "ok",
					usedPct: 25,
					account: "acct-1",
					remaining: "75%",
					resetsAt: "2027-01-01T00:00:00Z",
					cachedAt: "2027-01-01T00:00:00Z",
				},
			],
		});
		expect(usage.quotas[0]?.account).toBe("acct-1");

		const flow = parseFlowQueryResponse({
			symbols: ["Run"],
			updated: [
				{
					path: "a.go",
					line: 10,
					symbol: "Run",
					updated: true,
					snippet: "Run(1)",
				},
			],
			untouched: [{ path: "b.go", line: 20, symbol: "Run", updated: false }],
		});
		expect(flow.untouched[0]?.snippet).toBe("");

		expect(
			parseSymbolSearchResponse({
				symbols: [
					{ name: "Run", kind: "func", path: "a.go", line: 1, endLine: 8 },
				],
			}),
		).toHaveLength(1);
		expect(parseSymbolSearchResponse({})).toEqual([]);

		expect(
			parseUndoFilesResponse({
				files: [{ path: "a.go", restoredSha: "deadbeef" }],
			}),
		).toEqual({
			turnId: "",
			files: [{ path: "a.go", restoredSha: "deadbeef" }],
		});

		expect(
			parseHandoffResponse({ newThreadId: "t-2", brief: "Carry on" }),
		).toEqual({ newThreadId: "t-2", brief: "Carry on" });

		const topo = parseTopologyReadResponse({
			recipe: "fanout",
			activeCount: 1,
			doneCount: 2,
			failedCount: 0,
			nodes: [
				{
					id: "n1",
					label: "Worker",
					state: "working",
					role: "impl",
					model: "gpt-5",
					needs: ["seed"],
					writes: ["a.ts"],
					summary: "editing",
					durationMs: 42,
				},
			],
			edges: [{ from: "seed", to: "n1", kind: "needs" }],
		});
		expect(topo.d2Source).toBe("");
		expect(topo.nodes[0]?.durationMs).toBe(42);

		expect(
			parseThreadExportResponse({ content: "# Notes", filename: "out.md" }),
		).toEqual({ content: "# Notes", filename: "out.md" });

		expect(
			parseBugBundleResponse({
				bundlePath: "/tmp/b.zip",
				redactedCount: 3,
				issueUrl: "http://localhost:8080/issues/1",
			}),
		).toEqual({
			bundlePath: "/tmp/b.zip",
			redactedCount: 3,
			issueUrl: "http://localhost:8080/issues/1",
		});

		const mcpStatus = parseMcpStatusListResponse({
			data: [
				{
					name: "github",
					tools: {
						search: { name: "search", description: "find" },
						ignored: "bad-entry",
					},
					toolsError: "rate limit",
				},
			],
			nextCursor: "c1",
			configVersion: "v3",
		});
		expect(mcpStatus.data[0]?.tools).toEqual([
			{ name: "search", description: "find" },
		]);
		expect(mcpStatus.data[0]?.toolsError).toBe("rate limit");

		const mcpRead = parseMcpConfigReadResponse({
			version: "v3",
			trustedWorkspace: true,
			servers: [
				{
					name: "remote",
					source: "workspace",
					editable: false,
					effective: true,
					config: { kind: "http", url: "https://mcp.example/sse" },
				},
			],
		});
		expect(mcpRead.servers[0]?.target).toBe("https://mcp.example/sse");

		expect(
			parseMcpConfigWriteResponse({
				version: "v4",
				restartRequiredServers: ["remote"],
			}),
		).toEqual({
			version: "v4",
			restartRequiredServers: ["remote"],
		});

		const roleSet = parseRoleSetResponse({
			scope: "global",
			role: "advisor",
			model: "claude-opus-4-6",
			effort: "high",
			inherited: false,
			active: "balanced",
		});
		expect(roleSet.role).toBe("advisor");
		expect(roleSet.inherited).toBe(false);

		const runResult = parseRecipeRunResponse({
			runId: "run-9",
			threadId: "thread-9",
			target: "audit",
			status: "running",
		});
		expect(runResult).toEqual({
			runId: "run-9",
			threadId: "thread-9",
			target: "audit",
			status: "running",
		});
	});

	it.each([
		["preset/list", () => parsePresetListResponse({ presets: "bad" })],
		[
			"preset/list role",
			() =>
				parsePresetListResponse({ presets: [{ name: "x", roles: { r: {} } }] }),
		],
		[
			"usage/read",
			() =>
				parseUsageReadResponse({
					reservePct: Number.NaN,
					totalCostUsd: "0",
					threadCostUsd: "0",
				}),
		],
		[
			"usage/read models",
			() =>
				parseUsageReadResponse({
					reservePct: 1,
					totalCostUsd: "0",
					threadCostUsd: "0",
					models: "bad",
				}),
		],
		["flow/query", () => parseFlowQueryResponse({ symbols: [123] })],
		[
			"flow/query caller",
			() =>
				parseFlowQueryResponse({
					symbols: [],
					updated: [{ path: "a.go", line: 1, symbol: "x", updated: "yes" }],
				}),
		],
		[
			"symbol/search",
			() =>
				parseSymbolSearchResponse({
					symbols: [{ name: "x", kind: "fn", path: "a.go", line: 1 }],
				}),
		],
		["undoFiles", () => parseUndoFilesResponse({ files: [{ path: "a.go" }] })],
		["handoff", () => parseHandoffResponse({ newThreadId: "t2" })],
		[
			"topology/read",
			() =>
				parseTopologyReadResponse({
					activeCount: "1",
					doneCount: 0,
					failedCount: 0,
				}),
		],
		[
			"topology/read edge",
			() =>
				parseTopologyReadResponse({
					activeCount: 0,
					doneCount: 0,
					failedCount: 0,
					edges: [{ from: "a", to: "b" }],
				}),
		],
		["thread/export", () => parseThreadExportResponse({ content: "ok" })],
		[
			"bug/bundle",
			() =>
				parseBugBundleResponse({
					bundlePath: "/tmp/a.zip",
					redactedCount: "none",
				}),
		],
		["mcpServerStatus/list", () => parseMcpStatusListResponse({ data: [{}] })],
		[
			"mcp/config/read",
			() => parseMcpConfigReadResponse({ version: 1, servers: [] }),
		],
		[
			"mcp/config/write",
			() =>
				parseMcpConfigWriteResponse({
					version: "v1",
					restartRequiredServers: [42],
				}),
		],
		[
			"auth/providers group",
			() =>
				parseLoginProvidersResponse({
					targets: [
						{
							target: { kind: "provider", id: "openai" },
							displayName: "OpenAI",
							signedIn: false,
							flows: ["apiKey"],
							group: "other",
						},
					],
				}),
		],
		[
			"auth/providers slot label",
			() =>
				parseLoginProvidersResponse({
					targets: [
						{
							target: { kind: "provider", id: "openai" },
							displayName: "OpenAI",
							signedIn: true,
							flows: ["apiKey"],
							slots: [{ index: 0, label: "" }],
						},
					],
				}),
		],
		[
			"preset/list scope",
			() =>
				parsePresetListResponse({
					active: "fast",
					presets: [],
					scope: "workspace",
				}),
		],
		[
			"preset/list invalid role override key",
			() =>
				parsePresetListResponse({
					active: "fast",
					presets: [],
					roles: { custom: { role: "default", inherited: true } },
				}),
		],
		[
			"role/set effort",
			() =>
				parseRoleSetResponse({
					scope: "thread",
					role: "slow",
					effort: "turbo",
					inherited: false,
				}),
		],
		[
			"usage/read kind",
			() =>
				parseUsageReadResponse({
					reservePct: 10,
					totalCostUsd: "0",
					threadCostUsd: "0",
					quotas: [
						{ provider: "openai", status: "ok", usedPct: 0, kind: "raw" },
					],
				}),
		],
		[
			"usage/read window",
			() =>
				parseUsageReadResponse({
					reservePct: 10,
					totalCostUsd: "0",
					threadCostUsd: "0",
					quotas: [
						{
							provider: "openai",
							status: "ok",
							usedPct: 0,
							kind: "windows",
							windows: [{ label: "" }],
						},
					],
				}),
		],
		[
			"usage/read balance",
			() =>
				parseUsageReadResponse({
					reservePct: 10,
					totalCostUsd: "0",
					threadCostUsd: "0",
					quotas: [
						{
							provider: "openrouter",
							status: "ok",
							usedPct: 0,
							kind: "balance",
							balance: { amount: "10" },
						},
					],
				}),
		],
		[
			"recipe/run status",
			() =>
				parseRecipeRunResponse({
					runId: "r1",
					threadId: "t1",
					target: "review",
					status: "queued",
				}),
		],
	])("rejects malformed %s payload", (_name, parse) => {
		expect(parse).toThrow(InvalidPayload);
	});

	it("retains provider, mcp, and reporter targets in parseLoginProvidersResponse", () => {
		const parsed = parseLoginProvidersResponse({
			targets: [
				{
					target: { kind: "provider", id: "openai" },
					displayName: "OpenAI",
					signedIn: true,
					flows: ["browserCallback", "apiKey"],
				},
				{
					target: { kind: "mcp", name: "linear", threadId: "thread-7" },
					displayName: "Linear MCP",
					signedIn: false,
					flows: ["browserCallback"],
				},
				{
					target: { kind: "reporter", id: "sentry" },
					displayName: "Sentry",
					signedIn: false,
					flows: ["apiKey"],
				},
			],
		});
		expect(parsed).toEqual([
			{
				id: "openai",
				kind: "provider",
				target: { kind: "provider", id: "openai" },
				displayName: "OpenAI",
				signedIn: true,
				accountLabel: null,
				flows: ["browserCallback", "apiKey"],
				unavailableReason: null,
			},
			{
				id: "linear",
				kind: "mcp",
				target: { kind: "mcp", name: "linear", threadId: "thread-7" },
				displayName: "Linear MCP",
				signedIn: false,
				accountLabel: null,
				flows: ["browserCallback"],
				unavailableReason: null,
			},
			{
				id: "sentry",
				kind: "reporter",
				target: { kind: "reporter", id: "sentry" },
				displayName: "Sentry",
				signedIn: false,
				accountLabel: null,
				flows: ["apiKey"],
				unavailableReason: null,
			},
		]);
		expect(() =>
			parseLoginProvidersResponse({
				targets: [
					{
						target: { kind: "mcp" },
						displayName: "Nameless MCP",
						signedIn: false,
						flows: ["browserCallback"],
					},
				],
			}),
		).toThrow(InvalidPayload);
	});
});
