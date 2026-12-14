import { cleanup, fireEvent, render, screen } from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, test, vi } from "vitest";
import LoginPanel from "#lib/components/panels/LoginPanel.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	AppNotification,
	ApprovalRequest,
	AuthFlowKind,
	AuthTargetKind,
	JsonValue,
	RequestId,
	RpcHandlers,
} from "#lib/types.ts";
import {
	InvalidPayload,
	parseLoginProvidersResponse,
} from "#lib/validation.ts";

afterEach(cleanup);

type Answer = (params: JsonValue) => JsonValue;

interface Call {
	readonly method: string;
	readonly params: JsonValue;
}

const uuidV7Pattern =
	/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

const expiresAt = "2027-01-15T08:01:00.000Z";

const location = {
	hash: "#token=abc",
	host: "localhost:7437",
	pathname: "/",
	protocol: "http:",
	search: "",
};

class FakeRpc implements RpcPort {
	private readonly log: Call[] = [];

	get calls(): readonly Call[] {
		return this.log;
	}
	private readonly handlers: RpcHandlers;
	private readonly table: Record<string, Answer>;

	constructor(handlers: RpcHandlers, table: Record<string, Answer>) {
		this.handlers = handlers;
		this.table = table;
	}

	open(): Promise<void> {
		this.handlers.onStateChange("connected");
		return Promise.resolve();
	}

	call<T>(
		method: string,
		params: JsonValue,
		parse: (value: unknown) => T,
	): Promise<T> {
		this.log.push({ method, params });
		const answer = this.table[method];
		if (answer === undefined) {
			return Promise.reject(new Error(`no answer for ${method}`));
		}
		try {
			return Promise.resolve(parse(answer(params)));
		} catch (error) {
			return Promise.reject(error);
		}
	}

	notify(_method: string, _params: JsonValue): void {}

	deliver(notification: AppNotification): void {
		this.handlers.onNotification(notification);
	}

	request(request: ApprovalRequest): void {
		this.handlers.onRequest(request);
	}

	respond(_id: RequestId, _result: JsonValue): void {}

	close(): void {}
}

const baseAnswers: Record<string, Answer> = {
	initialize: () => ({
		userAgent: "dalgona/0.1.0",
		codexHome: "/home/dev/.codex",
		platformFamily: "unix",
		platformOs: "linux",
	}),
	"thread/list": () => ({ data: [], nextCursor: null }),
	"model/list": () => ({ data: [] }),
	"config/read": () => ({ config: { model: "gpt-test" }, origins: {} }),
	"dalgona/keywords/list": () => [],
	"dalgona/settings/read": () => ({ version: "a".repeat(64), settings: [] }),
};

async function connected(
	table: Record<string, Answer>,
): Promise<{ session: Session; rpc: FakeRpc }> {
	let rpc: FakeRpc | undefined;
	const session = new Session(
		(_url, handlers) => {
			rpc = new FakeRpc(handlers, { ...baseAnswers, ...table });
			return rpc;
		},
		() => {},
	);
	session.start(location);
	await vi.waitFor(() => expect(session.connection).toBe("connected"));
	if (rpc === undefined) throw new Error("no rpc port");
	return { session, rpc };
}

function providers(
	list: readonly {
		id?: string;
		kind?: AuthTargetKind;
		name?: string;
		threadId?: string;
		flows: readonly AuthFlowKind[];
		signedIn: boolean;
		displayName?: string;
		unavailableReason?: string;
		keyHint?: string;
	}[],
): Answer {
	return () => ({
		targets: list.map((item) => ({
			target: {
				kind: item.kind ?? "provider",
				...(item.id === undefined ? {} : { id: item.id }),
				...(item.name === undefined ? {} : { name: item.name }),
				...(item.threadId === undefined ? {} : { threadId: item.threadId }),
			},
			displayName: item.displayName ?? item.id ?? item.name ?? "",
			signedIn: item.signedIn,
			flows: item.flows,
			...(item.unavailableReason === undefined
				? {}
				: { unavailableReason: item.unavailableReason }),
			...(item.keyHint === undefined ? {} : { keyHint: item.keyHint }),
		})),
	});
}

function apiKeyStart(
	provider: string,
	transactionId: string = "tx-1",
): JsonValue {
	return {
		transactionId,
		target: { kind: "provider", id: provider },
		state: "awaitingInput",
		challenge: { kind: "apiKey", expiresAt },
		expiresAt,
	};
}

function authSucceeded(
	provider: string,
	transactionId: string = "tx-1",
): JsonValue {
	return {
		transactionId,
		target: { kind: "provider", id: provider },
		state: "succeeded",
		expiresAt,
	};
}

function browserStart(
	provider: string,
	transactionId: string = "tx-1",
	authorizationUrl: string = "https://auth.example/start",
): JsonValue {
	return {
		transactionId,
		target: { kind: "provider", id: provider },
		state: "waiting",
		challenge: { kind: "browserCallback", authorizationUrl, expiresAt },
		expiresAt,
	};
}

describe("login panel", () => {
	test("an API key login starts a transaction and submits the key with UUIDv7 operationIds", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai"),
			"dalgona/auth/submit": () => authSucceeded("openai"),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		await fireEvent.input(screen.getByLabelText("API key for openai"), {
			target: { value: "sk-test" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await vi.waitFor(() =>
			expect(
				rpc.calls.some((call) => call.method === "dalgona/auth/submit"),
			).toBe(true),
		);
		const start = rpc.calls.find(
			(call) => call.method === "dalgona/auth/start",
		);
		expect(start?.params).toEqual({
			target: { kind: "provider", id: "openai" },
			flow: "apiKey",
			operationId: expect.stringMatching(uuidV7Pattern),
		});
		const submit = rpc.calls.find(
			(call) => call.method === "dalgona/auth/submit",
		);
		expect(submit?.params).toEqual({
			transactionId: "tx-1",
			response: { kind: "apiKey", value: "sk-test" },
			operationId: expect.stringMatching(uuidV7Pattern),
		});
	});

	test("an API key login sends the key exactly as typed and refuses a blank one", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai"),
			"dalgona/auth/submit": () => authSucceeded("openai"),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		const field = screen.getByLabelText("API key for openai");
		await fireEvent.input(field, { target: { value: " \u3000 " } });
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		expect(screen.getByText("Enter the API key.")).toBeTruthy();
		expect(document.activeElement).toBe(field);
		expect(field.getAttribute("aria-invalid")).toBe("true");
		expect(
			rpc.calls.filter((call) => call.method === "dalgona/auth/start"),
		).toEqual([]);
		await fireEvent.input(field, { target: { value: "  sk-test  " } });
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await vi.waitFor(() =>
			expect(
				rpc.calls.find((call) => call.method === "dalgona/auth/submit")?.params,
			).toEqual({
				transactionId: "tx-1",
				response: { kind: "apiKey", value: "  sk-test  " },
				operationId: expect.stringMatching(uuidV7Pattern),
			}),
		);
	});

	test("an API key with a lone surrogate or NUL starts no login and alerts on its field", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai"),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		const field = screen.getByLabelText(
			"API key for openai",
		) as HTMLInputElement;
		const cases = [
			[
				"sk-bad\ud800",
				"This text has an incomplete character. Retype the last character.",
			],
			["sk-\u0000nul", "This text has a NUL character. Remove it to continue."],
		] as const;
		for (const [value, message] of cases) {
			const region = document.getElementById(
				field.getAttribute("aria-describedby") ?? "",
			);
			await fireEvent.input(field, { target: { value } });
			expect(region?.getAttribute("role")).toBe("alert");
			expect(region?.textContent).toBe("");
			await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
			expect(screen.getByRole("alert")).toBe(region);
			expect(region?.textContent).toBe(message);
			expect(field.value).toBe(value);
		}
		expect(
			rpc.calls.filter((call) => call.method === "dalgona/auth/start"),
		).toEqual([]);
	});

	test("an API key paste with a line break inserts nothing and says why", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		const field = screen.getByLabelText(
			"API key for openai",
		) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: "sk-" } });
		const clipboardData = {
			getData: (type: string) => (type === "text/plain" ? "sk-test\n" : ""),
		};
		expect(await fireEvent.drop(field, { dataTransfer: clipboardData })).toBe(
			false,
		);
		expect(field.value).toBe("sk-");
		expect(
			screen.getByText("This field takes one line. Nothing was pasted."),
		).toBeTruthy();
		await fireEvent.input(field, { target: { value: "sk-" } });
		expect(await fireEvent.paste(field, { clipboardData })).toBe(false);
		expect(field.value).toBe("sk-");
		expect(
			screen.getByText("This field takes one line. Nothing was pasted."),
		).toBeTruthy();
	});

	test("Backspace in the API key field selects the whole conjoining Hangul cluster", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		const field = screen.getByLabelText(
			"API key for openai",
		) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: "a\u1100\u1161\u11a8" } });
		field.setSelectionRange(4, 4);
		await fireEvent.keyDown(field, { key: "Backspace" });
		expect([field.selectionStart, field.selectionEnd]).toEqual([1, 4]);
	});

	test("a browser login waits for dalgona/auth/completed and reloads models", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "chatgpt",
					flows: ["browserCallback", "deviceCode"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": () => browserStart("chatgpt"),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/chatgpt/));
		await fireEvent.click(screen.getByRole("button", { name: "Continue" }));
		const link = await screen.findByRole("link", {
			name: "Open sign-in page",
		});
		expect(link.getAttribute("href")).toBe("https://auth.example/start");
		expect(
			rpc.calls.find((call) => call.method === "dalgona/auth/start")?.params,
		).toEqual({
			target: { kind: "provider", id: "chatgpt" },
			flow: "browserCallback",
			callbackMode: "backendLoopback",
			operationId: expect.stringMatching(uuidV7Pattern),
		});
		expect(
			rpc.calls.filter((call) => call.method === "model/list"),
		).toHaveLength(1);
		rpc.deliver({
			type: "loginCompleted",
			transactionId: "tx-1",
			target: { kind: "provider", id: "chatgpt" },
			provider: "chatgpt",
			state: "succeeded",
			success: true,
			error: null,
		});
		await vi.waitFor(() =>
			expect(
				rpc.calls.filter((call) => call.method === "model/list"),
			).toHaveLength(2),
		);
		expect(session.panel).toBeNull();
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Signed in to chatgpt",
		);
	});

	test("focus moves to End login when Continue gives way to the waiting view", async () => {
		const answer = Promise.withResolvers<unknown>();
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "chatgpt",
					flows: ["browserCallback", "deviceCode"],
					signedIn: false,
				},
			]),
		});
		const call = rpc.call.bind(rpc);
		vi.spyOn(rpc, "call").mockImplementation((method, params, parse) => {
			if (method !== "dalgona/auth/start") return call(method, params, parse);
			return answer.promise.then(() => parse(browserStart("chatgpt")));
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/chatgpt/));
		const button = screen.getByRole("button", { name: "Continue" });
		button.focus();
		expect(document.activeElement).toBe(button);
		await userEvent.click(button);
		await screen.findByText("Waiting for sign-in…");
		await vi.waitFor(() =>
			expect(document.activeElement).toBe(
				screen.getByRole("button", { name: "End login" }),
			),
		);
		answer.resolve(null);
	});

	test("a failed login keeps the panel open with Try again", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "chatgpt",
					flows: ["browserCallback", "deviceCode"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": () => {
				throw new Error("chatgpt login is not available");
			},
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/chatgpt/));
		await fireEvent.click(screen.getByRole("button", { name: "Continue" }));
		await vi.waitFor(() =>
			expect(
				session.notices.find((notice) => notice.tone === "error")?.text,
			).toBe("Login failed: chatgpt login is not available"),
		);
		const failure = session.notices.find((notice) => notice.tone === "error");
		expect(failure?.actions.map((action) => action.label)).toEqual([
			"Try again",
		]);
		expect(session.panel).toBe("login");
		expect(screen.getByRole("button", { name: "Continue" })).toBeTruthy();
	});

	test("Log in stays focusable and reports aria-disabled while the API key login runs", async () => {
		const answer = Promise.withResolvers<void>();
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/submit": () => authSucceeded("openai"),
		});
		const start = vi.fn();
		const call = rpc.call.bind(rpc);
		vi.spyOn(rpc, "call").mockImplementation((method, params, parse) => {
			if (method !== "dalgona/auth/start") return call(method, params, parse);
			start(params);
			return answer.promise.then(() => parse(apiKeyStart("openai")));
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		const field = screen.getByLabelText(
			"API key for openai",
		) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: "sk-test" } });
		const button = screen.getByRole("button", { name: "Log in" });
		const user = userEvent.setup();
		button.focus();
		await user.keyboard("{Enter}");
		expect(start).toHaveBeenCalledOnce();
		expect(document.activeElement).toBe(button);
		expect(button.getAttribute("aria-disabled")).toBe("true");
		expect(button.hasAttribute("disabled")).toBe(false);
		expect(field.disabled).toBe(false);
		expect(field.readOnly).toBe(true);
		await user.keyboard("{Enter}");
		await user.click(button);
		field.focus();
		await user.keyboard("{Enter}");
		expect(document.activeElement).toBe(field);
		expect(start).toHaveBeenCalledOnce();
		answer.resolve();
		await vi.waitFor(() =>
			expect(button.hasAttribute("aria-disabled")).toBe(false),
		);
		expect(field.readOnly).toBe(false);
	});

	test("a failed API key login keeps the field editable and starts fresh on retry", async () => {
		let attempt = 0;
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai", `tx-${attempt + 1}`),
			"dalgona/auth/submit": () => {
				attempt += 1;
				if (attempt === 1) {
					return {
						transactionId: "tx-1",
						target: { kind: "provider", id: "openai" },
						state: "failed",
						error: "openai did not accept the API key",
						expiresAt,
					};
				}
				return authSucceeded("openai", "tx-2");
			},
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		const field = screen.getByLabelText(
			"API key for openai",
		) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: "sk-wrong" } });
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await screen.findByText("openai did not accept the API key");
		expect(field.disabled).toBe(false);
		expect(
			(screen.getByRole("button", { name: "Log in" }) as HTMLButtonElement)
				.disabled,
		).toBe(false);
		const errorId = field.getAttribute("aria-describedby") ?? "";
		expect(document.getElementById(errorId)?.textContent).toBe(
			"openai did not accept the API key",
		);
		expect(screen.getByRole("alert").id).toBe(errorId);
		await fireEvent.input(field, { target: { value: "sk-good" } });
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await vi.waitFor(() =>
			expect(
				rpc.calls.filter((call) => call.method === "dalgona/auth/submit").at(-1)
					?.params,
			).toEqual({
				transactionId: "tx-2",
				response: { kind: "apiKey", value: "sk-good" },
				operationId: expect.stringMatching(uuidV7Pattern),
			}),
		);
	});

	test("decider login success explains how to choose the vendor", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai"),
			"dalgona/auth/submit": () => authSucceeded("openai"),
		});
		session.openLoginFor("openai");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await screen.findByLabelText("API key for openai");
		await session.startLogin("openai", "apiKey", "sk-test");
		rpc.deliver({
			type: "loginCompleted",
			transactionId: "tx-1",
			target: { kind: "provider", id: "openai" },
			provider: "openai",
			state: "succeeded",
			success: true,
			error: null,
		});
		expect(session.notices.map((notice) => notice.text)).toContainEqual(
			expect.stringMatching(/Presets.*Decider.*choose openai/),
		);
	});

	test("an API key login closes when the server confirms it", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai"),
			"dalgona/auth/submit": () => authSucceeded("openai"),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		await fireEvent.input(screen.getByLabelText("API key for openai"), {
			target: { value: "sk-test" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await vi.waitFor(() =>
			expect(
				rpc.calls.some((call) => call.method === "dalgona/auth/submit"),
			).toBe(true),
		);
		rpc.deliver({
			type: "loginCompleted",
			transactionId: "tx-1",
			target: { kind: "provider", id: "openai" },
			provider: "openai",
			state: "succeeded",
			success: true,
			error: null,
		});
		expect(session.panel).toBeNull();
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Signed in to openai",
		);
	});

	test("a multi-flow provider offers every advertised flow including manualCode paste submission", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "anthropic",
					flows: ["apiKey", "manualCode"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": () => ({
				transactionId: "tx-manual",
				target: { kind: "provider", id: "anthropic" },
				state: "waiting",
				challenge: {
					kind: "manualCode",
					authorizationUrl: "https://auth.example/anthropic",
					prompt: "Paste the redirect URL or the authorization code",
					expiresAt,
				},
				expiresAt,
			}),
			"dalgona/auth/submit": () => ({
				transactionId: "tx-manual",
				target: { kind: "provider", id: "anthropic" },
				state: "exchanging",
				expiresAt,
			}),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/anthropic/));
		expect(screen.getByLabelText("API key for anthropic")).toBeDefined();
		await fireEvent.click(screen.getByLabelText("Sign in"));
		await fireEvent.click(screen.getByRole("button", { name: "Continue" }));
		const field = await screen.findByLabelText(
			"Redirect URL or authorization code",
		);
		await fireEvent.input(field, { target: { value: "code-abc#state1" } });
		await fireEvent.click(screen.getByRole("button", { name: "Submit code" }));
		await vi.waitFor(() =>
			expect(
				rpc.calls.find((call) => call.method === "dalgona/auth/submit")?.params,
			).toEqual({
				transactionId: "tx-manual",
				response: { kind: "authorizationCode", value: "code-abc#state1" },
				operationId: expect.stringMatching(uuidV7Pattern),
			}),
		);
	});

	test("a signed-in provider offers Sign out through dalgona/auth/logout", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: true },
			]),
			"dalgona/auth/logout": () => ({ signedIn: false }),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/openai/));
		await fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
		await vi.waitFor(() =>
			expect(
				rpc.calls.find((call) => call.method === "dalgona/auth/logout")?.params,
			).toEqual({
				target: { kind: "provider", id: "openai" },
				operationId: expect.stringMatching(uuidV7Pattern),
			}),
		);
		expect(session.notices.map((notice) => notice.text)).toContain(
			"Signed out of openai",
		);
	});

	test("a panel with no provider still shows a Close button", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([]),
		});
		const onClose = vi.fn();
		session.openPanel("login");
		render(LoginPanel, { props: { session, open: true, onClose } });
		await vi.waitFor(() =>
			expect(rpc.calls.map((call) => call.method)).toContain(
				"dalgona/auth/providers",
			),
		);
		expect(screen.queryAllByRole("radio")).toHaveLength(0);
		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(onClose).toHaveBeenCalledTimes(1);
	});

	test("a failed API key login keeps the Close button", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": () => apiKeyStart("openai"),
			"dalgona/auth/submit": () => {
				throw new Error("openai did not accept the API key");
			},
		});
		const onClose = vi.fn();
		session.openPanel("login");
		render(LoginPanel, { props: { session, open: true, onClose } });
		await fireEvent.click(await screen.findByLabelText(/openai/));
		await fireEvent.input(screen.getByLabelText("API key for openai"), {
			target: { value: "sk-wrong" },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Log in" }));
		await screen.findByText("openai did not accept the API key");
		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(onClose).toHaveBeenCalledTimes(1);
	});

	test("a provider with no flows leaves the panel with a Close button", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "copilot", flows: [], signedIn: false },
			]),
		});
		const onClose = vi.fn();
		session.openPanel("login");
		render(LoginPanel, { props: { session, open: true, onClose } });
		await fireEvent.click(await screen.findByLabelText(/copilot/));
		expect(screen.getByText("dalgona login copilot")).toBeDefined();
		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(onClose).toHaveBeenCalledTimes(1);
	});

	test("Close leaves a pending browser login and cancels it once", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "chatgpt",
					flows: ["browserCallback", "deviceCode"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": () => browserStart("chatgpt"),
			"dalgona/auth/cancel": () => ({ status: "cancelled" }),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: () => session.closePanel() },
		});
		await fireEvent.click(await screen.findByLabelText(/chatgpt/));
		await fireEvent.click(screen.getByRole("button", { name: "Continue" }));
		await screen.findByRole("link", { name: "Open sign-in page" });
		await fireEvent.click(screen.getByRole("button", { name: "Close" }));
		expect(session.panel).toBeNull();
		expect(cancelCalls(rpc)).toEqual([
			{ method: "dalgona/auth/cancel", params: { transactionId: "tx-1" } },
		]);
	});

	test("a settings save leaves a pending browser login alone", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/start": () => browserStart("chatgpt"),
			"config/batchWrite": () => ({
				filePath: "/home/settings.toml",
				status: "ok",
				version: "v2",
			}),
		});
		session.openPanel("settings");
		await session.startLogin("chatgpt", "browserCallback");
		expect(
			await session.saveSettings([{ keyPath: "verbosity", value: "high" }]),
		).toBe(true);
		expect(cancelCalls(rpc)).toEqual([]);
		expect(session.login?.transactionId).toBe("tx-1");
	});

	test("renders Signed in, Providers, and Runners sections, filters by aliases, and removes a slot", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": () => ({
				targets: [
					{
						target: { kind: "provider", id: "openai" },
						displayName: "OpenAI",
						signedIn: true,
						accountLabel: "work@example.com",
						flows: ["browserCallback", "apiKey"],
						group: "signedIn",
						order: 0,
						aliases: ["chatgpt", "codex"],
						slots: [
							{
								id: "slot-work",
								index: 0,
								label: "work@example.com",
								kind: "oauth",
								source: "store",
								status: "active",
								active: true,
							},
							{
								id: "slot-personal",
								index: 1,
								label: "personal@example.com",
								kind: "apiKey",
								source: "env",
								status: "ready",
							},
						],
					},
					{
						target: { kind: "provider", id: "anthropic" },
						displayName: "Anthropic",
						signedIn: false,
						flows: ["apiKey", "manualCode"],
						group: "providers",
						order: 1,
						aliases: ["claude"],
					},
					{
						target: { kind: "provider", id: "codex-cli" },
						displayName: "Codex CLI",
						signedIn: false,
						flows: ["browserCallback"],
						group: "runners",
						order: 2,
						aliases: ["cli-runner"],
					},
				],
			}),
			"dalgona/auth/logout": () => ({ signedIn: true }),
		});

		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});

		const signedInSection = await screen.findByRole("region", {
			name: "Signed in",
		});
		const providersSection = screen.getByRole("region", { name: "Providers" });
		const runnersSection = screen.getByRole("region", { name: "Runners" });
		expect(signedInSection.textContent).toContain("OpenAI");
		expect(providersSection.textContent).toContain("Anthropic");
		expect(runnersSection.textContent).toContain("Codex CLI");

		const filter = screen.getByLabelText("Filter providers");
		await fireEvent.input(filter, { target: { value: "claude" } });
		expect(screen.queryByRole("region", { name: "Signed in" })).toBeNull();
		expect(screen.queryByRole("region", { name: "Runners" })).toBeNull();
		expect(
			screen.getByRole("region", { name: "Providers" }).textContent,
		).toContain("Anthropic");

		await fireEvent.input(filter, { target: { value: "" } });
		await fireEvent.click(screen.getByLabelText(/OpenAI/));
		expect(screen.getByText("2 accounts")).toBeTruthy();
		expect(
			screen.getAllByText("work@example.com").length,
		).toBeGreaterThanOrEqual(1);
		expect(screen.getByText("personal@example.com")).toBeTruthy();

		await fireEvent.click(
			screen.getByRole("button", { name: "Remove personal@example.com" }),
		);
		await vi.waitFor(() =>
			expect(
				rpc.calls.find((call) => call.method === "dalgona/auth/logout")?.params,
			).toEqual({
				target: { kind: "provider", id: "openai", name: "slot-personal" },
				operationId: expect.stringMatching(uuidV7Pattern),
			}),
		);
	});

	test("the provider filter ranks a prefix above a substring inside a group and ignores a typo", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": () => ({
				targets: [
					{
						target: { kind: "provider", id: "alpha" },
						displayName: "Zeta Open",
						signedIn: false,
						flows: ["apiKey"],
						group: "providers",
						order: 0,
					},
					{
						target: { kind: "provider", id: "beta" },
						displayName: "Open Beta",
						signedIn: false,
						flows: ["apiKey"],
						group: "providers",
						order: 1,
					},
				],
			}),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		const providersSection = await screen.findByRole("region", {
			name: "Providers",
		});
		const filter = screen.getByLabelText("Filter providers");
		await fireEvent.input(filter, { target: { value: "open" } });
		const text = providersSection.textContent ?? "";
		expect(text.indexOf("Open Beta")).toBeGreaterThanOrEqual(0);
		expect(text.indexOf("Open Beta")).toBeLessThan(text.indexOf("Zeta Open"));
		await fireEvent.input(filter, { target: { value: "oepn" } });
		expect(screen.queryByRole("region", { name: "Providers" })).toBeNull();
	});

	test("opening another panel cancels a pending browser login", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "chatgpt",
					flows: ["browserCallback", "deviceCode"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": () => browserStart("chatgpt"),
			"dalgona/auth/cancel": () => ({ status: "cancelled" }),
		});
		session.openPanel("login");
		await session.startLogin("chatgpt", "browserCallback");
		session.openPanel("settings");
		expect(cancelCalls(rpc)).toEqual([
			{ method: "dalgona/auth/cancel", params: { transactionId: "tx-1" } },
		]);
	});

	test("a start response that arrives after the user cancelled is cancelled on the server", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "chatgpt",
					flows: ["browserCallback", "deviceCode"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": () => browserStart("chatgpt", "tx-late"),
			"dalgona/auth/cancel": () => ({ status: "cancelled" }),
		});
		const { promise: gate, resolve: release } = Promise.withResolvers<void>();
		const call = rpc.call.bind(rpc);
		rpc.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> =>
			method === "dalgona/auth/start"
				? gate.then(() => call(method, params, parse))
				: call(method, params, parse);
		session.openPanel("login");
		const pending = session.startLogin("chatgpt", "browserCallback");
		session.cancelLogin();
		release();
		await pending;
		expect(cancelCalls(rpc)).toEqual([
			{ method: "dalgona/auth/cancel", params: { transactionId: "tx-late" } },
		]);
	});

	test("a failed browser login does not reload models", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/start": () => browserStart("chatgpt"),
		});
		await session.startLogin("chatgpt", "browserCallback");
		rpc.deliver({
			type: "loginCompleted",
			transactionId: "tx-1",
			target: { kind: "provider", id: "chatgpt" },
			provider: "chatgpt",
			state: "failed",
			success: false,
			error: "denied",
		});
		expect(modelCalls(rpc)).toHaveLength(1);
		expect(session.login).toBeNull();
		const failure = session.notices.find((notice) => notice.tone === "error");
		expect(failure?.text).toBe("Login failed: denied");
		expect(failure?.actions.map((action) => action.label)).toEqual([
			"Try again",
		]);
	});

	test("another flow's completion does not reload models or end this flow", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/start": () => browserStart("chatgpt"),
		});
		await session.startLogin("chatgpt", "browserCallback");
		rpc.deliver({
			type: "loginCompleted",
			transactionId: "tx-other",
			target: { kind: "provider", id: "chatgpt" },
			provider: "chatgpt",
			state: "succeeded",
			success: true,
			error: null,
		});
		expect(modelCalls(rpc)).toHaveLength(1);
		expect(session.login?.transactionId).toBe("tx-1");
	});

	test("switching flow on the same provider cancels the live API key transaction before starting", async () => {
		const events: string[] = [];
		const cancelGate = Promise.withResolvers<void>();
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "anthropic",
					flows: ["apiKey", "browserCallback"],
					signedIn: false,
				},
			]),
			"dalgona/auth/start": (params) => {
				const flow = (params as { flow?: string })?.flow ?? "";
				events.push(`start:${flow}`);
				return flow === "apiKey"
					? apiKeyStart("anthropic", "tx-key")
					: browserStart("anthropic", "tx-browser");
			},
			"dalgona/auth/submit": () => {
				throw new Error("invalid text: response.value: text_too_large");
			},
			"dalgona/auth/cancel": () => {
				events.push("cancel:tx-key");
				return { status: "cancelled" };
			},
		});
		const baseCall = rpc.call.bind(rpc);
		rpc.call = <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			if (method !== "dalgona/auth/cancel") {
				return baseCall(method, params, parse);
			}
			return cancelGate.promise.then(() => baseCall(method, params, parse));
		};
		await session.startLogin("anthropic", "apiKey", "sk-oversized");
		expect(session.login?.transactionId).toBe("tx-key");
		const switchRun = session.startLogin("anthropic", "browserCallback");
		await Promise.resolve();
		expect(events).toEqual(["start:apiKey"]);
		cancelGate.resolve();
		await switchRun;
		expect(events).toEqual([
			"start:apiKey",
			"cancel:tx-key",
			"start:browserCallback",
		]);
		expect(session.login?.transactionId).toBe("tx-browser");
	});

	test("switching provider cancels the previous live API key transaction before starting", async () => {
		const events: string[] = [];
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
				{ id: "anthropic", flows: ["apiKey"], signedIn: false },
			]),
			"dalgona/auth/start": (params) => {
				const id = (params as { target?: { id?: string } })?.target?.id ?? "";
				events.push(`start:${id}`);
				return apiKeyStart(id, `tx-${id}`);
			},
			"dalgona/auth/submit": (params) => {
				const tx = (params as { transactionId?: string })?.transactionId ?? "";
				if (tx === "tx-openai") {
					throw new Error("invalid text: response.value: text_too_large");
				}
				return authSucceeded("anthropic", tx);
			},
			"dalgona/auth/cancel": (params) => {
				const tx = (params as { transactionId?: string })?.transactionId ?? "";
				events.push(`cancel:${tx}`);
				return { status: "cancelled" };
			},
		});
		await session.startLogin("openai", "apiKey", "sk-oversized");
		expect(session.login?.transactionId).toBe("tx-openai");
		await session.startLogin("anthropic", "apiKey", "sk-ant");
		expect(events).toEqual([
			"start:openai",
			"cancel:tx-openai",
			"start:anthropic",
		]);
		expect(session.login?.transactionId).toBe("tx-anthropic");
	});

	test("manual code submit stays busy and keeps the authorization link while exchanging", async () => {
		const { session, rpc } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "chatgpt", flows: ["manualCode"], signedIn: false },
			]),
			"dalgona/auth/start": () => ({
				transactionId: "tx-manual",
				target: { kind: "provider", id: "chatgpt" },
				state: "waiting",
				challenge: {
					kind: "manualCode",
					authorizationUrl: "https://auth.example/start",
					prompt: "Paste the redirect URL or authorization code",
					expiresAt,
				},
				expiresAt,
			}),
			"dalgona/auth/submit": () => ({
				transactionId: "tx-manual",
				target: { kind: "provider", id: "chatgpt" },
				state: "exchanging",
				expiresAt,
			}),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(await screen.findByLabelText(/chatgpt/));
		await fireEvent.click(screen.getByRole("button", { name: "Continue" }));
		const field = (await screen.findByLabelText(
			"Redirect URL or authorization code",
		)) as HTMLInputElement;
		await fireEvent.click(screen.getByRole("button", { name: "Submit code" }));
		expect(document.activeElement).toBe(field);
		expect(field.getAttribute("aria-invalid")).toBe("true");
		await fireEvent.input(field, { target: { value: "code-123#s1" } });
		const button = screen.getByRole("button", { name: "Submit code" });
		await fireEvent.click(button);
		await vi.waitFor(() =>
			expect(
				rpc.calls.filter((call) => call.method === "dalgona/auth/submit"),
			).toHaveLength(1),
		);
		expect(session.login?.pending).toBe(true);
		expect(session.login?.authorizationUrl).toBe("https://auth.example/start");
		expect(
			screen.getByRole("link", { name: "Open sign-in page" }),
		).toBeTruthy();
		expect(field.readOnly).toBe(true);
		expect(button.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(button);
		expect(
			rpc.calls.filter((call) => call.method === "dalgona/auth/submit"),
		).toHaveLength(1);
	});

	test("manual code submit clears the flow and notifies when the server returns a terminal failure", async () => {
		const { session } = await connected({
			"dalgona/auth/start": () => ({
				transactionId: "tx-manual",
				target: { kind: "provider", id: "chatgpt" },
				state: "waiting",
				challenge: {
					kind: "manualCode",
					authorizationUrl: "https://auth.example/start",
					expiresAt,
				},
				expiresAt,
			}),
			"dalgona/auth/submit": () => ({
				transactionId: "tx-manual",
				target: { kind: "provider", id: "chatgpt" },
				state: "failed",
				error: "token exchange rejected",
				expiresAt,
			}),
		});
		await session.startLogin("chatgpt", "manualCode");
		await session.submitLoginCode("code-123#s1");
		expect(session.login).toBeNull();
		const failure = session.notices.find((notice) => notice.tone === "error");
		expect(failure?.text).toBe("Login failed: token exchange rejected");
		expect(failure?.actions.map((action) => action.label)).toEqual([
			"Try again",
		]);
	});

	test("groups unsigned mcp and reporter targets under Runners when group is omitted", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "openai",
					displayName: "OpenAI",
					flows: ["apiKey"],
					signedIn: false,
				},
				{
					id: "cloudflare",
					displayName: "Cloudflare",
					flows: ["apiKey"],
					signedIn: false,
				},
				{
					kind: "mcp",
					name: "linear",
					displayName: "Linear MCP",
					flows: ["browserCallback"],
					signedIn: false,
				},
				{
					kind: "reporter",
					id: "sentry",
					displayName: "Sentry",
					flows: ["apiKey"],
					signedIn: false,
				},
			]),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await screen.findByLabelText(/Linear MCP/);

		const headings = screen.getAllByRole("heading", { level: 3 });
		expect(headings.map((el) => el.textContent?.trim())).toEqual([
			"Providers",
			"Runners",
		]);
		const providersGroup = headings[0]?.closest("section");
		const runnersGroup = headings[1]?.closest("section");
		expect(providersGroup?.textContent).toContain("OpenAI");
		expect(providersGroup?.textContent).toContain("Cloudflare");
		expect(runnersGroup?.textContent).toContain("Linear MCP");
		expect(runnersGroup?.textContent).toContain("Sentry");
		expect(runnersGroup?.textContent).not.toContain("OpenAI");
		expect(runnersGroup?.textContent).not.toContain("Cloudflare");
	});

	test("a login opened for a provider preselects it once and a later plain login starts with no pick", async () => {
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{ id: "openai", flows: ["apiKey"], signedIn: false },
				{ id: "nace", flows: ["apiKey"], signedIn: false },
			]),
		});
		session.openLoginFor("nace");
		const { rerender } = render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		expect(await screen.findByLabelText("API key for nace")).toBeTruthy();
		expect(session.loginFocus).toBeNull();
		await fireEvent.click(screen.getByLabelText(/openai/));
		expect(await screen.findByLabelText("API key for openai")).toBeTruthy();
		session.closePanel();
		await rerender({ open: false });
		session.openPanel("login");
		await rerender({ open: true });
		await screen.findByText(
			"Select a provider or runner to manage credentials.",
		);
		expect(screen.queryByLabelText(/API key for/)).toBeNull();
	});

	test("a provider key hint is described beside the key field and a provider without one renders as before", async () => {
		const hint = "Account ID, a colon, then the API token";
		const { session } = await connected({
			"dalgona/auth/providers": providers([
				{
					id: "cloudflare-workers-ai",
					displayName: "Workers AI",
					flows: ["apiKey"],
					signedIn: false,
					keyHint: hint,
				},
				{ id: "openai", flows: ["apiKey"], signedIn: false },
			]),
		});
		session.openPanel("login");
		render(LoginPanel, {
			props: { session, open: true, onClose: vi.fn() },
		});
		await fireEvent.click(
			await screen.findByLabelText(/cloudflare-workers-ai/),
		);
		const hinted = screen.getByLabelText("API key for Workers AI");
		const hintNode = screen.getByText(hint);
		expect(hinted.getAttribute("aria-describedby")?.split(" ")).toContain(
			hintNode.id,
		);
		await fireEvent.click(screen.getByLabelText(/^openai/));
		const plain = screen.getByLabelText("API key for openai");
		expect(plain.getAttribute("aria-describedby")).toMatch(/^[^ ]+-error$/);
		expect(screen.queryByText(hint)).toBeNull();
	});

	test("a key hint that is not a string is refused at the boundary", () => {
		expect(() =>
			parseLoginProvidersResponse({
				targets: [
					{
						target: { kind: "provider", id: "openai" },
						displayName: "OpenAI",
						signedIn: false,
						flows: ["apiKey"],
						keyHint: 7,
					},
				],
			}),
		).toThrow(InvalidPayload);
	});
});

function cancelCalls(rpc: FakeRpc): readonly Call[] {
	return rpc.calls.filter((call) => call.method === "dalgona/auth/cancel");
}

function modelCalls(rpc: FakeRpc): readonly Call[] {
	return rpc.calls.filter((call) => call.method === "model/list");
}
