import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import { RpcClient } from "#lib/protocol.ts";
import { Session } from "#lib/session.svelte.ts";

const scope = { threadId: "alpha", turnId: "turn-a" };
const started = { ...scope, startedAtMs: 1000 };
const active = { type: "active", activeFlags: [] };
const threads = ["alpha", "beta", "gamma"].map((id) => ({
	id,
	name: id,
	cwd: "/work",
	updatedAt: 1,
	status: active,
	turns: [],
}));
const answers: Record<string, object> = {
	initialize: {
		userAgent: "dalgona/test",
		codexHome: "/work",
		platformFamily: "unix",
		platformOs: "linux",
	},
	"thread/list": { data: threads, nextCursor: null },
	"model/list": { data: [] },
	"config/read": { config: { model: "gpt-test" }, origins: {} },
	"dalgona/settings/read": { version: "a".repeat(64), settings: [] },
	"dalgona/keywords/list": [],
	"dalgona/advisor/status": [],
	"dalgona/capabilities/read": {},
};
function snapshot(threadId: string, text: string) {
	const thread = threads.find((row) => row.id === threadId);
	if (!thread) throw new Error(`Unexpected resume: ${threadId}`);
	return {
		thread: {
			...thread,
			turns: [
				{
					id: scope.turnId,
					status: "inProgress",
					items: [{ type: "agentMessage", id: "a", text }],
				},
			],
		},
		cwd: "/work",
		model: "gpt-test",
		modelProvider: "openai",
		approvalPolicy: "on-request",
		approvalsReviewer: "user",
		sandbox: "workspace-write",
	};
}

let wire: ServerSocket;
class ServerSocket extends EventTarget {
	static readonly OPEN = 1;
	readyState = ServerSocket.OPEN;
	readonly resumes = new Map<string, number>();
	constructor() {
		super();
		wire = this;
		queueMicrotask(() => this.dispatchEvent(new Event("open")));
	}
	close() {
		if (this.readyState !== ServerSocket.OPEN) return;
		this.readyState = 3;
		this.dispatchEvent(new Event("close"));
	}
	deliver(frame: object) {
		this.dispatchEvent(
			new MessageEvent("message", {
				data: JSON.stringify({ jsonrpc: "2.0", ...frame }),
			}),
		);
	}
	send(data: string) {
		const request: unknown = JSON.parse(data);
		if (
			!request ||
			typeof request !== "object" ||
			!("method" in request) ||
			typeof request.method !== "string"
		)
			throw new Error(data);
		if (!("id" in request) || typeof request.id !== "number") return;
		const { method, id } = request;
		if (method === "thread/resume" && "params" in request) {
			const params = request.params;
			if (
				!params ||
				typeof params !== "object" ||
				!("threadId" in params) ||
				typeof params.threadId !== "string"
			)
				throw new Error(data);
			this.resumes.set(params.threadId, id);
			return;
		}
		const result = answers[method];
		if (!result) throw new Error(data);
		queueMicrotask(() => this.deliver({ id, result }));
	}
	resume(threadId: string, text: string) {
		const id = this.resumes.get(threadId);
		if (id === undefined) throw new Error(`No resume for ${threadId}`);
		this.resumes.delete(threadId);
		this.deliver({ id, result: snapshot(threadId, text) });
	}
	delta(delta: string) {
		this.deliver({
			method: "item/agentMessage/delta",
			params: { ...scope, itemId: "a", delta },
		});
	}
}

let session: Session;
async function paint() {
	await vi.advanceTimersByTimeAsync(32);
	await tick();
}
function messages() {
	const transcript = screen.getByRole("region", { name: "Transcript" });
	expect(screen.queryByRole("button", { name: "Reload" })).toBeNull();
	return Array.from(transcript.querySelectorAll("article .prose"), (row) =>
		row.textContent.trim(),
	);
}

beforeEach(async () => {
	vi.useFakeTimers();
	vi.stubGlobal("WebSocket", ServerSocket);
	session = new Session((url, handlers) => new RpcClient(url, handlers));
	session.start({
		hash: "#token=test",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	await paint();
	const opened = session.selectThread("alpha");
	wire.resume("alpha", "first");
	await opened;
	render(App, { props: { session } });
	await paint();
	expect(messages()).toEqual(["first"]);
});
afterEach(() => {
	cleanup();
	session.stop();
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

test("an older status cannot clear the open thread's waiting tag; the next status can", async () => {
	const status = (seq: number, activeFlags: string[]) =>
		wire.deliver({
			method: "thread/status/changed",
			params: {
				threadId: "alpha",
				seq,
				status: { type: "active", activeFlags },
			},
		});
	const header = () => document.querySelector(".thread-head")?.textContent;
	status(8, ["waitingOnApproval"]);
	await tick();
	expect(header()).toContain("Waiting");
	status(7, []);
	await tick();
	expect(header()).toContain("Waiting");
	status(9, []);
	await tick();
	expect(header()).toContain("Working");
	expect(messages()).toEqual(["first"]);
});

test("duplicate starts preserve the delta received before its start in a single message", async () => {
	const start = {
		method: "item/started",
		params: { ...started, item: { id: "b", type: "agentMessage", text: "" } },
	};
	wire.deliver({
		method: "item/agentMessage/delta",
		params: { ...scope, itemId: "b", delta: "early" },
	});
	await paint();
	expect(messages()).toEqual(["first", "early"]);
	wire.deliver(start);
	await paint();
	expect(messages()).toEqual(["first", "early"]);
	wire.deliver(start);
	wire.deliver({
		method: "item/agentMessage/delta",
		params: { ...scope, itemId: "b", delta: "tail" },
	});
	await paint();
	expect(messages()).toEqual(["first", "earlytail"]);
});

test("an unknown thread cannot insert a message into the active turn", async () => {
	wire.deliver({
		method: "item/started",
		params: {
			...started,
			threadId: "stranger",
			item: { type: "agentMessage", id: "b", text: "foreign" },
		},
	});
	wire.delta("local");
	await paint();
	expect(messages()).toEqual(["firstlocal"]);
});

test("an unknown item kind remains legible without interrupting live messages", async () => {
	wire.deliver({
		method: "item/started",
		params: {
			...started,
			item: { id: "future", type: "futureItem", text: "unrecognized" },
		},
	});
	await paint();
	expect(
		screen.getByRole("region", { name: "Transcript" }).textContent,
	).toContain("Future item");
	wire.delta("after");
	await paint();
	expect(messages()).toEqual(["firstafter"]);
});

test("an unknown command status stays verbatim while the turn continues", async () => {
	wire.deliver({
		method: "item/started",
		params: {
			...started,
			item: {
				id: "cmd",
				type: "commandExecution",
				command: "pwd",
				cwd: "/work",
				commandActions: [],
				status: "futureState",
			},
		},
	});
	wire.delta("continues");
	await paint();
	expect(
		screen.getByRole("region", { name: "Transcript" }).textContent,
	).toContain("futureState");
	expect(messages()).toEqual(["firstcontinues"]);
});

test("an unsolicited reply cannot consume an outstanding resume or supply its history", async () => {
	const opened = session.selectThread("beta");
	expect(wire.resumes.has("beta")).toBe(true);
	wire.deliver({ id: 999999, result: snapshot("gamma", "unsolicited") });
	await paint();
	expect(document.querySelector(".thread-head")?.textContent).toContain(
		"alpha",
	);
	wire.resume("beta", "requested");
	await opened;
	await paint();
	expect(messages()).toEqual(["requested"]);
	expect(document.querySelector(".thread-head")?.textContent).toContain("beta");
});

test("a closed resume panel's reply cannot replace a newer selection or close its dialog", async () => {
	session.openPanel("resume");
	await paint();
	const dialog = screen.getByRole("dialog");
	await fireEvent.click(within(dialog).getByRole("button", { name: "beta" }));
	expect(
		within(dialog)
			.getByRole("button", { name: "beta" })
			.getAttribute("aria-disabled"),
	).toBe("true");
	await fireEvent.keyDown(dialog, { key: "Escape" });
	expect(screen.queryByRole("dialog")).toBeNull();
	const opened = session.selectThread("gamma");
	wire.resume("gamma", "new selection");
	await opened;
	session.openPanel("resume");
	await paint();
	const reopened = screen.getByRole("dialog");
	wire.resume("beta", "stale selection");
	await paint();
	expect(messages()).toEqual(["new selection"]);
	expect(screen.getByRole("dialog")).toBe(reopened);
});

test("reconnect replaces partial text with the full replay and appends live text exactly once", async () => {
	const journal = ["first", "online", "offline", "live"];
	wire.delta("online");
	await paint();
	expect(messages()).toEqual([journal.slice(0, 2).join("")]);
	wire.close();
	await tick();
	expect(document.querySelector(".thread-head")?.textContent).toContain(
		"Offline",
	);
	const connected = session.connect();
	await paint();
	wire.resume("alpha", journal.slice(0, 3).join(""));
	await connected;
	await paint();
	expect(messages()).toEqual(["firstonlineoffline"]);
	wire.delta("live");
	await paint();
	expect(messages()).toEqual([journal.join("")]);
});

test("a one MiB delta preserves every byte between adjacent frames", async () => {
	const body = `${"x".repeat(1024 * 1024 - 4)}tail`;
	wire.delta(body);
	wire.delta("next");
	await paint();
	const rows = messages();
	expect(rows.map((row) => row.length)).toEqual([body.length + 9]);
	expect(rows[0]).toBe(`first${body}next`);
});

test("raw HTML stays literal in both streamed and completed messages", async () => {
	const html =
		'<script>malicious()</script><img src=x onerror="malicious()"><b>bold</b>';
	wire.delta(html);
	await paint();
	const check = (suffix: string) => {
		expect(
			screen
				.getByRole("region", { name: "Transcript" })
				.querySelector("script, img, b, [onerror]"),
		).toBeNull();
		expect(messages()).toEqual([`first${html}${suffix}`]);
	};
	check("");
	wire.deliver({
		method: "item/completed",
		params: {
			...scope,
			completedAtMs: 2000,
			item: { id: "a", type: "agentMessage", text: `first${html} (done)` },
		},
	});
	await paint();
	check(" (done)");
});
