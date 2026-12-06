import { describe, expect, it } from "vitest";
import { RpcError } from "./protocol.js";
import {
	parseAdvisorStatusResponse,
	parseApprovalRequest,
	parseModelListResponse,
	parseNotification,
} from "./validation.js";

describe("notification validation", () => {
	it("parses a completed turn", () => {
		expect(
			parseNotification({
				method: "turn/completed",
				params: {
					threadId: "thread-1",
					turn: { id: "turn-1", status: "completed", items: [], error: null },
				},
			}),
		).toEqual({
			type: "turnCompleted",
			threadId: "thread-1",
			turn: {
				id: "turn-1",
				status: "completed",
				items: [],
				error: null,
				startedAtMs: null,
			},
		});
	});

	it("parses a completed agent item as a full replacement", () => {
		expect(
			parseNotification({
				method: "item/completed",
				params: {
					completedAtMs: 2,
					threadId: "thread-1",
					turnId: "turn-1",
					item: { type: "agentMessage", id: "item-1", text: "finished" },
				},
			}),
		).toEqual({
			type: "itemCompleted",
			threadId: "thread-1",
			turnId: "turn-1",
			item: {
				kind: "agentMessage",
				id: "item-1",
				text: "finished",
				complete: true,
			},
		});
	});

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

	it("parses advisor status rows", () => {
		expect(
			parseAdvisorStatusResponse([
				{
					name: "advisor",
					model: "gpt",
					status: "reviewing",
					notes: 2,
					usage: { inputTokens: 1, outputTokens: 2 },
				},
			]),
		).toEqual([
			{ name: "advisor", model: "gpt", status: "reviewing", notes: 2 },
		]);
		expect(() =>
			parseAdvisorStatusResponse([{ name: "a", status: "asleep", notes: 0 }]),
		).toThrow("invalid advisor status");
	});

	it("keeps the JSON-RPC error code on rejected calls", () => {
		const error = new RpcError(-32001, "advisor runtime is not available");
		expect(error.code).toBe(-32001);
		expect(error.message).toBe(
			"rpc error -32001: advisor runtime is not available",
		);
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

	it("parses a retry wait and rejects one without a count", () => {
		expect(
			parseNotification({
				method: "dalgona/retry/wait",
				params: { threadId: "thread-1", turnId: "turn-1", remainingMs: 59000 },
			}),
		).toEqual({
			type: "retryWait",
			threadId: "thread-1",
			turnId: "turn-1",
			remainingMs: 59000,
		});
		expect(
			parseNotification({
				method: "dalgona/retry/wait",
				params: { threadId: "thread-1", turnId: "turn-1" },
			}),
		).toBeNull();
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
	it("parses dalgona/tool/judged into a tool verdict", () => {
		expect(
			parseNotification({
				method: "dalgona/tool/judged",
				params: {
					threadId: "thread-1",
					turnId: "turn-3",
					itemId: "call-7",
					verdict: "flagged",
					summary: "Flagged: removed code",
					paths: ["internal/dal/model/retry.go"],
					by: "gpt-test",
				},
			}),
		).toEqual({
			type: "toolJudged",
			threadId: "thread-1",
			turnId: "turn-3",
			itemId: "call-7",
			review: {
				verdict: "flagged",
				summary: "Flagged: removed code",
				by: "gpt-test",
			},
		});
	});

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
	it("reads text and image from the server", () => {
		const [model] = parseModelListResponse({
			data: [
				{ id: "vision", model: "vision", inputModalities: ["text", "image"] },
			],
		});
		expect(model?.inputModalities).toEqual(["text", "image"]);
	});

	it("treats a model without inputModalities as text only", () => {
		const [model] = parseModelListResponse({
			data: [{ id: "plain", model: "plain" }],
		});
		expect(model?.inputModalities).toEqual(["text"]);
	});
});
