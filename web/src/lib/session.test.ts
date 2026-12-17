import {
	afterEach,
	beforeEach,
	describe,
	expect,
	type Mock,
	test,
	vi,
} from "vitest";
import batch from "../../../internal/dal/tool/ask/testdata/transitions/client-batch.json";
import { RpcError } from "./protocol";
import { parseQuestionRequest } from "./question";
import { newOperationId } from "./session/turns";
import { type RpcPort, Session } from "./session.svelte";
import type {
	AppNotification,
	ApprovalRequest,
	JsonValue,
	QuestionRequest,
	RequestId,
	RpcHandlers,
} from "./types";
import { QUESTION_METHOD } from "./types";
import { parseNotification, parseThreadStartResponse } from "./validation";

type Answer = (params: JsonValue) => JsonValue;

const location = {
	hash: "#token=abc",
	host: "localhost:7437",
	pathname: "/",
	protocol: "http:",
	search: "",
};

function turnOutcome(session: Session, threadId: string) {
	return session.threadTurnOutcomes.get(threadId);
}

function threadIdOf(params: JsonValue): string {
	if (
		typeof params !== "object" ||
		params === null ||
		!("threadId" in params)
	) {
		return "";
	}
	const { threadId: id } = params;
	return typeof id === "string" ? id : "";
}

function thread(id: string, turns: JsonValue): Record<string, JsonValue> {
	return {
		id,
		updatedAt: 1,
		status: { type: "idle" },
		turns,
		cwd: "/work",
	};
}

function asObject<T extends object>(value: unknown): value is T {
	return typeof value === "object" && value !== null && !Array.isArray(value);
}

function threadListPage(
	params: JsonValue,
	rows: readonly JsonValue[],
): JsonValue {
	const offset =
		asObject<{ readonly cursor?: JsonValue }>(params) && "cursor" in params
			? Number(params.cursor)
			: 0;
	const end = offset + 100;
	return {
		data: rows.slice(offset, end),
		nextCursor: end < rows.length ? String(end) : null,
	};
}

function resumeAnswer(
	runningThread: string,
): (params: JsonValue) => Record<string, JsonValue> {
	return (params) => {
		const id = threadIdOf(params);
		const turns: JsonValue =
			id === runningThread
				? [{ id: "turn-1", status: "inProgress", items: [] }]
				: [];
		return {
			thread: thread(id, turns),
			model: "gpt-test",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "workspace-write",
			cwd: "/work",
		};
	};
}

const notificationSetting = {
	key: "notifications",
	value: true,
	defaultValue: true,
	options: [true, false],
};

function answers(runningThread: string): Record<string, Answer> {
	return {
		initialize: () => ({
			userAgent: "dalgona/0.1.0",
			codexHome: "/home/dev/.codex",
			platformFamily: "linux",
			platformOs: "linux",
		}),
		"thread/list": () => ({
			data: [thread("t1", []), thread("t2", [])],
			nextCursor: null,
		}),
		"model/list": () => ({ data: [] }),
		"config/read": () => ({ config: { model: "gpt-test" }, origins: {} }),
		"dalgona/keywords/list": () => [],
		"thread/resume": resumeAnswer(runningThread),
		"thread/read": (params) => ({ thread: thread(threadIdOf(params), []) }),
		"dalgona/advisor/status": () => [],
		"dalgona/settings/read": () => ({
			version: "a".repeat(64),
			settings: [
				{
					key: "theme",
					value: "soft-night",
					defaultValue: "auto",
					options: [
						"auto",
						"auto-soft",
						"night",
						"soft-night",
						"day",
						"soft-day",
					],
				},
				notificationSetting,
			],
		}),
	};
}

type OpenMode = "open" | "refuse" | Promise<void>;

class FakePort implements RpcPort {
	private readonly log: string[] = [];
	private readonly handlers: RpcHandlers;
	private readonly table: Record<string, Answer>;
	private readonly mode: OpenMode;

	constructor(
		handlers: RpcHandlers,
		table: Record<string, Answer>,
		mode: OpenMode = "open",
	) {
		this.handlers = handlers;
		this.table = table;
		this.mode = mode;
	}

	get calls(): readonly string[] {
		return this.log;
	}

	async open(): Promise<void> {
		if (this.mode === "refuse") {
			this.handlers.onStateChange("connecting");
			this.handlers.onError("websocket error");
			this.handlers.onStateChange("disconnected");
			throw new Error("connection closed");
		}
		if (this.mode !== "open") await this.mode;
		this.handlers.onStateChange("connected");
	}

	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> {
		this.log.push(method);
		const answer = this.table[method];
		if (answer === undefined) {
			return Promise.reject(new Error(`no answer for ${method}`));
		}
		return Promise.resolve(parse(answer(params)));
	}

	notify(_method: string, _params: JsonValue): void {}

	deliver(notification: AppNotification): void {
		this.handlers.onNotification(notification);
	}
	request(request: ApprovalRequest): void {
		this.handlers.onRequest(request);
	}
	question(request: QuestionRequest): void {
		this.handlers.onQuestion(request);
	}
	readonly responses: [RequestId, JsonValue][] = [];

	respond(id: RequestId, result: JsonValue): void {
		this.responses.push([id, result]);
	}

	close(): void {}

	drop(): void {
		this.handlers.onStateChange("disconnected");
	}
}

function fakeDial(
	runningThread: string,
	overrides: Record<string, Answer> = {},
	mode: (index: number) => OpenMode = () => "open",
): {
	dial: (url: string, handlers: RpcHandlers) => RpcPort;
	ports: FakePort[];
} {
	const ports: FakePort[] = [];
	const dial = (_url: string, handlers: RpcHandlers): RpcPort => {
		const port = new FakePort(
			handlers,
			{
				...answers(runningThread),
				...overrides,
			},
			mode(ports.length),
		);
		ports.push(port);
		return port;
	};
	return { dial, ports };
}

async function waitForThread(
	session: Session,
	threadId: string,
): Promise<void> {
	await vi.waitFor(() => {
		expect(session.activeThreadId).toBe(threadId);
		expect(session.loadingTranscript).toBe(false);
	});
}

async function openThread(session: Session, threadId: string): Promise<void> {
	await vi.waitFor(() => {
		expect(session.loadingThreads).toBe(false);
		expect(session.threads.some((entry) => entry.id === threadId)).toBe(true);
	});
	await session.selectThread(threadId);
	await waitForThread(session, threadId);
}

function configFixture(): { read: Answer; write: Answer } {
	let model = "gpt-config";
	let effort: string | null = "low";
	const read: Answer = () => ({
		config: {
			model,
			approval_policy: "never",
			sandbox_mode: "workspace-write",
			model_reasoning_effort: effort,
		},
		origins: {},
	});
	const write: Answer = (params) => {
		const edits =
			asObject<{ readonly edits?: JsonValue }>(params) && "edits" in params
				? params.edits
				: null;
		if (Array.isArray(edits)) {
			for (const edit of edits) {
				if (typeof edit !== "object" || edit === null) continue;
				if (!("keyPath" in edit) || !("value" in edit)) continue;
				if (edit.keyPath === "model" && typeof edit.value === "string") {
					model = edit.value;
				}
				if (edit.keyPath === "model_reasoning_effort") {
					effort = typeof edit.value === "string" ? edit.value : null;
				}
			}
		}
		return {};
	};
	return { read, write };
}

function effectiveStatusResume(params: JsonValue): JsonValue {
	const id = threadIdOf(params);
	if (id === "t2") {
		return {
			thread: thread("t2", []),
			model: "gpt-t2",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "read-only",
			reasoningEffort: "low",
			cwd: "/work",
		};
	}
	return {
		thread: thread(id, []),
		model: "gpt-thread",
		approvalsReviewer: "user",
		modelProvider: "openai",
		approvalPolicy: "untrusted",
		sandbox: "dangerFullAccess",
		reasoningEffort: "medium",
		cwd: "/work",
	};
}

function statusNotice(seq: number, status: string): AppNotification {
	const parsed = parseNotification({
		method: "thread/status/changed",
		params: { threadId: "t1", seq, status: { type: status } },
	});
	if (parsed === null) throw new Error("status notice did not parse");
	return parsed;
}

function patchNotice(
	threadId: string,
	itemId: string,
	path: string,
): AppNotification {
	const parsed = parseNotification({
		method: "item/fileChange/patchUpdated",
		params: {
			threadId,
			turnId: "turn-1",
			itemId,
			changes: [
				{
					path,
					kind: { type: "update" },
					diff: `--- a/${path}\n+++ b/${path}\n@@ -1 +1 @@\n-old\n+new\n`,
					additions: 1,
					deletions: 1,
				},
			],
		},
	});
	if (parsed === null) throw new Error("patch notice did not parse");
	return parsed;
}

function resolvedNotice(
	threadId: string,
	requestId: string,
	resolution?: string,
): AppNotification {
	const parsed = parseNotification({
		method: "serverRequest/resolved",
		params:
			resolution === undefined
				? { threadId, requestId }
				: { threadId, requestId, resolution },
	});
	if (parsed === null) throw new Error("resolved notice did not parse");
	return parsed;
}

function correctionNotice(
	threadId: string,
	requestId: string,
): AppNotification {
	const parsed = parseNotification({
		method: "warning",
		params: {
			threadId,
			requestId,
			message: "invalid text: answers.q1.answers[1]: disallowed_control",
			reason: "disallowed_control",
			field: "answers.q1.answers[1]",
		},
	});
	if (parsed === null) throw new Error("warning notice did not parse");
	return parsed;
}

function userItem(id: string, text: string): AppNotification {
	const parsed = parseNotification({
		method: "item/completed",
		params: {
			completedAtMs: 1,
			item: { id, type: "userMessage", content: [{ type: "text", text }] },
			threadId: "t1",
			turnId: "turn-1",
		},
	});
	if (parsed === null) throw new Error("user item did not parse");
	return parsed;
}

function fileApproval(
	id: string,
	threadId: string,
	itemId: string,
): ApprovalRequest {
	return {
		id,
		method: "item/fileChange/requestApproval",
		threadId,
		turnId: "turn-1",
		itemId,
		title: "Apply file changes?",
		detail: "",
		reason: null,
	};
}

function paths(changes: readonly { readonly path: string }[]): string[] {
	return changes.map((change) => change.path);
}

describe("session", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("applies the theme the server reports", async () => {
		const applied: string[] = [];
		const { dial } = fakeDial("t1");
		const session = new Session(dial, (setting) => applied.push(setting));
		session.start(location);
		await vi.waitFor(() => {
			expect(applied).toEqual(["soft-night"]);
		});
		session.stop();
	});

	test("discards search results from a connection that changed while the search ran", async () => {
		let dropDuringSearch = false;
		const hit = {
			threadId: "t2",
			name: "Two",
			preview: "two",
			snippet: "two",
			matches: 1,
			seq: 0,
			cwd: "/work",
			kind: "thread",
			updatedAt: 1,
		};
		const { dial, ports } = fakeDial("none", {
			"dalgona/thread/search": () => {
				if (dropDuringSearch) ports[0]?.drop();
				return { data: [hit] };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const signal = new AbortController().signal;
		expect(await session.searchThreads("two", signal)).toEqual([
			{
				threadId: "t2",
				name: "Two",
				preview: "two",
				snippet: "two",
				matches: 1,
			},
		]);
		dropDuringSearch = true;
		await expect(session.searchThreads("two", signal)).rejects.toThrow(
			"Connection changed",
		);
		session.stop();
	});

	test("loads the list and opens no thread", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.threads.map((entry) => entry.id)).toEqual(["t1", "t2"]);
			expect(ports[0]?.calls).toContain("dalgona/settings/read");
		});
		expect(session.activeThreadId).toBeNull();
		expect(session.loadingTranscript).toBe(false);
		expect(ports[0]?.calls).not.toContain("thread/resume");
		expect(ports[0]?.calls).not.toContain("thread/read");
		session.stop();
	});

	test("clearing context keeps the open thread, transcript and settings", async () => {
		const cleared: string[] = [];
		const { dial } = fakeDial("none", {
			"thread/clear": (params) => {
				cleared.push(threadIdOf(params));
				return {};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await expect(session.clearContext()).rejects.toThrow("No thread is open");
		await openThread(session, "t1");
		const transcript = session.transcript;
		const settings = session.settingValues;

		await session.clearContext();
		expect(cleared).toEqual(["t1"]);
		expect(session.notices.at(-1)?.text).toBe(
			"Context cleared; thread history kept",
		);
		expect(session.activeThreadId).toBe("t1");
		expect(session.transcript).toBe(transcript);
		expect(session.settingValues).toBe(settings);
		session.stop();
	});

	test("duplicate starts issue only one thread/start until it settles", async () => {
		const start = vi.fn(() => resumeAnswer("none")({ threadId: "new" }));
		const { dial, ports } = fakeDial("none", { "thread/start": start });
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.threads).toHaveLength(2));
		const gate = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "thread/start", gate.promise);
		const first = session.createThread();
		const duplicate = session.createThread();
		gate.resolve();
		await Promise.all([first, duplicate]);
		session.stop();
		expect(start).toHaveBeenCalledOnce();
	});

	test("a pending start cannot hide the refreshed row of the previous thread", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({ data: [{ ...thread("t1", []), cwd: "/fresh" }] }),
			"thread/start": () => resumeAnswer("none")({ threadId: "new" }),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const list = Promise.withResolvers<void>();
		const start = Promise.withResolvers<void>();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		holdMethod(port, "thread/list", list.promise);
		holdMethod(port, "thread/start", start.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		const starting = session.createThread();
		list.resolve();
		await connecting;
		start.resolve();
		await starting;
		expect(session.threads.find((row) => row.id === "t1")?.cwd).toBe("/fresh");
		expect(session.activeThreadId).toBe("new");
		session.stop();
	});

	test("a late reconnect page does not repeat a successful manual resume", async () => {
		let first = true;
		const { dial, ports } = fakeDial("t1", {
			"thread/list": () => {
				const data = [thread(first ? "t1" : "t2", [])];
				first = false;
				return { data, nextCursor: "older" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const list = Promise.withResolvers<void>();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		holdMethod(port, "thread/list", list.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		await session.selectThread("t1");
		list.resolve();
		await connecting;
		expect(session.threads.map((row) => row.id)).toContain("t1");
		expect(port.calls.filter((call) => call === "thread/resume")).toHaveLength(
			1,
		);
		session.stop();
	});

	test("a missing model directs the first start to the model picker without RPC diagnostics", async () => {
		const { dial } = fakeDial("none", {
			"thread/start": () => {
				throw new RpcError(
					-32600,
					"agent: no model is configured; pick one with /model",
				);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.connection).toBe("connected"));
		await session.createThread();
		expect(noticeTexts(session)).toContain(
			"Unable to start thread: No model is configured. Choose one with /model or select a preset with /preset.",
		);
		session.stop();
	});

	test("a failed start during reconnect still resumes the open thread", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/start": () => {
				throw new Error("start failed");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const list = Promise.withResolvers<void>();
		const start = Promise.withResolvers<void>();
		const connecting = session.connect();
		const port = portAt(ports, 1);
		holdMethod(port, "thread/list", list.promise);
		holdMethod(port, "thread/start", start.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		const starting = session.createThread();
		list.resolve();
		await connecting;
		start.resolve();
		await starting;
		expect(port.calls).toContain("thread/resume");
		expect(noticeTexts(session)).toContain(
			"Unable to start thread: start failed.",
		);
		expect(session.activeThreadId).toBe("t1");
		session.stop();
	});

	test("a late first page keeps the newly started thread and cursor", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({ data: [thread("t1", [])], nextCursor: "older" }),
			"thread/start": () => resumeAnswer("none")({ threadId: "new" }),
		});
		const session = new Session(dial);
		const list = Promise.withResolvers<void>();
		session.start(location);
		const port = portAt(ports, 0);
		holdMethod(port, "thread/list", list.promise);
		await vi.waitFor(() => expect(session.loadingThreads).toBe(true));
		await session.createThread();
		list.resolve();
		await vi.waitFor(() => expect(session.loadingThreads).toBe(false));
		expect(session.threads.map((entry) => entry.id)).toEqual(["new", "t1"]);
		expect(session.nextThreadCursor).toBe("older");
		expect(port.calls).not.toContain("thread/resume");
		session.stop();
	});

	test.each(["selection", "reconnect"])(
		"%s releases a pending start and its late reply cannot finish a newer start",
		async (replacement) => {
			const { dial, ports } = fakeDial("none", {
				"thread/start": () => resumeAnswer("none")({ threadId: "new" }),
			});
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => expect(session.threads).toHaveLength(2));
			const first = Promise.withResolvers<void>();
			holdMethod(portAt(ports, 0), "thread/start", first.promise);
			const stale = session.createThread();
			expect(session.startingThread).toBe(true);

			const replacing =
				replacement === "selection"
					? session.selectThread("t2")
					: session.connect();
			expect(session.startingThread).toBe(false);
			await replacing;
			const second = Promise.withResolvers<void>();
			const port = portAt(ports, ports.length - 1);
			holdMethod(port, "thread/start", second.promise);
			const current = session.createThread();
			first.resolve();
			await stale;
			expect(session.startingThread).toBe(true);
			expect(session.activeThreadId).toBe(
				replacement === "selection" ? "t2" : null,
			);

			second.resolve();
			await current;
			expect(session.startingThread).toBe(false);
			expect(session.activeThreadId).toBe("new");
			session.stop();
		},
	);

	test("reopens the stored active thread", async () => {
		const resumed: string[] = [];
		const { dial, ports } = fakeDial("none", {
			"thread/resume": (params) => {
				resumed.push(threadIdOf(params));
				return resumeAnswer("none")(params);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t2");
		expect(resumed).toEqual(["t2"]);

		session.start(location);
		await vi.waitFor(() => {
			expect(ports).toHaveLength(2);
			expect(resumed).toEqual(["t2", "t2"]);
		});
		await waitForThread(session, "t2");
		session.stop();
	});

	test("requests the thread list with only its limit", async () => {
		const requests: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/list": (params) => {
				requests.push(params);
				return { data: [thread("t1", [])], nextCursor: null };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.threads).toHaveLength(1);
		});
		expect(requests).toEqual([{ limit: 100 }]);
		expect(requests[0]).not.toHaveProperty("sortKey");
		expect(requests[0]).not.toHaveProperty("sortDirection");
		session.stop();
	});

	test.each(["notice", "sidebar"])(
		"clears the page error after a retry from the %s",
		async (source) => {
			const requests: JsonValue[] = [];
			const { dial, ports } = fakeDial("t1", {
				"thread/list": (params) => {
					requests.push(params);
					if (requests.length === 1)
						return { data: [thread("t1", [])], nextCursor: "older" };
					if (requests.length === 2) throw new Error("temporarily unavailable");
					return { data: [thread("t2", [])], nextCursor: "oldest" };
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			await session.loadMoreThreads();
			expect(session.threads.map((entry) => entry.id)).toEqual(["t1"]);
			const retry = session.notices.find((notice) =>
				notice.text.includes("temporarily unavailable"),
			)?.actions[0];
			expect(retry?.label).toBe("Try again");
			if (source === "notice") retry?.run();
			else await session.loadMoreThreads();
			await vi.waitFor(() => expect(session.nextThreadCursor).toBe("oldest"));
			expect(
				session.notices.some((notice) =>
					notice.text.includes("temporarily unavailable"),
				),
			).toBe(false);
			retry?.run();
			expect(requests).toEqual([
				{ limit: 100 },
				{ limit: 100, cursor: "older" },
				{ limit: 100, cursor: "older" },
			]);
			expect(session.threads.map((entry) => entry.id)).toEqual(["t1", "t2"]);
			expect(
				ports[0]?.calls.filter((method) => method === "thread/resume"),
			).toHaveLength(1);
			expect(session.activeThreadId).toBe("t1");
			session.stop();
		},
	);

	test.each(["overlap", "last page", "updated first page"])(
		"finds a thread promoted ahead of two loaded pages on %s",
		async (boundary) => {
			let ids = Array.from({ length: 302 }, (_, index) => String(index + 1));
			const updated = new Set<string>();
			const { dial } = fakeDial("none", {
				"thread/list": (params) =>
					threadListPage(
						params,
						ids.map((id) => ({
							...thread(id, []),
							updatedAt: updated.has(id) ? 2 : 1,
						})),
					),
			});
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => expect(session.nextThreadCursor).toBe("100"));
			await session.loadMoreThreads();
			if (boundary === "updated first page") {
				const head = ids.slice(0, 100);
				for (const id of head) updated.add(id);
				ids = [...head, "302", ...ids.slice(101, -1)];
			} else {
				ids = ["302", ...ids.slice(0, -1)];
				if (boundary === "last page") ids = ids.filter((id) => id !== "1");
			}
			await session.loadMoreThreads();
			if (boundary === "overlap")
				expect(session.threads.some((entry) => entry.id === "302")).toBe(true);
			expect(session.nextThreadCursor).toBe("300");
			await session.loadMoreThreads();
			const visible = new Set(session.threads.map((entry) => entry.id));
			expect(ids.filter((id) => !visible.has(id))).toEqual([]);
			expect(session.threads).toHaveLength(visible.size);
			expect(session.nextThreadCursor).toBeNull();
			session.stop();
		},
	);

	test("checks only the first page when an unchanged history reaches its last page", async () => {
		const rows = Array.from({ length: 1001 }, (_, index) =>
			thread(String(index + 1), []),
		);
		const requests: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/list": (params) => {
				requests.push(params);
				return threadListPage(params, rows);
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.nextThreadCursor).toBe("100"));
		for (let offset = 100; offset < 1000; offset += 100)
			await session.loadMoreThreads();
		expect(requests).toHaveLength(10);
		requests.length = 0;
		await session.loadMoreThreads();
		expect(requests).toEqual([{ limit: 100, cursor: "1000" }, { limit: 100 }]);
		expect(session.threads).toHaveLength(1001);
		expect(session.nextThreadCursor).toBeNull();
		session.stop();
	});

	test("discards an older page that arrives after reconnect", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": (params) => {
				if (
					typeof params === "object" &&
					params !== null &&
					!Array.isArray(params) &&
					"cursor" in params
				) {
					const { cursor } = params;
					if (cursor === "older") {
						return { data: [thread("t-stale", [])], nextCursor: "stale" };
					}
				}
				return { data: [thread("t1", [])], nextCursor: "older" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.loadingThreads).toBe(false);
			expect(session.nextThreadCursor).toBe("older");
		});
		const firstPort = ports[0];
		if (firstPort === undefined) throw new Error("no port");
		const gate = Promise.withResolvers<void>();
		holdMethod(firstPort, "thread/list", gate.promise);
		const loading = session.loadMoreThreads();
		await session.connect();
		await vi.waitFor(() => {
			expect(ports).toHaveLength(2);
			expect(session.loadingThreads).toBe(false);
			expect(session.nextThreadCursor).toBe("older");
		});
		gate.resolve();
		await loading;
		expect(session.nextThreadCursor).toBe("older");
		expect(session.threads.map((entry) => entry.id)).toEqual(["t1"]);
		session.stop();
	});

	test.each(["resolves", "fails"])(
		"a new connection discards a thread resume that %s after it",
		async (outcome) => {
			const { dial, ports } = fakeDial("t2");
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => {
				expect(session.loadingThreads).toBe(false);
				expect(session.threads.map((entry) => entry.id)).toEqual(["t1", "t2"]);
			});
			const port = ports[0];
			if (port === undefined) throw new Error("no port");
			const held = Promise.withResolvers<JsonValue>();
			const answer = port.call.bind(port);
			vi.spyOn(port, "call").mockImplementation((method, params, parse) =>
				method === "thread/resume"
					? held.promise.then(parse)
					: answer(method, params, parse),
			);
			const resuming = session.selectThread("t2");
			await session.connect();
			expect(session.loadingTranscript).toBe(false);
			await vi.waitFor(() => {
				expect(ports).toHaveLength(2);
				expect(ports[1]?.calls).toContain("dalgona/settings/read");
				expect(session.loadingThreads).toBe(false);
			});
			const transcript = session.transcript;
			const notices = session.notices;
			const threads = session.threads;
			if (outcome === "resolves") {
				held.resolve(resumeAnswer("t2")({ threadId: "t2" }));
			} else {
				held.reject(new RpcError(-32602, "unknown thread"));
			}
			await resuming;
			expect(session.activeThreadId).toBeNull();
			expect(session.transcript).toBe(transcript);
			expect(session.notices).toBe(notices);
			expect(session.threads).toBe(threads);
			expect(ports[1]?.calls).not.toContain("thread/resume");
			session.stop();
		},
	);

	test("a model accepts images only when its input modalities list image", async () => {
		const { dial } = fakeDial("none", {
			"model/list": () => ({
				data: [
					{ id: "text-only", model: "text-only", inputModalities: ["text"] },
					{
						id: "vision",
						model: "vision",
						inputModalities: ["text", "image"],
					},
					{ id: "undeclared", model: "undeclared" },
				],
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.models).toHaveLength(3));
		const accepts = (model: string): boolean => {
			session.selectedModel = model;
			return session.modelAcceptsImages;
		};
		expect(accepts("text-only")).toBe(false);
		expect(accepts("vision")).toBe(true);
		expect(accepts("undeclared")).toBe(false);
		expect(accepts("not-listed")).toBe(true);
		session.stop();
	});

	test("lists each sent message once in the history", async () => {
		const { dial, ports } = fakeDial("none", {
			"turn/start": () => ({
				turn: { id: "turn-1", status: "inProgress", items: [] },
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.sendMessage("first");
		await session.sendMessage("second");
		ports[0]?.deliver(userItem("u-1", "first"));
		ports[0]?.deliver(userItem("u-2", "second"));
		expect(session.history).toEqual(["first", "second"]);
		session.stop();
	});

	test("queue refuses a 33rd follow-up without replacing earlier messages", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const messages = Array.from({ length: 32 }, (_, i) => String(i));
		for (const text of messages) session.queueFollowup(text);
		session.queueFollowup("overflow");
		expect(session.queuedFollowups).toEqual(messages);
		expect(session.notices.at(-1)?.text).toBe(
			"Follow-up queue is full (32); wait for the active turn or press Esc",
		);
		session.stop();
	});

	test("failed interrupt names the failure and cause", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.interruptTurn();
		expect(session.notices.at(-1)?.text).toBe(
			"Interrupt failed: no answer for turn/interrupt.",
		);
		session.stop();
	});

	test("editing a follow-up returns its text and drops only that entry", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		for (const text of ["a", "b", "c"]) session.queueFollowup(text);
		expect(session.editFollowup(1)).toBe("b");
		expect(session.queuedFollowups).toEqual(["a", "c"]);
		session.stop();
	});

	test("removing a follow-up drops only that entry", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		for (const text of ["a", "b", "c"]) session.queueFollowup(text);
		session.removeFollowup(1);
		expect(session.queuedFollowups).toEqual(["a", "c"]);
		session.stop();
	});

	test("steering a follow-up removes only that entry and sends its text via turn/steer", async () => {
		const steered: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"turn/steer": (params) => {
				steered.push(params);
				return { turnId: "turn-1" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		for (const text of ["first", "urgent", "last"]) session.queueFollowup(text);
		session.steerFollowup(1);
		await vi.waitFor(() => expect(steered).toHaveLength(1));
		expect(session.queuedFollowups).toEqual(["first", "last"]);
		expect(steered).toEqual([
			{
				threadId: "t1",
				expectedTurnId: "turn-1",
				input: [{ type: "text", text: "urgent", text_elements: [] }],
			},
		]);
		session.stop();
	});

	test("opening another thread discards queued follow-ups", async () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		session.queueFollowup("later");
		expect(session.queuedFollowups).toEqual(["later"]);

		await session.selectThread("t2");
		expect(session.activeThreadId).toBe("t2");
		expect(session.queuedFollowups).toEqual([]);
		session.stop();
	});

	test("clears the open thread and transcript when resume finds no thread", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/resume": (params) => {
				if (threadIdOf(params) === "t2")
					throw new RpcError(-32602, "unknown thread t2");
				return {
					...resumeAnswer("none")(params),
					thread: thread("t1", [
						{
							id: "turn-1",
							status: "completed",
							items: [
								{
									id: "i1",
									type: "userMessage",
									content: [{ type: "text", text: "hi" }],
								},
							],
						},
					]),
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(session.transcript.items).toHaveLength(1);
		expect(session.fileSearchRoot).not.toBeNull();
		await session.selectThread("t2");
		await vi.waitFor(() => {
			expect(session.activeThreadId).toBeNull();
			expect(session.transcript.threadId).toBeNull();
			expect(session.transcript.items).toEqual([]);
		});
		expect(session.fileSearchRoot).toBeNull();
		expect(await session.searchFiles("mod")).toEqual([]);
		expect(ports[0]?.calls).not.toContain("fuzzyFileSearch");
		session.stop();
	});

	test("forgets a file change's diff once its approval resolves", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.deliver(patchNotice("t1", "fc-9", "a.txt"));
		port.request(fileApproval("req-1", "t1", "fc-9"));
		expect(paths(session.approvalChanges)).toEqual(["a.txt"]);
		port.deliver(resolvedNotice("t1", "req-1"));
		port.request(fileApproval("req-2", "t1", "fc-9"));
		expect(paths(session.approvalChanges)).toEqual([]);
		session.stop();
	});

	test("shows the file change of the approval's turn when item ids repeat", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		for (const [turnId, path] of [
			["turn-1", "old.txt"],
			["turn-2", "new.txt"],
		]) {
			const parsed = parseNotification({
				method: "item/completed",
				params: {
					completedAtMs: 1,
					item: {
						id: "fc-9",
						type: "fileChange",
						status: "inProgress",
						changes: [{ path, kind: { type: "update" }, diff: "@@\n+x\n" }],
					},
					threadId: "t1",
					turnId,
				},
			});
			if (parsed === null) throw new Error("file change did not parse");
			port.deliver(parsed);
		}
		port.request({ ...fileApproval("req-1", "t1", "fc-9"), turnId: "turn-2" });
		expect(paths(session.approvalChanges)).toEqual(["new.txt"]);
		session.stop();
	});

	test("negotiates structured Ask on every connection and isolates old senders and corrections", async () => {
		const { initialize: handshake } = answers("t1");
		if (!handshake) throw new Error("no initialize handler");
		const initialize = vi.fn(handshake);
		const { dial, ports } = fakeDial("t1", { initialize });
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const first = portAt(ports, 0);
		const old = parseQuestionRequest("ask-id", batch);
		const replay = parseQuestionRequest("ask-id", {
			...batch,
			serverTime: batch.serverTime + 45000,
		});
		if (!old || !replay) throw new Error("missing structured offer");
		first.question(old);
		const choices = [
			{ picked: ["o2"], other: "" },
			{ picked: [], other: "", text: "7" },
			{ picked: [], other: "", skipped: true },
		];
		session.answerQuestion(old, choices);
		first.drop();
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.requests).toEqual([]);
		await session.connect();
		expect(initialize.mock.calls.map(([params]) => params)).toEqual([
			expect.objectContaining({ capabilities: { structuredAsk: true } }),
			expect.objectContaining({ capabilities: { structuredAsk: true } }),
		]);
		const second = portAt(ports, 1);
		second.question(replay);
		session.answerQuestion(old, choices);
		session.cancelQuestion(old);
		expect(second.responses).toEqual([]);
		session.answerQuestion(replay, choices);
		const warning: AppNotification = {
			type: "requestWarning",
			threadId: "t1",
			requestId: "ask-id",
			field: "answers.q2.text",
			reason: "invalid_answer",
			message: "Change this number.",
		};
		first.deliver(warning);
		second.deliver({ ...warning, threadId: "t2" });
		second.deliver({ ...warning, field: "answers.q9.text" });
		session.cancelQuestion(replay);
		expect(second.responses).toEqual([
			[
				"ask-id",
				{ answers: { q1: { picks: ["o2"] }, q2: { text: "7" }, q3: {} } },
			],
		]);
		second.deliver(warning);
		expect(session.questionSubmissions.get("ask-id")?.correction?.field).toBe(
			"answers.q2.text",
		);
		second.deliver(resolvedNotice("t1", "ask-id", "answered"));
		session.answerQuestion(replay, choices);
		expect(second.responses).toHaveLength(1);
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.notices.at(-1)?.text).toBe("Question answered");
		session.stop();
	});

	test("blocks answers and dismissal at and after zero until the host resolves the offer", async () => {
		vi.useFakeTimers();
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		try {
			await startConnected(session);
			await session.selectThread("t1");
			const port = portAt(ports, 0);
			vi.advanceTimersByTime(3000);
			const request = parseQuestionRequest("ask-id", {
				...batch,
				serverTime: batch.expiresAt - 1500,
				questions: batch.questions.slice(0, 1),
			});
			if (!request) throw new Error("invalid offer");
			port.question(request);
			const draft = session.questionDrafts.get(request.id);
			if (!draft) throw new Error("missing question draft");
			const answer = { picked: ["o1"], other: "", note: "unsent" };
			draft.change(answer);

			vi.advanceTimersByTime(1500);
			session.answerQuestion(request, draft.answers);
			session.cancelQuestion(request);
			vi.advanceTimersByTime(1);
			session.cancelQuestion(request);
			session.answerQuestion(request, draft.answers);
			expect(port.responses).toEqual([]);
			expect(session.questionSubmissions.has(request.id)).toBe(false);
			expect(session.questionDrafts.get(request.id)?.answer).toEqual(answer);
			expect(session.currentRequest).toBe(request);

			port.deliver(resolvedNotice("t1", "ask-id", "answered"));
			expect(session.currentRequest).toBeNull();
			expect(session.questionDrafts.has(request.id)).toBe(false);
			expect(session.questionFacts.get('["turn-1","ask-batch"]')).toEqual({
				count: 1,
				resolution: "answered",
			});
		} finally {
			session.stop();
			vi.useRealTimers();
		}
	});

	test("marks the transcript row Timed out when the question times out", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.question(question("req-1"));
		expect(session.requests).toHaveLength(1);
		port.deliver(resolvedNotice("t1", "req-1", "timedOut"));
		expect(session.requests).toHaveLength(0);
		expect(session.questionFacts.get('["turn-1","call-1"]')).toEqual({
			count: 1,
			resolution: "timedOut",
		});
		expect(session.notices.at(-1)?.text).toBe("Question timed out");
		port.question({ ...question("req-2"), turnId: "turn-2" });
		port.deliver(resolvedNotice("t1", "req-2", "answered"));
		expect(session.questionFacts.get('["turn-1","call-1"]')).toEqual({
			count: 1,
			resolution: "timedOut",
		});
		expect(session.questionFacts.get('["turn-2","call-1"]')).toEqual({
			count: 1,
			resolution: "answered",
		});
		session.stop();
	});

	test("question facts stay with the receiving thread and exclude private values", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const key = '["turn-1","call-1"]';
		port.question(question("req-1"));
		port.deliver(resolvedNotice("t2", "req-1", "answered"));
		expect(session.requests.map((r) => r.id)).toEqual(["req-1"]);
		expect(session.questionFacts.get(key)).toStrictEqual({
			count: 1,
			resolution: null,
		});
		port.deliver(resolvedNotice("t1", "req-1", "timedOut"));
		port.question({ ...question("req-2"), threadId: "t2" });
		port.deliver(resolvedNotice("t2", "req-2", "answered"));
		expect(session.questionFacts.get(key)).toStrictEqual({
			count: 1,
			resolution: "timedOut",
		});
		await openThread(session, "t2");
		expect(session.questionFacts.get(key)).toStrictEqual({
			count: 1,
			resolution: "answered",
		});
		session.stop();
	});

	test("keeps a submitted question until it resolves and takes one response per warning", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		const request = question("req-1");
		port.question(request);
		port.question(question("req-2"));
		const typed = [{ picked: ["Postgres"], other: "bad\u0000" }];
		session.answerQuestion(request, typed);
		session.answerQuestion(request, [{ picked: [], other: "again" }]);
		session.cancelQuestion(request);
		expect(port.responses).toEqual([
			["req-1", { answers: { q1: { answers: ["Postgres", "bad\u0000"] } } }],
		]);
		expect(session.requests.map((entry) => entry.id)).toEqual([
			"req-1",
			"req-2",
		]);
		port.deliver(correctionNotice("t1", "req-2"));
		port.deliver(correctionNotice("t2", "req-1"));
		expect(session.questionSubmissions.get("req-1")).toEqual({
			selections: typed,
			correction: null,
		});
		expect(session.questionSubmissions.has("req-2")).toBe(false);
		port.deliver(correctionNotice("t1", "req-1"));
		expect(session.questionSubmissions.get("req-1")).toEqual({
			selections: typed,
			correction: {
				field: "answers.q1.answers[1]",
				reason: "disallowed_control",
				message: "invalid text: answers.q1.answers[1]: disallowed_control",
			},
		});
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "good" }]);
		expect(port.responses.at(-1)).toEqual([
			"req-1",
			{ answers: { q1: { answers: ["Postgres", "good"] } } },
		]);
		port.deliver(resolvedNotice("t1", "req-1", "answered"));
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-2"]);
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.notices.at(-1)?.text).toBe("Question answered");
		port.deliver(correctionNotice("t1", "req-1"));
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-2"]);
		expect(session.questionSubmissions.size).toBe(0);
		port.deliver(resolvedNotice("t1", "req-2", "answered"));
		expect(session.notices.at(-1)?.text).toBe(
			"Question answered in another window",
		);
		expect(port.responses).toHaveLength(2);
		session.stop();
	});

	test("keeps a dismissed question until it resolves and reports the outcome", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		const request = question("req-1");
		port.question(request);
		session.cancelQuestion(request);
		session.cancelQuestion(request);
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "" }]);
		expect(port.responses).toEqual([["req-1", { answers: {} }]]);
		expect(session.requests.map((entry) => entry.id)).toEqual(["req-1"]);
		expect(session.questionSubmissions.get("req-1")).toEqual({
			selections: [],
			correction: null,
		});
		const before = session.notices.length;
		port.deliver(resolvedNotice("t1", "req-1", "answered"));
		expect(session.requests).toHaveLength(0);
		expect(session.questionSubmissions.size).toBe(0);
		expect(session.notices).toHaveLength(before + 1);
		expect(session.notices.at(-1)?.text).toBe("Question answered");
		session.stop();
	});

	test("forgets a submitted answer when the connection reopens", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const request = question("req-1");
		ports[0]?.question(request);
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "" }]);
		expect(session.questionSubmissions.size).toBe(1);
		await session.connect();
		await vi.waitFor(() => expect(ports).toHaveLength(2));
		const port = ports[1];
		if (port === undefined) throw new Error("no second port");
		expect(session.questionSubmissions.size).toBe(0);
		port.question(request);
		session.answerQuestion(request, [{ picked: ["Postgres"], other: "" }]);
		expect(port.responses).toEqual([
			["req-1", { answers: { q1: { answers: ["Postgres"] } } }],
		]);
		session.stop();
	});

	test("keeps a pending approval's diff across a thread switch", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.deliver(patchNotice("t1", "fc-9", "a.txt"));
		port.request(fileApproval("req-1", "t1", "fc-9"));
		await session.selectThread("t2");
		await session.selectThread("t1");
		expect(paths(session.approvalChanges)).toEqual(["a.txt"]);
		session.stop();
	});

	test("drops a file change's diff that no pending approval needs on a thread switch", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		port.deliver(patchNotice("t1", "fc-7", "stale.txt"));
		await session.selectThread("t2");
		await session.selectThread("t1");
		port.request(fileApproval("req-7", "t1", "fc-7"));
		expect(paths(session.approvalChanges)).toEqual([]);
		session.stop();
	});

	test("does not apply a thread status that arrives after a newer one", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		port.deliver(statusNotice(5, "active"));
		port.deliver(statusNotice(3, "idle"));
		expect(session.threads.find((thread) => thread.id === "t1")?.status).toBe(
			"active",
		);
		session.stop();
	});

	test("keeps one notice per text and at most five", () => {
		const { dial } = fakeDial("t1");
		const session = new Session(dial);
		session.notify("error", "Same");
		session.notify("warning", "Same");
		expect(session.notices.map((notice) => notice.tone)).toEqual(["warning"]);
		for (let index = 0; index < 6; index += 1) {
			session.notify("info", `note ${index}`);
		}
		expect(session.notices.map((notice) => notice.text)).toEqual([
			"note 1",
			"note 2",
			"note 3",
			"note 4",
			"note 5",
		]);
	});

	test("keeps the rate-limit wait of the open thread while another thread waits and stops", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const wait = (
			threadId: string,
			turnId: string,
			remainingMs: number,
		): AppNotification => {
			const parsed = parseNotification({
				method: "dalgona/retry/wait",
				params: { threadId, turnId, remainingMs },
			});
			if (parsed === null) throw new Error("retry wait did not parse");
			return parsed;
		};
		ports[0]?.deliver(wait("t1", "turn-1", 90000));
		ports[0]?.deliver(wait("t2", "turn-9", 30000));
		expect(session.retryRemainingMs).toBe(90000);
		ports[0]?.deliver(wait("t2", "turn-9", 0));
		expect(session.retryRemainingMs).toBe(90000);
		ports[0]?.deliver(wait("t1", "turn-1", 89000));
		expect(session.retryRemainingMs).toBe(89000);
		ports[0]?.deliver(wait("t1", "turn-1", 0));
		expect(session.retryRemainingMs).toBeNull();
		session.stop();
	});

	test("saving a model keeps the effective sandbox", async () => {
		{
			const config = configFixture();
			const { dial } = fakeDial("t1", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			await session.saveModel("gpt-saved", "high");
			expect(session.status).toEqual({
				model: "gpt-saved",
				approval: "ask",
				sandbox: "off",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			const { dial } = fakeDial("none", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/list": () => ({ data: [], nextCursor: null }),
			});
			const session = new Session(dial);
			session.start(location);
			await vi.waitFor(() => {
				expect(session.status.model).toBe("gpt-config");
			});
			await session.saveModel("gpt-bare", "high");
			expect(session.status).toEqual({
				model: "gpt-bare",
				approval: "yolo",
				sandbox: "workspace-write",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			let failRead = false;
			const { dial } = fakeDial("t1", {
				"config/read": (params) => {
					if (failRead) {
						failRead = false;
						throw new Error("config read failed");
					}
					return config.read(params);
				},
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			failRead = true;
			await session.saveModel("gpt-retry", "high");
			const notice = session.notices.find((item) =>
				item.text.startsWith("Unable to load configuration"),
			);
			const retry = notice?.actions.find(
				(action) => action.label === "Try again",
			);
			expect(retry).toBeDefined();
			retry?.run();
			await vi.waitFor(() => {
				expect(session.status.model).toBe("gpt-retry");
			});
			expect(session.status).toEqual({
				model: "gpt-retry",
				approval: "ask",
				sandbox: "off",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			const { dial, ports } = fakeDial("t1", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = ports[0];
			if (port === undefined) throw new Error("no port");
			let release = (): void => {};
			const gate = new Promise<void>((resolve) => {
				release = resolve;
			});
			holdMethod(port, "config/read", gate);
			const saving = session.saveModel("gpt-held", "high");
			await session.selectThread("t2");
			release();
			expect(await saving).toBe(true);
			expect(session.status).toEqual({
				model: "gpt-held",
				approval: "auto",
				sandbox: "read-only",
				effort: "high",
			});
			session.stop();
		}

		{
			const config = configFixture();
			const { dial, ports } = fakeDial("t1", {
				"config/read": config.read,
				"config/batchWrite": config.write,
				"thread/resume": effectiveStatusResume,
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			const port = ports[0];
			if (port === undefined) throw new Error("no port");
			let release = (): void => {};
			const gate = new Promise<void>((resolve) => {
				release = resolve;
			});
			holdMethod(port, "config/read", gate);
			const saving = session.saveModel("gpt-again", "high");
			session.start(location);
			await vi.waitFor(() => {
				expect(ports).toHaveLength(2);
				expect(ports[1]?.calls).toContain("thread/read");
				expect(session.loadingTranscript).toBe(false);
			});
			const status = session.status;
			const selected = session.selectedModel;
			release();
			expect(await saving).toBe(true);
			expect(session.status).toEqual(status);
			expect(session.selectedModel).toBe(selected);
			session.stop();
		}
	});
});

describe("recovery actions", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("a rejected write after dismissal reports a retry without the old draft", async () => {
		const { dial, ports } = fakeDial("none", {
			"config/batchWrite": () => {
				throw new RpcError(-32602, "invalid value");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = portAt(ports, 0);
		const write = Promise.withResolvers<void>();
		holdMethod(port, "config/batchWrite", write.promise);
		session.openPanel("settings");
		const retry = vi.fn();
		const saving = session.saveSettings(
			[{ keyPath: "notifications", value: true }],
			retry,
		);
		session.closePanel();
		write.resolve();
		await saving;
		const notice = session.notices.at(-1);
		expect(notice?.text).toBe(
			"Could not save settings: rpc error -32602: invalid value.",
		);
		notice?.actions.find((action) => action.label === "Try again")?.run();
		await vi.waitFor(() =>
			expect(
				port.calls.filter((name) => name === "config/batchWrite"),
			).toHaveLength(2),
		);
		expect(retry).not.toHaveBeenCalled();
		expect(session.panel).toBeNull();
		session.stop();
	});

	test("a version conflict reloads settings and retries only through the same open panel", async () => {
		let version = "a".repeat(64);
		const writes: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				settings: [{ ...notificationSetting, value: false }],
				version,
			}),
			"config/batchWrite": (params) => {
				writes.push(params);
				version = "b".repeat(64);
				throw new RpcError(-32600, "version mismatch");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => expect(session.settingsVersion).toBe(version));
		session.openPanel("settings");
		const retry = vi.fn();
		const edits = [{ keyPath: "notifications", value: true }];
		const saved = await session.saveSettings(
			edits,
			retry,
			session.settingsVersion,
		);
		expect(saved).toBe(false);
		expect(writes).toEqual([
			{
				expectedVersion: "a".repeat(64),
				edits: [
					{ keyPath: "notifications", value: true, mergeStrategy: "replace" },
				],
			},
		]);
		expect(session.settingsVersion).toBe("b".repeat(64));
		expect(session.notificationsEnabled).toBe(false);
		expect(session.panel).toBe("settings");
		const notice = session.notices.at(-1);
		expect(notice?.text).toBe(
			"Could not save settings: Settings changed elsewhere. Review your edits and save again.",
		);
		const again = notice?.actions.find(
			(action) => action.label === "Try again",
		);
		again?.run();
		expect(retry).toHaveBeenCalledOnce();
		session.closePanel();
		expect(session.notices).not.toContain(notice);
		session.openPanel("settings");
		again?.run();
		expect(retry).toHaveBeenCalledOnce();
		session.stop();
	});

	test("offers Try again for a failed request while connected", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		void session.saveModel("gpt-next", null);
		await vi.waitFor(() => {
			expect(session.notices.map((notice) => notice.text)).toContain(
				"Could not save: no answer for config/batchWrite.",
			);
		});
		const notice = session.notices.find((item) =>
			item.text.startsWith("Could not save"),
		);
		const again = notice?.actions.find(
			(action) => action.label === "Try again",
		);
		expect(again).toBeDefined();
		again?.run();
		expect(
			ports[0]?.calls.filter((method) => method === "config/batchWrite"),
		).toHaveLength(2);
		session.stop();
	});
});

function noticeTexts(session: Session): string[] {
	return session.notices.map((notice) => notice.text);
}

function reconnecting(attempt: number): string {
	return `Reconnecting to dalgona (attempt ${attempt} of 3).`;
}

function portAt(ports: readonly FakePort[], index: number): FakePort {
	const port = ports[index];
	if (port === undefined) throw new Error(`no port ${index}`);
	return port;
}

async function startConnected(session: Session): Promise<void> {
	session.start(location);
	await vi.advanceTimersByTimeAsync(0);
	expect(session.connection).toBe("connected");
}

describe("automatic reconnect", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("reconnects with backoff and stops after three", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		expect(session.connection).toBe("disconnected");
		expect(noticeTexts(session)).toEqual([reconnecting(1)]);

		await vi.advanceTimersByTimeAsync(999);
		expect(ports).toHaveLength(1);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(2);
		portAt(ports, 1).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);

		await vi.advanceTimersByTimeAsync(1999);
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(3);
		portAt(ports, 2).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(3)]);

		await vi.advanceTimersByTimeAsync(3999);
		expect(ports).toHaveLength(3);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(4);
		portAt(ports, 3).drop();
		expect(noticeTexts(session)).toEqual(["Disconnected from dalgona."]);
		const notice = session.notices[0];
		expect(notice?.tone).toBe("error");
		expect(notice?.actions.map((action) => action.label)).toEqual([
			"Reconnect",
		]);

		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(4);
		session.stop();
	});

	test("a failed attempt counts and adds no error notice", async () => {
		const { dial, ports } = fakeDial("none", {}, (index) =>
			index === 0 ? "open" : "refuse",
		);
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();

		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);
		await vi.advanceTimersByTimeAsync(2000);
		expect(ports).toHaveLength(3);
		expect(noticeTexts(session)).toEqual([reconnecting(3)]);
		await vi.advanceTimersByTimeAsync(4000);
		expect(ports).toHaveLength(4);
		expect(noticeTexts(session)).toEqual(["Disconnected from dalgona."]);
		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(4);
		session.stop();
	});

	test("an attempt that never opens fails at the 30 second deadline", async () => {
		const opening = Promise.withResolvers<void>();
		const { dial, ports } = fakeDial("none", {}, (index) =>
			index === 1 ? opening.promise : "open",
		);
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();

		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(29999);
		expect(noticeTexts(session)).toEqual([reconnecting(1)]);
		await vi.advanceTimersByTimeAsync(1);
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);
		opening.resolve();
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("disconnected");
		expect(portAt(ports, 1).calls).not.toContain("initialize");
		await vi.advanceTimersByTimeAsync(1999);
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(1);
		expect(ports).toHaveLength(3);
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("connected");
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test.each([
		["manual", "open"],
		["manual", "initialize"],
		["automatic", "initialize"],
	])(
		"a timed-out %s connect ignores a late %s and keeps its retry budget",
		async (mode, phase) => {
			const pending = Promise.withResolvers<void>();
			const { dial, ports } = fakeDial("none", {}, (index) =>
				index === 1 && phase === "open" ? pending.promise : "open",
			);
			const session = new Session((url, handlers) => {
				const port = dial(url, handlers);
				if (ports.length === 2 && phase === "initialize") {
					holdMethod(portAt(ports, 1), "initialize", pending.promise);
				}
				return port;
			});
			await startConnected(session);
			portAt(ports, 0).drop();
			const manual = mode === "manual" ? session.connect() : undefined;
			if (mode === "automatic") await vi.advanceTimersByTimeAsync(1000);
			const expired = portAt(ports, 1);
			const notify = vi.spyOn(expired, "notify");
			await vi.advanceTimersByTimeAsync(29999);
			expect(session.connection).toBe("disconnected");
			expect(noticeTexts(session)).toEqual(
				mode === "manual" ? [] : [reconnecting(1)],
			);
			await vi.advanceTimersByTimeAsync(1);
			await manual;
			expect(noticeTexts(session)).toEqual(
				mode === "manual"
					? [
							"Unable to connect to dalgona: connection timed out. Check that dalgona web is still running.",
						]
					: [reconnecting(2)],
			);

			pending.resolve();
			await vi.advanceTimersByTimeAsync(0);
			expired.request(approval("late"));
			expect(session.requests).toEqual([]);
			expect(session.connection).toBe("disconnected");
			expect(notify).not.toHaveBeenCalled();
			if (phase === "open") expect(expired.calls).not.toContain("initialize");
			expect(expired.calls).not.toContain("thread/list");
			await vi.advanceTimersByTimeAsync(60000);
			expect(ports).toHaveLength(mode === "manual" ? 2 : 3);
			session.stop();
		},
	);

	test("exit keeps history and reconnects only on request", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		session.queueFollowup("later");
		portAt(ports, 0).deliver(userItem("u-1", "hello"));
		const transcript = session.transcript;
		expect(session.history).toEqual(["hello"]);
		const port = portAt(ports, 0);
		port.request(approval("pending"));
		const close = vi.spyOn(port, "close");
		const calls = [...port.calls];

		session.exit();
		port.drop();
		port.request(approval("late"));
		await vi.advanceTimersByTimeAsync(60000);
		expect(close).toHaveBeenCalled();
		expect(port.calls).toEqual(calls);
		expect(session.connection).toBe("disconnected");
		expect(ports).toHaveLength(1);
		expect(session.transcript).toBe(transcript);
		expect(session.history).toEqual(["hello"]);
		expect(session.requests).toEqual([]);
		expect(session.queuedFollowups).toEqual(["later"]);

		const reconnect = session.notices[0]?.actions.find(
			(action) => action.label === "Reconnect",
		);
		expect(reconnect).toBeDefined();
		reconnect?.run();
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("connected");
		expect(session.activeThreadId).toBe("t1");
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});

	test("resets the budget after 20 seconds", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);
		expect(session.connection).toBe("connected");
		expect(noticeTexts(session)).toEqual([]);

		await vi.advanceTimersByTimeAsync(20000);
		portAt(ports, 1).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(1)]);
		session.stop();
	});

	test("keeps the budget when the connection drops within 20 seconds", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		await vi.advanceTimersByTimeAsync(1000);
		expect(ports).toHaveLength(2);

		await vi.advanceTimersByTimeAsync(19999);
		portAt(ports, 1).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(2)]);

		await vi.advanceTimersByTimeAsync(2000);
		expect(ports).toHaveLength(3);
		portAt(ports, 2).drop();
		expect(noticeTexts(session)).toEqual([reconnecting(3)]);
		session.stop();
	});

	test("a manual reconnect cancels the schedule", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		const notice = session.notices.find(
			(entry) => entry.text === reconnecting(1),
		);
		const action = notice?.actions.find((entry) => entry.label === "Reconnect");
		expect(action).toBeDefined();

		await vi.advanceTimersByTimeAsync(500);
		action?.run();
		expect(ports).toHaveLength(2);
		await vi.advanceTimersByTimeAsync(0);
		expect(session.connection).toBe("connected");
		expect(noticeTexts(session)).toEqual([]);

		await vi.advanceTimersByTimeAsync(10000);
		expect(ports).toHaveLength(2);
		session.stop();
	});

	test("a failed manual reconnect starts no attempts", async () => {
		const { dial, ports } = fakeDial("none", {}, (index) =>
			index === 0 ? "open" : "refuse",
		);
		const session = new Session(dial);
		await startConnected(session);
		portAt(ports, 0).drop();
		const notice = session.notices.find(
			(entry) => entry.text === reconnecting(1),
		);
		const action = notice?.actions.find((entry) => entry.label === "Reconnect");
		expect(action).toBeDefined();
		action?.run();
		await vi.advanceTimersByTimeAsync(0);
		expect(ports).toHaveLength(2);
		expect(session.connection).toBe("disconnected");
		expect(noticeTexts(session)).toContain(
			"Unable to connect to dalgona: connection closed. Check that dalgona web is still running.",
		);
		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(2);
		expect(
			noticeTexts(session).some((text) => text.startsWith("Reconnecting")),
		).toBe(false);
		session.stop();
	});

	test("ignores approvals and questions from a dropped connection", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		const port = portAt(ports, 0);
		port.drop();
		port.request(approval("req-late"));
		port.question(question("req-late-q"));
		expect(session.requests).toEqual([]);
		session.stop();
	});

	test("the first connect of a page load does not retry", async () => {
		const { dial, ports } = fakeDial("none", {}, () => "refuse");
		const session = new Session(dial);
		session.start(location);
		await vi.advanceTimersByTimeAsync(60000);
		expect(ports).toHaveLength(1);
		expect(session.connection).toBe("disconnected");
		expect(noticeTexts(session)).toEqual([
			"Connection error: websocket error.",
			"Unable to connect to dalgona: connection closed. Check that dalgona web is still running.",
		]);
		session.stop();
	});

	test("a reconnect resumes the open thread, keeps queued follow-ups and starts no turn", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		expect(session.running).toBe(true);
		session.queueFollowup("later");
		portAt(ports, 0).drop();

		await vi.advanceTimersByTimeAsync(1000);
		const second = portAt(ports, 1);
		expect(second.calls).toContain("thread/resume");
		expect(second.calls).not.toContain("turn/start");
		expect(second.calls).not.toContain("turn/steer");
		expect(session.activeThreadId).toBe("t1");
		expect(session.loadingTranscript).toBe(false);
		expect(session.queuedFollowups).toEqual(["later"]);
		expect(noticeTexts(session)).toEqual([]);
		session.stop();
	});
});

function sentText(params: JsonValue): string {
	if (typeof params !== "object" || params === null || !("input" in params)) {
		return "";
	}
	const { input } = params;
	const first = Array.isArray(input) ? input[0] : undefined;
	if (typeof first !== "object" || first === null || !("text" in first)) {
		return "";
	}
	const { text } = first;
	return typeof text === "string" ? text : "";
}

function failingOnce(sent: string[]): Answer {
	let failed = false;
	return (params) => {
		if (!failed) {
			failed = true;
			throw new Error("network down");
		}
		sent.push(sentText(params));
		return { turn: { id: "turn-2", status: "inProgress", items: [] } };
	};
}

function completion(threadId: string, turnId: string): AppNotification {
	const parsed = parseNotification({
		method: "turn/completed",
		params: {
			threadId,
			turn: { id: turnId, status: "completed", items: [] },
		},
	});
	if (parsed === null) throw new Error("completion did not parse");
	return parsed;
}

function retryAction(session: Session, label: string): () => void {
	const notice = session.notices.find((entry) =>
		entry.text.startsWith("Unable to send message"),
	);
	const action = notice?.actions.find((entry) => entry.label === label);
	if (action === undefined) throw new Error(`no ${label} action`);
	return action.run;
}

describe("failed follow-up sends", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("a follow-up queued while idle is sent once when Try again succeeds", async () => {
		const sent: string[] = [];
		const { dial, ports } = fakeDial("none", {
			"turn/start": failingOnce(sent),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		session.queueFollowup("later");
		await vi.waitFor(() => {
			expect(retryAction(session, "Try again")).toBeDefined();
		});
		expect(session.queuedFollowups).toEqual([]);

		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(sent).toEqual(["later"]);
		});
		ports[0]?.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(session.running).toBe(false);
		});
		expect(sent).toEqual(["later"]);
		session.stop();
	});

	test("a queued follow-up whose send fails is sent once when Try again succeeds", async () => {
		const sent: string[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": failingOnce(sent),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		session.queueFollowup("next");
		expect(session.queuedFollowups).toEqual(["next"]);
		ports[0]?.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(retryAction(session, "Try again")).toBeDefined();
		});

		retryAction(session, "Try again")();
		await vi.waitFor(() => {
			expect(sent).toEqual(["next"]);
		});
		ports[0]?.deliver(completion("t1", "turn-2"));
		await vi.waitFor(() => {
			expect(session.running).toBe(false);
		});
		expect(sent).toEqual(["next"]);
		session.stop();
	});
});

function turnNotice(
	method: "turn/started" | "turn/completed",
	threadId: string,
	status: string,
): AppNotification {
	const parsed = parseNotification({
		method,
		params: {
			threadId,
			turn: { id: "turn-2", status, items: [], error: null },
		},
	});
	if (parsed === null) throw new Error("turn notice did not parse");
	return parsed;
}

describe("terminal turn outcomes", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("tracks a completed turn and clears the outcome when the next turn starts", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		port.deliver(turnNotice("turn/completed", "t2", "completed"));
		expect(turnOutcome(session, "t2")).toBe("completed");
		port.deliver(turnNotice("turn/started", "t2", "inProgress"));
		expect(turnOutcome(session, "t2")).toBeUndefined();
		session.stop();
	});

	test("replaces the outcome when the last turn ends in another state", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		port.deliver(turnNotice("turn/completed", "t2", "completed"));
		port.deliver(turnNotice("turn/completed", "t2", "interrupted"));
		expect(turnOutcome(session, "t2")).toBe("interrupted");
		session.stop();
	});

	test("reads the outcome from the last turn of a loaded thread", async () => {
		const completedResume: Answer = (params) => ({
			thread: thread(threadIdOf(params), [
				{ id: "turn-1", status: "completed", items: [] },
			]),
			model: "gpt-test",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "workspace-write",
			cwd: "/work",
		});
		const { dial } = fakeDial("none", { "thread/resume": completedResume });
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t2");
		expect(turnOutcome(session, "t2")).toBe("completed");
		session.stop();
	});

	test("keeps the token usage a resumed thread reports", async () => {
		const breakdown = {
			totalTokens: 27,
			inputTokens: 20,
			cachedInputTokens: 0,
			cacheWriteInputTokens: 0,
			outputTokens: 7,
			reasoningOutputTokens: 0,
		};
		const resumeWithUsage: Answer = (params) => ({
			thread: thread(threadIdOf(params), []),
			model: "gpt-test",
			approvalsReviewer: "user",
			modelProvider: "openai",
			approvalPolicy: "on-request",
			sandbox: "workspace-write",
			cwd: "/work",
			tokenUsage: {
				last: breakdown,
				total: breakdown,
				modelContextWindow: 200000,
			},
		});
		const { dial } = fakeDial("none", { "thread/resume": resumeWithUsage });
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t2");
		expect(session.usage).toHaveProperty(["t2", "contextWindow"], 200000);
		expect(session.usage).toHaveProperty(["t2", "total", "totalTokens"], 27);
		session.stop();
	});
});

describe("file search", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("searches under the open thread's cwd when the thread is missing from the list", async () => {
		const searches: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"thread/resume": () => ({
				thread: {
					id: "t1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
				},
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/work",
			}),
			fuzzyFileSearch: (params) => {
				searches.push(params);
				return { files: [] };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		session.threads = [];

		await session.searchFiles("mod");

		expect(searches).toEqual([
			{ query: "mod", roots: ["/work"], cancellationToken: "composer" },
		]);
		expect(ports[0]?.calls).toContain("fuzzyFileSearch");
		session.stop();
	});

	test("rejects a null response cwd", () => {
		const response = resumeAnswer("none")({ threadId: "t1" });
		expect(() =>
			parseThreadStartResponse({ ...(response as object), cwd: null }),
		).toThrow("invalid thread/start");
	});

	test("file search uses the cwd of the thread/start response", async () => {
		const searches: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/start": () => ({
				thread: { ...thread("new-thread", []), cwd: "/other" },
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/repo",
			}),
			fuzzyFileSearch: (params) => {
				searches.push(params);
				return { files: [] };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.createThread();
		session.threads = [];

		await session.searchFiles("mod");

		expect(searches).toEqual([
			{ query: "mod", roots: ["/repo"], cancellationToken: "composer" },
		]);
		session.stop();
	});
});

function holdMethod(port: FakePort, method: string, gate: Promise<void>): void {
	const call = port.call.bind(port);
	port.call = <T>(
		name: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> =>
		name === method
			? gate.then(() => call(name, params, parse))
			: call(name, params, parse);
}

function turnStarted(threadId: string, turnId: string): AppNotification {
	const parsed = parseNotification({
		method: "turn/started",
		params: {
			threadId,
			turn: { id: turnId, status: "inProgress", items: [], error: null },
		},
	});
	if (parsed === null) throw new Error("turn start did not parse");
	return parsed;
}

function fileChangeCompleted(
	threadId: string,
	turnId: string,
	itemId: string,
): AppNotification {
	const parsed = parseNotification({
		method: "item/completed",
		params: {
			completedAtMs: 1,
			item: {
				id: itemId,
				type: "fileChange",
				status: "completed",
				changes: [],
			},
			threadId,
			turnId,
		},
	});
	if (parsed === null) throw new Error("file change did not parse");
	return parsed;
}

function toolJudged(verdict: string, summary: string): AppNotification {
	const parsed = parseNotification({
		method: "dalgona/tool/judged",
		params: {
			threadId: "t1",
			turnId: "turn-1",
			itemId: "call-7",
			verdict,
			summary,
			paths: ["a.go"],
			by: "gpt-test",
		},
	});
	if (parsed === null) throw new Error("tool judged did not parse");
	return parsed;
}

function turnJudged(verdict: string, summary: string): AppNotification {
	const parsed = parseNotification({
		method: "dalgona/turn/judged",
		params: {
			threadId: "t1",
			turnId: "turn-1",
			verdict,
			summary,
			paths: [],
			by: "gpt-test",
		},
	});
	if (parsed === null) throw new Error("turn judged did not parse");
	return parsed;
}

describe("review note", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	async function openedSession(): Promise<{
		session: Session;
		port: FakePort;
	}> {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		return { session, port };
	}

	test("a clean tool verdict sets no review note", async () => {
		const { session, port } = await openedSession();
		port.deliver(turnStarted("t1", "turn-1"));
		port.deliver(fileChangeCompleted("t1", "turn-1", "call-7"));
		port.deliver(toolJudged("clean", "No problems found"));
		expect(session.reviewNote).toBeNull();
		session.stop();
	});

	test("an error turn verdict sets the review note", async () => {
		const { session, port } = await openedSession();
		port.deliver(turnStarted("t1", "turn-1"));
		port.deliver(fileChangeCompleted("t1", "turn-1", "call-7"));
		port.deliver(turnJudged("error", "Failed: judge unreachable"));
		expect(session.reviewNote).toBe("Failed: judge unreachable");
		session.stop();
	});

	test("a turnStatus change clears the review note", async () => {
		const { session, port } = await openedSession();
		port.deliver(turnStarted("t1", "turn-1"));
		port.deliver(fileChangeCompleted("t1", "turn-1", "call-7"));
		port.deliver(toolJudged("flagged", "Flagged: removed code"));
		expect(session.reviewNote).toBe("Flagged: removed code");

		port.deliver(completion("t1", "turn-1"));

		expect(session.reviewNote).toBeNull();
		session.stop();
	});
});

describe("recall history", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("an image-only message adds no empty entry to the recall history", async () => {
		const { dial } = fakeDial("none", {
			"turn/start": () => ({
				turn: { id: "turn-2", status: "inProgress", items: [] },
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.sendMessage("first");
		await session.sendMessage("", {
			texts: [],
			images: [
				{
					kind: "image",
					id: 1,
					name: "shot.png",
					mime: "image/png",
					size: 8,
					dataUrl: "data:image/png;base64,iVBORw0KGgo=",
				},
			],
		});
		expect(session.history).toEqual(["first"]);
		session.stop();
	});
});

describe("shell mode", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	function withCwd(): Answer {
		return () => ({
			data: [
				{
					id: "t1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
					cwd: "/work",
				},
			],
			nextCursor: null,
		});
	}

	function withCwdOnBoth(): Answer {
		return () => ({
			data: [
				{
					id: "t1",
					updatedAt: 1,
					status: { type: "idle" },
					turns: [],
					cwd: "/work",
				},
				{
					id: "t2",
					updatedAt: 2,
					status: { type: "idle" },
					turns: [],
					cwd: "/work",
				},
			],
			nextCursor: null,
		});
	}

	test("shell mode calls command/exec with the platform argv and shows the result", async () => {
		const sent: JsonValue[] = [];
		const { dial, ports } = fakeDial("none", {
			"thread/list": withCwd(),
			"command/exec": (params) => {
				sent.push(params);
				return { exitCode: 0, stdout: "hi\n", stderr: "" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		const run = await session.runShell("echo hi");

		expect(sent).toEqual([
			{
				command: ["sh", "-c", "echo hi"],
				cwd: "/work",
				timeoutMs: 120000,
				outputBytesCap: 65536,
			},
		]);
		expect(run).toEqual({
			n: 1,
			exitCode: 0,
			lines: 1,
			text: "Output of `echo hi` (exit 0):\n```\nhi\n```",
		});
		expect(ports[0]?.calls).not.toContain("turn/start");
		expect(session.transcript.items.at(-1)).toMatchObject({
			kind: "commandExecution",
			command: "echo hi",
			output: "hi",
			status: "completed",
			exitCode: 0,
		});
		session.stop();
	});

	test("shell mode runs cmd on windows", async () => {
		const sent: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			initialize: () => ({
				userAgent: "dalgona/0.1.0",
				codexHome: "/home/dev/.codex",
				platformFamily: "windows",
				platformOs: "windows",
			}),
			"thread/list": withCwd(),
			"command/exec": (params) => {
				sent.push(params);
				return { exitCode: 0, stdout: "", stderr: "" };
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		await session.runShell("dir");

		expect(sent[0]).toMatchObject({ command: ["cmd", "/C", "dir"] });
		session.stop();
	});

	test("a command that finishes after another thread opened shows no row or chip there", async () => {
		const { dial, ports } = fakeDial("none", {
			"thread/list": withCwdOnBoth(),
			"command/exec": () => ({ exitCode: 0, stdout: "late\n", stderr: "" }),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port");
		let release = (): void => {};
		const gate = new Promise<void>((resolve) => {
			release = resolve;
		});
		holdMethod(port, "command/exec", gate);

		const run = session.runShell("ls");
		if (run === null) throw new Error("the command did not start");
		await session.selectThread("t2");
		release();

		expect(await run).toBeNull();
		expect(session.transcript.threadId).toBe("t2");
		expect(
			session.transcript.items.some((item) => item.kind === "commandExecution"),
		).toBe(false);
		session.stop();
	});

	test("a shell command with no open thread shows a notice, runs nothing and keeps no chip", () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);

		expect(session.runShell("ls")).toBeNull();
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Open a thread before running a shell command",
		);
		expect(ports).toHaveLength(0);
	});

	test("a shell command in a thread with no working directory shows the same notice", async () => {
		const bare = {
			id: "t1",
			updatedAt: 1,
			status: { type: "idle" },
			turns: [],
		};
		const { dial, ports } = fakeDial("none", {
			"thread/list": () => ({ data: [bare], nextCursor: null }),
			"thread/read": () => ({ thread: bare }),
			"thread/resume": () => ({
				thread: bare,
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "",
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		expect(session.runShell("ls")).toBeNull();
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Open a thread before running a shell command",
		);
		expect(ports[0]?.calls).not.toContain("command/exec");
		session.stop();
	});

	test("a shell command whose call fails shows a failed row and makes no chip", async () => {
		const { dial } = fakeDial("none", {
			"thread/list": withCwd(),
			"command/exec": () => {
				throw new Error("sandbox refused");
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");

		expect(await session.runShell("rm x")).toBeNull();
		expect(session.transcript.items.at(-1)).toMatchObject({
			kind: "commandExecution",
			command: "rm x",
			output: "sandbox refused",
			status: "failed",
			exitCode: null,
		});
		session.stop();
	});
});

describe("desktop notifications", () => {
	let permission: string;
	let visibility: string;
	let shown: { text: string; body: string; tag: string }[];
	let requestPermission: Mock;

	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
		permission = "granted";
		visibility = "hidden";
		shown = [];
		requestPermission = vi.fn(() => {
			permission = "granted";
			return Promise.resolve("granted");
		});
		class FakeNotification {
			static get permission(): string {
				return permission;
			}
			static requestPermission = requestPermission;
			constructor(text: string, options: { body: string; tag: string }) {
				shown.push({ text, body: options.body, tag: options.tag });
			}
		}
		vi.stubGlobal("Notification", FakeNotification);
		vi.stubGlobal("document", {
			get visibilityState(): string {
				return visibility;
			},
		});
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("uses persisted notifications before the panel opens and never applies a rejected write", async () => {
		let enabled = false;
		let reject = true;
		const { dial, ports } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				version: (enabled ? "b" : "a").repeat(64),
				settings: [{ ...notificationSetting, value: enabled }],
			}),
			"config/batchWrite": () => {
				if (reject) throw new RpcError(-32602, "rejected edit");
				enabled = true;
				return {
					filePath: "/home/settings.toml",
					status: "ok",
					version: "b".repeat(64),
				};
			},
		});
		const session = new Session(dial, () => {});
		session.start(location);
		const port = portAt(ports, 0);
		const loading = Promise.withResolvers<void>();
		holdMethod(port, "dalgona/settings/read", loading.promise);
		await vi.waitFor(() => expect(session.threads).toHaveLength(2));
		port.request(approval("before-settings"));
		expect(shown).toEqual([]);
		loading.resolve();
		await vi.waitFor(() => expect(session.settingValues).toHaveLength(1));
		port.deliver(turnNotice("turn/completed", "t2", "completed"));
		expect(shown).toEqual([]);

		const edits = [{ keyPath: "notifications", value: true }];
		expect(await session.saveSettings(edits)).toBe(false);
		port.question(question("rejected"));
		expect(shown).toEqual([]);
		reject = false;
		expect(await session.saveSettings(edits)).toBe(true);
		port.request(approval("saved"));
		expect(shown.map((entry) => entry.text)).toEqual([
			"Waiting for your reply",
		]);
		enabled = false;
		await session.connect();
		portAt(ports, 1).question(question("after-reconnect"));
		expect(shown).toHaveLength(1);
		session.stop();
	});

	test("a late settings write from a previous connection cannot re-enable notifications", async () => {
		const { dial, ports } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				version: "a".repeat(64),
				settings: [{ ...notificationSetting, value: false }],
			}),
			"config/batchWrite": () => ({
				filePath: "/home/settings.toml",
				status: "ok",
				version: "b".repeat(64),
			}),
		});
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => expect(session.settingValues).toHaveLength(1));
		const pending = Promise.withResolvers<void>();
		holdMethod(portAt(ports, 0), "config/batchWrite", pending.promise);
		const saving = session.saveSettings([
			{ keyPath: "notifications", value: true },
		]);
		await session.connect();
		pending.resolve();
		await saving;
		portAt(ports, 1).request(approval("current"));
		expect(shown).toEqual([]);
		session.stop();
	});

	test("notifies on a waiting approval only when hidden and granted", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await vi.waitFor(() => {
			expect(session.threads).toHaveLength(2);
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		visibility = "visible";
		port.request(approval("req-1"));
		expect(shown).toEqual([]);

		visibility = "hidden";
		permission = "default";
		port.request(approval("req-2"));
		expect(shown).toEqual([]);

		permission = "granted";
		port.request(approval("req-3"));
		expect(shown).toEqual([
			{ text: "Waiting for your reply", body: "Untitled thread", tag: "t1" },
		]);
		session.stop();
	});

	test("notifies on a waiting question only when hidden and granted", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.threads).toHaveLength(2);
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		visibility = "visible";
		port.question(question("req-1"));
		expect(shown).toEqual([]);

		visibility = "hidden";
		permission = "default";
		port.question(question("req-2"));
		expect(shown).toEqual([]);

		permission = "granted";
		port.question(question("req-3"));
		expect(shown).toEqual([
			{ text: "Waiting for your reply", body: "Untitled thread", tag: "t1" },
		]);
		session.stop();
	});

	test("never asks for permission without a click", async () => {
		permission = "default";
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		port.request(approval("req-1"));
		port.deliver(turnNotice("turn/completed", "t1", "completed"));
		expect(requestPermission).not.toHaveBeenCalled();
		expect(session.desktopNotifications).toBe("off");

		await session.requestDesktopNotifications();
		expect(requestPermission).toHaveBeenCalledTimes(1);
		expect(session.desktopNotifications).toBe("on");
		session.stop();
	});

	test("tags finished turn notifications with the notification thread id even when another thread is open", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		port.deliver(turnNotice("turn/completed", "t2", "interrupted"));
		port.deliver(turnNotice("turn/completed", "t2", "completed"));
		port.deliver(turnNotice("turn/completed", "t2", "failed"));
		expect(shown).toEqual([
			{ text: "Stopped", body: "Untitled thread", tag: "t2" },
			{ text: "Done", body: "Untitled thread", tag: "t2" },
			{ text: "Failed", body: "Untitled thread", tag: "t2" },
		]);
		session.stop();
	});

	test("a throwing Notification constructor does not skip the queued follow-up", async () => {
		vi.stubGlobal(
			"Notification",
			class ThrowingNotification {
				static get permission(): string {
					return "granted";
				}
				static requestPermission = requestPermission;
				constructor() {
					throw new Error("illegal constructor");
				}
			},
		);
		const sent: string[] = [];
		const { dial, ports } = fakeDial("t1", {
			"turn/start": (params) => {
				sent.push(sentText(params));
				return { turn: { id: "turn-2", status: "inProgress", items: [] } };
			},
		});
		const session = new Session(dial, () => {});
		session.start(location);
		await openThread(session, "t1");

		session.queueFollowup("next");
		ports[0]?.deliver(completion("t1", "turn-1"));
		await vi.waitFor(() => {
			expect(sent).toEqual(["next"]);
		});
		session.stop();
	});

	test("names a finished turn by its state word", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial, () => {});
		session.start(location);
		await vi.waitFor(() => {
			expect(session.settingValues).toContainEqual({
				key: "notifications",
				value: true,
			});
		});
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");

		port.deliver(turnNotice("turn/completed", "t2", "completed"));
		port.deliver(turnNotice("turn/completed", "t2", "failed"));
		port.deliver(turnNotice("turn/completed", "t2", "interrupted"));
		expect(shown.map((entry) => entry.text)).toEqual([
			"Done",
			"Failed",
			"Stopped",
		]);
		session.stop();
	});
});

describe("sandbox selection", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test.each(["read-only", "off"] as const)(
		"reports the server's effective off mode after accepting a %s turn without changing the picker",
		async (mode) => {
			const reads: JsonValue[] = [];
			let accepted = false;
			const { dial } = fakeDial("none", {
				"turn/start": () => {
					accepted = true;
					return {
						turn: { id: "turn-sbx", items: [], status: "inProgress" },
					};
				},
				"thread/read": (params) => {
					const detail = thread(threadIdOf(params), []);
					if (!accepted) return { thread: detail };
					reads.push(params);
					return { thread: detail, effectiveSandbox: { mode: "off" } };
				},
			});
			const session = new Session(dial);
			session.start(location);
			await openThread(session, "t1");
			session.setThreadSandboxMode(mode);
			expect(session.status.sandbox).toBe("workspace-write");

			expect(await session.sendMessage("check files")).toBe(true);
			await vi.waitFor(() => {
				expect(session.status.sandbox).toBe("off");
			});
			expect(reads).toContainEqual({ threadId: "t1", includeTurns: false });
			expect(session.requestedSandboxMode).toBe(mode);
			session.stop();
		},
	);

	test("sends turn/start sandboxPolicy without calling config/batchWrite and scopes overrides per thread", async () => {
		const turnStarts: JsonValue[] = [];
		const batchWrites: JsonValue[] = [];
		const { dial } = fakeDial("t1", {
			"dalgona/capabilities/read": () => ({
				version: 1,
				daemonInstanceId: "daemon-1",
				backendBuild: "dev",
				platform: { os: "linux", arch: "amd64", pathStyle: "posix" },
				features: {},
				receiptMethods: [],
				limits: {
					frameBytes: 1024,
					resultBytes: 1024,
					subscriptions: 8,
					snapshotHandles: 8,
					workspaceHandles: 8,
					terminalSessions: 4,
				},
				sandbox: {
					backend: "landlock",
					available: true,
					modes: ["read-only", "workspace-write", "off"],
					networkEnforcement: "none",
					socketIsolation: "peerpidfd",
					outerSandbox: true,
					outerSandboxReason: "docker container",
				},
			}),
			"config/batchWrite": (params) => {
				batchWrites.push(params);
				return { filePath: "/home/settings.toml", status: "ok", version: "v2" };
			},
			"turn/start": (params) => {
				turnStarts.push(params);
				return {
					turn: { id: "turn-sbx", items: [], status: "inProgress" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await vi.waitFor(() => {
			expect(session.sandboxCapabilities?.outerSandbox).toBe(true);
		});
		expect(session.sandboxCapabilities?.outerSandboxReason).toBe(
			"docker container",
		);
		expect(session.sandboxCapabilities?.socketIsolation).toBe("peerpidfd");

		session.setThreadSandboxMode("read-only");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(session.status.sandbox).toBe("workspace-write");
		expect(batchWrites).toHaveLength(0);

		expect(await session.sendMessage("check files")).toBe(true);
		expect(turnStarts[0]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "readOnly" },
		});
		expect(session.status.sandbox).toBe("workspace-write");
		expect(batchWrites).toHaveLength(0);

		session.setThreadSandboxMode("off");
		expect(session.requestedSandboxMode).toBe("off");
		expect(session.status.sandbox).toBe("workspace-write");
		expect(await session.sendMessage("run build")).toBe(true);
		expect(turnStarts[1]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "dangerFullAccess" },
		});
		expect(batchWrites).toHaveLength(0);

		await session.selectThread("t2");
		expect(session.requestedSandboxMode).toBeNull();
		expect(session.status.sandbox).toBe("workspace-write");
		expect(await session.sendMessage("other thread")).toBe(true);
		expect(turnStarts[2]).not.toHaveProperty("sandboxPolicy");

		await session.selectThread("t1");
		expect(session.status.sandbox).toBe("workspace-write");
		expect(session.requestedSandboxMode).toBe("off");
		expect(await session.sendMessage("back on t1")).toBe(true);
		expect(turnStarts[3]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "dangerFullAccess" },
		});
		expect(batchWrites).toHaveLength(0);
		session.stop();
	});

	test("keeps the read-only turn override when resume reports off without a sandbox backend", async () => {
		const turnStarts: JsonValue[] = [];
		let sandbox = "workspace-write";
		const { dial } = fakeDial("none", {
			"dalgona/capabilities/read": () => ({}),
			"thread/resume": (params) => ({
				...resumeAnswer("none")(params),
				sandbox,
			}),
			"turn/start": (params) => {
				turnStarts.push(params);
				return {
					turn: { id: "turn-resumed", items: [], status: "inProgress" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		expect(session.status.sandbox).toBe("workspace-write");
		session.setThreadSandboxMode("read-only");

		sandbox = "dangerFullAccess";
		await session.selectThread("t1");
		expect(session.sandboxCapabilities).toBeNull();
		expect(session.status.sandbox).toBe("off");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(await session.sendMessage("resumed turn")).toBe(true);
		expect(turnStarts[0]).toMatchObject({
			threadId: "t1",
			sandboxPolicy: { type: "readOnly" },
		});
		session.stop();
	});

	test("retains draft sandbox mode before createThread and applies it on first turn/start", async () => {
		const turnStarts: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"thread/list": () => ({ data: [] }),
			"thread/start": () => ({
				thread: { ...thread("t-new", []), cwd: "/repo" },
				model: "gpt-test",
				approvalsReviewer: "user",
				modelProvider: "openai",
				approvalPolicy: "on-request",
				sandbox: "workspace-write",
				cwd: "/repo",
			}),
			"turn/start": (params) => {
				turnStarts.push(params);
				return {
					turn: { id: "turn-draft", items: [], status: "inProgress" },
				};
			},
		});
		const session = new Session(dial);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		expect(session.activeThreadId).toBeNull();

		const draftStatus = session.status.sandbox;
		session.setThreadSandboxMode("read-only");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(session.status.sandbox).toBe(draftStatus);

		await session.createThread();
		expect(session.activeThreadId).toBe("t-new");
		expect(session.requestedSandboxMode).toBe("read-only");
		expect(session.status.sandbox).toBe("workspace-write");

		expect(await session.sendMessage("first draft turn")).toBe(true);
		expect(turnStarts[0]).toMatchObject({
			threadId: "t-new",
			sandboxPolicy: { type: "readOnly" },
		});
		session.stop();
	});
});

describe("request pinning", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	test("pins shownRequestId at runtime so newly visible child or arriving requests never hijack currentRequest", async () => {
		const { dial, ports } = fakeDial("t1");
		const session = new Session(dial, () => undefined);
		session.start(location);
		await vi.waitFor(() => {
			expect(session.connection).toBe("connected");
		});
		await session.selectThread("t1");
		const client = ports[0];
		if (client === undefined) throw new Error("missing client");

		client.request({
			...approval("req-child"),
			threadId: "child-1",
			itemId: "call-child",
		});
		expect(session.currentRequest).toBeNull();

		client.request(approval("req-parent"));
		expect(session.currentRequest?.id).toBe("req-parent");

		client.deliver({
			type: "childSpawned",
			threadId: "t1",
			childId: "child-1",
		});
		expect(session.currentRequest?.id).toBe("req-parent");

		client.question(question("req-question"));
		expect(session.currentRequest?.id).toBe("req-parent");

		client.deliver({
			type: "requestResolved",
			threadId: "t1",
			requestId: "req-parent",
			resolution: "responded",
		});
		expect(session.currentRequest?.id).toBe("req-child");

		client.deliver({
			type: "requestResolved",
			threadId: "child-1",
			requestId: "req-child",
			resolution: "responded",
		});
		expect(session.currentRequest?.id).toBe("req-question");

		client.deliver({
			type: "requestResolved",
			threadId: "t1",
			requestId: "req-question",
			resolution: "responded",
		});
		expect(session.currentRequest).toBeNull();

		session.stop();
	});
});

function approval(id: string): ApprovalRequest {
	return {
		id,
		method: "item/commandExecution/requestApproval",
		threadId: "t1",
		turnId: "turn-1",
		itemId: "call-1",
		title: "Run this command?",
		detail: "ls",
		reason: null,
	};
}

function question(id: string): QuestionRequest {
	return {
		id,
		method: QUESTION_METHOD,
		threadId: "t1",
		turnId: "turn-1",
		itemId: "call-1",
		questions: [
			{
				id: "q1",
				header: "Database",
				question: "Which database should the service use?",
				options: [
					{
						label: "Postgres",
						description: "Managed Postgres.",
						preview: null,
					},
				],
				multiSelect: false,
				isOther: false,
			},
		],
	};
}

const uuidV7Pattern =
	/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

describe("newOperationId", () => {
	test("produces canonical RFC 9562 UUIDv7 encoding the millisecond timestamp", () => {
		const when = 1_760_000_123_456;
		const id = newOperationId(when);
		expect(id).toMatch(uuidV7Pattern);
		const compact = id.replaceAll("-", "");
		const decodedMs = Number.parseInt(compact.slice(0, 12), 16);
		expect(decodedMs).toBe(when);
	});

	test("produces distinct values across consecutive calls", () => {
		const seen = new Set<string>();
		for (let i = 0; i < 64; i += 1) {
			const id = newOperationId();
			expect(id).toMatch(uuidV7Pattern);
			seen.add(id);
		}
		expect(seen.size).toBe(64);
	});
});

describe("Stage 2B session RPCs and live topology", () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	test("runRecipe refuses when active thread is running and calls dalgona/recipe/run when idle", async () => {
		const calls: { method: string; params: JsonValue }[] = [];
		const { dial, ports } = fakeDial("t1", {
			"dalgona/recipe/run": (params) => {
				calls.push({ method: "dalgona/recipe/run", params });
				return {
					runId: "run-1",
					threadId: "t2",
					target: "review",
					status: "started",
				};
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		expect(session.running).toBe(true);

		await session.runRecipe("review", "audit auth");
		expect(calls).toHaveLength(0);
		expect(
			session.notices.some(
				(entry) =>
					entry.tone === "warning" &&
					entry.text.includes("/run is unavailable"),
			),
		).toBe(true);

		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		expect(session.running).toBe(false);

		await session.runRecipe("review", "  audit auth  ");
		expect(calls).toHaveLength(1);
		expect(calls[0]?.params).toMatchObject({
			target: "review",
			prompt: "audit auth",
			threadId: "t1",
			cwd: "/work",
		});
		expect(
			session.notices.some(
				(entry) =>
					entry.tone === "info" &&
					entry.text.includes("Started review (started)"),
			),
		).toBe(true);
		session.stop();
	});

	test("runRecipe catches RPC failures and reports an error notice without rejecting", async () => {
		const { dial, ports } = fakeDial("t1", {
			"dalgona/recipe/run": () => {
				throw new Error("recipe syntax error");
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t1");
		portAt(ports, 0).deliver(completion("t1", "turn-1"));
		expect(session.running).toBe(false);

		await expect(
			session.runRecipe("workflows/check.star", "audit"),
		).resolves.toBeUndefined();
		expect(
			session.notices.some(
				(entry) =>
					entry.tone === "error" &&
					entry.text.includes("workflows/check.star") &&
					entry.text.includes("recipe syntax error"),
			),
		).toBe(true);
		session.stop();
	});

	test("setPreset and setRole send scoped params and reset payloads", async () => {
		const sent: { method: string; params: JsonValue }[] = [];
		let version = "a".repeat(64);
		const { dial } = fakeDial("none", {
			"dalgona/settings/read": () => ({
				settings: [notificationSetting],
				version,
			}),
			"dalgona/preset/set": (params) => {
				sent.push({ method: "dalgona/preset/set", params });
				return {};
			},
			"dalgona/role/set": (params) => {
				sent.push({ method: "dalgona/role/set", params });
				return {
					scope:
						asObject<{ scope?: JsonValue }>(params) && params.scope === "global"
							? "global"
							: "thread",
					role: "advisor",
					model: "gpt-5-pro",
					effort: "high",
					inherited: false,
				};
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t2");

		version = "b".repeat(64);
		await session.setPreset("fast", "global");
		expect(session.settingsVersion).toBe(version);
		await session.setPreset("", "thread", true);
		await session.setRole("advisor", "gpt-5-pro", "high", "thread");
		version = "c".repeat(64);
		await session.setRole("advisor", "", "", "global", true);
		expect(session.settingsVersion).toBe(version);

		expect(sent).toEqual([
			{
				method: "dalgona/preset/set",
				params: { name: "fast", scope: "global" },
			},
			{
				method: "dalgona/preset/set",
				params: { threadId: "t2", scope: "thread", reset: true },
			},
			{
				method: "dalgona/role/set",
				params: {
					threadId: "t2",
					scope: "thread",
					role: "advisor",
					model: "gpt-5-pro",
					effort: "high",
				},
			},
			{
				method: "dalgona/role/set",
				params: { scope: "global", role: "advisor", reset: true },
			},
		]);
		session.stop();
	});

	test("flat dalgona/topology/updated updates live session topology state", async () => {
		const { dial, ports } = fakeDial("none");
		const session = new Session(dial);
		await startConnected(session);
		await session.selectThread("t2");
		expect(session.topology).toBeNull();

		const notice = parseNotification({
			method: "dalgona/topology/updated",
			params: {
				threadId: "t2",
				recipe: "fanout",
				activeCount: 1,
				doneCount: 1,
				failedCount: 0,
				d2Source: "a -> b",
				nodes: [{ id: "a", label: "Worker", state: "working" }],
				edges: [],
			},
		});
		expect(notice).not.toBeNull();
		if (notice !== null) portAt(ports, 0).deliver(notice);

		const threadKey = "t2";
		expect(session.topologies[threadKey]?.recipe).toBe("fanout");
		expect(session.topology?.activeCount).toBe(1);
		expect(session.topology?.nodes[0]?.id).toBe("a");
		session.stop();
	});

	test("logoutProvider targets optional slotId via target.name", async () => {
		const sent: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/auth/logout": (params) => {
				sent.push(params);
				return { signedIn: true };
			},
			"dalgona/auth/providers": () => ({ targets: [] }),
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.logoutProvider("openai", "slot-2");
		expect(sent[0]).toMatchObject({
			target: { kind: "provider", id: "openai", name: "slot-2" },
		});
		session.stop();
	});

	test("startLogin and logoutProvider preserve mcp and reporter auth targets", async () => {
		const started: JsonValue[] = [];
		const loggedOut: JsonValue[] = [];
		const { dial } = fakeDial("none", {
			"dalgona/auth/providers": () => ({
				targets: [
					{
						target: { kind: "mcp", name: "linear", threadId: "t-9" },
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
			}),
			"dalgona/auth/start": (params) => {
				started.push(params);
				const req = params as {
					target: {
						kind: string;
						id?: string;
						name?: string;
						threadId?: string;
					};
					flow: string;
				};
				return {
					transactionId: `tx-${req.target.kind}`,
					target: req.target,
					state: req.flow === "apiKey" ? "awaitingInput" : "waiting",
					challenge: {
						kind: req.flow,
						expiresAt: "2027-01-15T08:01:00.000Z",
					},
					expiresAt: "2027-01-15T08:01:00.000Z",
				};
			},
			"dalgona/auth/submit": () => ({
				transactionId: "tx-reporter",
				target: { kind: "reporter", id: "sentry" },
				state: "succeeded",
				expiresAt: "2027-01-15T08:01:00.000Z",
			}),
			"dalgona/auth/cancel": () => ({ status: "cancelled" }),
			"dalgona/auth/logout": (params) => {
				loggedOut.push(params);
				return { signedIn: false };
			},
		});
		const session = new Session(dial);
		await startConnected(session);
		await session.loadLoginProviders();

		await session.startLogin("linear", "browserCallback");
		await session.startLogin("sentry", "apiKey", "sk-reporter");
		await session.logoutProvider("linear");
		await session.logoutProvider("sentry");

		expect(started[0]).toMatchObject({
			target: { kind: "mcp", name: "linear", threadId: "t-9" },
			flow: "browserCallback",
		});
		expect(started[1]).toMatchObject({
			target: { kind: "reporter", id: "sentry" },
			flow: "apiKey",
		});
		expect(loggedOut[0]).toMatchObject({
			target: { kind: "mcp", name: "linear", threadId: "t-9" },
		});
		expect(loggedOut[1]).toMatchObject({
			target: { kind: "reporter", id: "sentry" },
		});
		session.stop();
	});
});

describe("auto effort display", () => {
	beforeEach(() => {
		vi.stubGlobal("history", { replaceState: vi.fn() });
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	function effortNotice(
		threadId: string,
		turnId: string,
		effort: string,
		auto?: boolean,
	): AppNotification {
		const parsed = parseNotification({
			method: "dalgona/turn/effort",
			params: {
				threadId,
				turnId,
				effort,
				...(auto === undefined ? {} : { auto }),
			},
		});
		if (parsed === null) throw new Error("turn effort did not parse");
		return parsed;
	}

	async function resumed(
		extra: Record<string, JsonValue> = {},
	): Promise<{ session: Session; port: FakePort }> {
		const base = resumeAnswer("t1");
		const { dial, ports } = fakeDial("t1", {
			"thread/resume": (params) => ({
				...base(params),
				reasoningEffort: "auto",
				...extra,
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		const port = ports[0];
		if (port === undefined) throw new Error("no port was dialled");
		return { session, port };
	}

	test("thread default auto overrides the global low effort", async () => {
		const { dial } = fakeDial("none", {
			"config/read": () => ({
				config: { model: "gpt-test", model_reasoning_effort: "low" },
				origins: {},
			}),
			"dalgona/role/set": () => ({
				scope: "thread",
				role: "default",
				effort: "auto",
				inherited: false,
			}),
		});
		const session = new Session(dial);
		session.start(location);
		await openThread(session, "t1");
		await session.setRole("default", "", "auto", "thread");
		expect(session.status.effort).toBe("auto");
		session.stop();
	});

	test.each(["before resume", "during read", "after read"])(
		"read cannot replace a live effort pick delivered %s",
		async (phase) => {
			vi.useFakeTimers();
			const { dial, ports } = fakeDial("none", {
				"thread/resume": (params) => ({
					...resumeAnswer("none")(params),
					turnEffort: "low",
					turnEffortAuto: true,
				}),
				"thread/read": resumeAnswer("t1"),
			});
			const session = new Session(dial);
			try {
				await startConnected(session);
				const port = ports[0];
				if (!port) throw new Error("missing port");
				const read = Promise.withResolvers<void>();
				holdMethod(port, "thread/read", read.promise);
				const selecting = session.selectThread("t1");
				if (phase !== "before resume") await vi.advanceTimersByTimeAsync(0);
				if (phase === "after read") {
					read.resolve();
					await selecting;
				}
				port.deliver(effortNotice("t1", "turn-1", "high", true));
				port.deliver(effortNotice("t1", "other", "low", true));
				read.resolve();
				await selecting;
				expect(session.effortPick).toEqual({ effort: "high", auto: true });
			} finally {
				session.stop();
				vi.useRealTimers();
			}
		},
	);

	test.each(["selection", "next turn", "retry"])(
		"a refused command never interrupts a replacement target after %s",
		async (change) => {
			vi.useFakeTimers();
			const { dial, ports } = fakeDial("t1");
			const session = new Session(dial);
			try {
				await startConnected(session);
				await session.selectThread("t1");
				const port = ports[0];
				if (!port) throw new Error("missing port");
				session.refuseCommandWhileRunning("new");
				const interrupt = session.notices.at(-1)?.actions[0];
				if (!interrupt) throw new Error("missing interrupt");
				if (change === "retry") {
					interrupt.run();
					await vi.advanceTimersByTimeAsync(0);
				}
				const action = session.notices.at(-1)?.actions[0];
				if (!action) throw new Error("missing action");
				expect(action.label).toBe(
					change === "retry" ? "Try again" : "Interrupt",
				);
				if (change === "selection") await session.selectThread("t2");
				port.deliver(turnStarted(session.activeThreadId ?? "", "turn-2"));
				expect(session.running).toBe(true);
				action.run();
				expect(
					port.calls.filter((name) => name === "turn/interrupt"),
				).toHaveLength(change === "retry" ? 1 : 0);
				expect(
					session.notices.some((notice) => notice.text.startsWith("/new ")),
				).toBe(false);
			} finally {
				session.stop();
				vi.useRealTimers();
			}
		},
	);

	test.each(["t1", "t2"])(
		"a live pick during resume from %s outranks the older snapshot",
		async (from) => {
			const { session, port } = await resumed({
				turnEffort: "low",
				turnEffortAuto: true,
			});
			if (from !== "t1") await session.selectThread(from);
			const snapshot = Promise.withResolvers<void>();
			holdMethod(port, "thread/resume", snapshot.promise);
			const selecting = session.selectThread("t1");
			port.deliver(effortNotice("t1", "turn-1", "high", true));
			port.deliver(effortNotice("t1", "other", "low", true));
			snapshot.resolve();
			await selecting;
			expect(session.effortPick).toEqual({ effort: "high", auto: true });
			session.stop();
		},
	);

	test("a completed turn cannot leak a pick into a later resume", async () => {
		const { session, port } = await resumed();
		port.deliver(effortNotice("t1", "turn-1", "high", true));
		expect(session.effortPick?.effort).toBe("high");
		const done = parseNotification({
			method: "turn/completed",
			params: {
				threadId: "t1",
				turn: { id: "turn-1", status: "completed", items: [], error: null },
			},
		});
		if (done === null) throw new Error("completion did not parse");
		port.deliver(done);
		await session.selectThread("t1");
		expect(session.running).toBe(true);
		expect(session.effortPick).toBeNull();
		session.stop();
	});

	test("resume keeps auto and its seeded pick expires when a new turn starts", async () => {
		const { session, port } = await resumed({
			turnEffort: "high",
			turnEffortAuto: true,
		});
		expect(session.status.effort).toBe("auto");
		expect(session.effortPick).toEqual({ effort: "high", auto: true });
		port.deliver(turnStarted("t1", "turn-2"));
		expect(session.effortPick).toBeNull();
		session.stop();
	});

	test("a pick for another thread or an older turn does not change the display", async () => {
		const { session, port } = await resumed();
		expect(session.effortPick).toBeNull();
		port.deliver(effortNotice("t2", "turn-1", "xhigh", true));
		expect(session.effortPick).toBeNull();
		port.deliver(effortNotice("t1", "turn-1", "high", true));
		expect(session.effortPick).toEqual({ effort: "high", auto: true });
		port.deliver(turnStarted("t1", "turn-2"));
		expect(session.effortPick).toBeNull();
		port.deliver(effortNotice("t1", "turn-2", "low", true));
		port.deliver(effortNotice("t1", "turn-1", "xhigh", true));
		expect(session.effortPick).toEqual({ effort: "low", auto: true });
		expect(session.status.effort).toBe("auto");
		session.stop();
	});

	test("a missing auto flag parses as a plain level", async () => {
		const { session, port } = await resumed();
		port.deliver(effortNotice("t1", "turn-1", "medium"));
		expect(session.effortPick).toEqual({ effort: "medium", auto: false });
		session.stop();
	});
});
