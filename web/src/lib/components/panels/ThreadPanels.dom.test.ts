import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import ResumePanel from "#lib/components/panels/ResumePanel.svelte";
import ThreadPanels from "#lib/components/panels/ThreadPanels.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	JsonValue,
	RpcHandlers,
	ThreadListResult,
	TreeTurn,
} from "#lib/types.ts";

afterEach(() => {
	cleanup();
	vi.useRealTimers();
	document.body.replaceChildren();
});

function spoken(
	role: "alert" | "status",
	root: HTMLElement = document.body,
): HTMLElement | null {
	const shown = within(root)
		.queryAllByRole(role)
		.filter((node) => node.textContent !== "");
	expect(shown.length).toBeLessThanOrEqual(1);
	return shown[0] ?? null;
}

type Answer = (params: JsonValue) => JsonValue;
type Call = { readonly method: string; readonly params: JsonValue };

function recordingPort(
	answers: Record<string, Answer>,
	held: Record<string, Promise<void>> = {},
): {
	port: RpcPort;
	calls: Call[];
} {
	const calls: Call[] = [];
	const port: RpcPort = {
		call: <T>(
			method: string,
			params: JsonValue,
			parse: (value: unknown) => T,
		): Promise<T> => {
			calls.push({ method, params });
			const answer = answers[method];
			if (answer === undefined) {
				return Promise.reject(new Error(`no answer for ${method}`));
			}
			const hold = held[method];
			if (hold !== undefined) {
				return hold.then(() => parse(answer(params)));
			}
			return Promise.resolve(parse(answer(params)));
		},
		notify: (): void => undefined,
		respond: (): void => undefined,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
	return { port, calls };
}

function activeSession(
	answers: Record<string, Answer>,
	held: Record<string, Promise<void>> = {},
): {
	session: Session;
	calls: Call[];
} {
	const { port, calls } = recordingPort(answers, held);
	const session = new Session((_url: string, _handlers: RpcHandlers) => port);
	session.start({
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	session.activeThreadId = "thread-1";
	return { session, calls };
}

const tree: Answer = () => ({
	turns: [
		{
			turnId: "turn-1",
			parentTurnId: null,
			preview: "first prompt",
			active: true,
		},
		{
			turnId: "turn-2",
			parentTurnId: "turn-1",
			preview: "second prompt",
			active: true,
		},
	],
});

describe("thread command panels", () => {
	test.each(["sidebar", "sidebar with no thread open", "resume panel"])(
		"opens a thread beyond the first 100 from the %s",
		async (view) => {
			const row = (id: number) => ({
				id: String(id),
				title: `Thread ${id}`,
				preview: "",
				status: "idle" as const,
				updatedAt: 1,
				model: null,
				cwd: "/work",
			});
			const firstPage = Array.from({ length: 100 }, (_, index) =>
				row(index + 1),
			);
			const older = { ...row(101), title: "Older thread" };
			const session = new Session(vi.fn());
			session.connection = "connected";
			if (view !== "sidebar with no thread open") session.activeThreadId = "1";
			session.threads = firstPage;
			session.nextThreadCursor = "older";
			const pending = Promise.withResolvers<ThreadListResult>();
			const page = vi
				.spyOn(session, "listThreads")
				.mockImplementation(async (cursor) =>
					cursor === "older"
						? pending.promise
						: { threads: firstPage, nextCursor: "older" },
				);
			const select = vi
				.spyOn(session, "selectThread")
				.mockResolvedValue(undefined);
			render(App, { props: { session } });
			if (view === "resume panel") session.openPanel("resume");
			const list = within(
				await (view === "resume panel"
					? screen.findByRole("dialog", { name: "Open an earlier thread" })
					: screen.findByRole("navigation", { name: "Conversation threads" })),
			);
			expect(list.queryByText("Older thread")).toBeNull();
			const more = await list.findByText("Load more threads");
			expect(list.getAllByRole("button")).toContain(more);
			const user = userEvent.setup();
			more.focus();
			await user.keyboard("{Enter}");
			expect(document.activeElement).toBe(more);
			expect(more.getAttribute("aria-disabled")).toBe("true");
			expect(more.hasAttribute("disabled")).toBe(false);
			await user.keyboard(" ");
			expect(
				page.mock.calls.filter(([cursor]) => cursor === "older"),
			).toHaveLength(1);
			pending.resolve({ threads: [row(100), older], nextCursor: null });
			const choice = await list.findByText("Older thread");
			const fallback =
				view === "resume panel"
					? list.getByRole("searchbox")
					: document.getElementById(
							view === "sidebar" ? "prompt" : "transcript",
						);
			expect(fallback).toBeTruthy();
			expect(document.activeElement).toBe(fallback);
			expect(list.getAllByRole("listitem")).toHaveLength(101);
			expect(more.isConnected).toBe(false);
			expect(list.queryByText("Load more threads")).toBeNull();
			expect(select).not.toHaveBeenCalled();
			await fireEvent.click(choice);
			expect(select).toHaveBeenCalledWith("101");
			expect(session.panel).toBeNull();
		},
		15_000,
	);

	test.each([
		{ panel: "clear", action: "Clear context", method: "thread/clear" },
		{ panel: "compact", action: "Compact", method: "thread/compact/start" },
		{ panel: "review", action: "Start review", method: "review/start" },
		{ panel: "rewind", action: "Rewind", method: "thread/revert" },
		{
			panel: "tree",
			action: "Switch branch",
			method: "dalgona/thread/leaf/set",
		},
		{ panel: "fork", action: "Fork here", method: "thread/fork" },
		{
			panel: "advisor",
			action: "Turn advisor on",
			method: "dalgona/advisor/set",
		},
		{
			panel: "advisor",
			action: "Reset advisor",
			method: "dalgona/advisor/reset",
		},
	] as const)(
		"$action stays focusable, reports aria-disabled and sends one request while it runs",
		async ({ panel, action, method }) => {
			const answer = Promise.withResolvers<void>();
			const { session, calls } = activeSession(
				{ "dalgona/thread/tree": tree, [method]: () => ({}) },
				{ [method]: answer.promise },
			);
			render(ThreadPanels, { props: { session } });
			session.openPanel(panel, panel === "rewind" ? "turn-2" : undefined);
			const user = userEvent.setup();
			if (panel === "fork") {
				await user.click(await screen.findByLabelText(/first prompt/));
			}
			const button = (await screen.findByRole("button", {
				name: action,
			})) as HTMLButtonElement;
			await vi.waitFor(() => expect(button.disabled).toBe(false));
			const sent = () => calls.filter((call) => call.method === method);
			button.focus();
			await user.keyboard("{Enter}");
			expect(sent()).toHaveLength(1);
			expect(document.activeElement).toBe(button);
			expect(button.getAttribute("aria-disabled")).toBe("true");
			expect(button.hasAttribute("disabled")).toBe(false);
			await user.keyboard("{Enter}");
			await user.click(button);
			expect(sent()).toHaveLength(1);
			answer.reject(new Error("refused"));
			await vi.waitFor(() =>
				expect(button.hasAttribute("aria-disabled")).toBe(false),
			);
			expect(session.panel).toBe(panel);
		},
	);

	test("mail shows the status and toggles run-on-mail with the returned status", async () => {
		const held = "Mail held: turn interrupted; send a message to continue";
		const { session, calls } = activeSession({
			"dalgona/mail/status": () => ({
				runOnMail: false,
				pending: 2,
				autoTurns: 0,
				heldReason: "",
			}),
			"dalgona/mail/set": () => ({
				runOnMail: true,
				pending: 2,
				autoTurns: 0,
				heldReason: held,
			}),
		});
		render(ThreadPanels, { props: { session } });
		session.openPanel("mail");
		expect(await screen.findByText("Run-on-mail is off")).toBeTruthy();
		expect(
			screen.getByText("2 messages pending · 0 automatic turns"),
		).toBeTruthy();
		const user = userEvent.setup();
		await user.click(
			screen.getByRole("button", { name: "Turn run-on-mail on" }),
		);
		expect(await screen.findByText("Run-on-mail is on")).toBeTruthy();
		expect(screen.getByText(held)).toBeTruthy();
		expect(
			screen.getByRole("button", { name: "Turn run-on-mail off" }),
		).toBeTruthy();
		const sets = calls.filter((call) => call.method === "dalgona/mail/set");
		expect(sets).toEqual([
			{
				method: "dalgona/mail/set",
				params: { threadId: "thread-1", runOnMail: true },
			},
		]);
	});

	test("mail reports a failed status read and keeps the toggle unavailable", async () => {
		const { session, calls } = activeSession({});
		render(ThreadPanels, { props: { session } });
		session.openPanel("mail");
		const alert = await screen.findByRole("alert");
		await vi.waitFor(() =>
			expect(alert.textContent).toBe("no answer for dalgona/mail/status"),
		);
		const button = screen.getByRole("button", { name: "Turn run-on-mail on" });
		expect(button.getAttribute("aria-disabled")).toBe("true");
		await userEvent.setup().click(button);
		expect(calls.some((call) => call.method === "dalgona/mail/set")).toBe(
			false,
		);
	});

	test("/clear waits for confirmation and resets only the open thread's context", async () => {
		const { session, calls } = activeSession({ "thread/clear": () => ({}) });
		session.transcript = {
			...session.transcript,
			items: [
				{
					id: "u1",
					kind: "userMessage",
					text: "keep this visible",
					turnId: "turn-1",
					keywords: [],
				},
			],
		};
		render(App, { props: { session } });
		session.openPanel("clear");
		const dialog = within(await screen.findByRole("dialog"));
		await fireEvent.click(dialog.getByRole("button", { name: "Close" }));
		expect(session.panel).toBeNull();
		expect(calls.some(({ method }) => method === "thread/clear")).toBe(false);

		session.connection = "connected";
		await tick();
		const field = screen.getByRole("textbox", { name: "Message" });
		await fireEvent.input(field, { target: { value: "/clear" } });
		await fireEvent.keyDown(field, { key: "Enter" });
		await fireEvent.click(
			await screen.findByRole("button", { name: "Clear context" }),
		);
		await vi.waitFor(() => expect(session.panel).toBeNull());
		const actions = calls.filter(
			({ method }) =>
				method.startsWith("thread/") || method.startsWith("turn/"),
		);
		expect(actions).toEqual([
			{ method: "thread/clear", params: { threadId: "thread-1" } },
		]);
		expect(session.activeThreadId).toBe("thread-1");
		expect(screen.getByText("keep this visible")).toBeTruthy();
		session.stop();
	});

	test("rewind asks before calling thread/revert", async () => {
		const { session, calls } = activeSession({
			"dalgona/thread/tree": tree,
			"thread/revert": () => ({ thread: {} }),
			"thread/resume": () => ({}),
		});
		render(ThreadPanels, { props: { session } });
		session.openPanel("rewind", "turn-2");
		await tick();
		await tick();

		expect(
			screen.getByText(
				"Rewind to before this turn? Later turns leave the active path. Files changed by later turns are not reverted.",
			),
		).toBeTruthy();
		expect(calls.map((call) => call.method)).not.toContain("thread/revert");

		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "Rewind" }));
		await tick();
		expect(calls).toContainEqual({
			method: "thread/revert",
			params: { threadId: "thread-1", beforeTurnId: "turn-2" },
		});
	});

	test("Rewind to here on a user message opens the rewind panel on its turn", async () => {
		const { session } = activeSession({ "dalgona/thread/tree": tree });
		render(App, { props: { session } });
		session.transcript = {
			...session.transcript,
			turnStatus: "completed",
			turnId: "turn-2",
			items: [
				{
					id: "u1",
					kind: "userMessage",
					text: "first prompt",
					turnId: "turn-1",
					keywords: [],
				},
				{
					id: "u2",
					kind: "userMessage",
					text: "second prompt",
					turnId: "turn-2",
					keywords: [],
				},
			],
		};
		await tick();
		const rewinds = screen.getAllByRole("button", { name: "Rewind to here" });
		expect(rewinds).toHaveLength(2);
		await userEvent.setup().click(rewinds[1] as HTMLElement);
		expect(session.panel).toBe("rewind");
		expect(session.panelTurnId).toBe("turn-2");
	});

	test.each([
		{ panel: "new", command: "new" },
		{ panel: "clear", command: "clear" },
		{ panel: "compact", command: "compact" },
		{ panel: "fork", command: "fork" },
		{ panel: "tree", command: "tree" },
		{ panel: "rewind", command: "revert" },
	] as const)(
		"/$command is blocked mid-turn with an Interrupt action",
		async ({ panel, command }) => {
			const { session, calls } = activeSession({
				"turn/interrupt": () => ({}),
			});
			render(App, { props: { session } });
			session.transcript = {
				...session.transcript,
				turnStatus: "inProgress",
				turnId: "turn-1",
			};
			session.openPanel(panel, panel === "rewind" ? "turn-1" : null);
			await tick();

			expect(session.panel).toBeNull();
			const notice = screen.getByText(
				`/${command} is unavailable while a turn is working; wait for it to finish or interrupt it first`,
			);

			const user = userEvent.setup();
			await user.click(
				within(notice.parentElement as HTMLElement).getByRole("button", {
					name: "Interrupt",
				}),
			);
			await tick();
			expect(calls).toContainEqual({
				method: "turn/interrupt",
				params: { threadId: "thread-1", turnId: "turn-1" },
			});
		},
	);

	test("a review target paste with a line break inserts nothing", async () => {
		const { session } = activeSession({});
		render(ThreadPanels, { props: { session } });
		session.openPanel("review");
		await tick();

		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		const field = screen.getByRole("textbox", {
			name: "Commit id",
		}) as HTMLInputElement;
		await fireEvent.input(field, { target: { value: "abc" } });
		const clipboardData = {
			getData: (type: string) => (type === "text/plain" ? "def\r\n" : ""),
		};
		expect(await fireEvent.drop(field, { dataTransfer: clipboardData })).toBe(
			false,
		);
		expect(field.value).toBe("abc");
		expect(spoken("alert")?.textContent).toBe(
			"This field takes one line. Nothing was pasted.",
		);
		await fireEvent.input(field, { target: { value: "abc" } });
		expect(spoken("alert")).toBeNull();
		expect(await fireEvent.paste(field, { clipboardData })).toBe(false);
		expect(field.value).toBe("abc");
		expect(spoken("alert")?.textContent).toBe(
			"This field takes one line. Nothing was pasted.",
		);
	});

	test("Delete in each review target field selects the whole conjoining Hangul cluster", async () => {
		const { session } = activeSession({});
		render(ThreadPanels, { props: { session } });
		session.openPanel("review");
		await tick();

		const targets = [
			["Base branch", "Base branch name"],
			["Commit", "Commit id"],
			["Custom", "Review instructions"],
		] as const;
		for (const [radio, name] of targets) {
			await fireEvent.click(screen.getByRole("radio", { name: radio }));
			const field = screen.getByRole("textbox", { name }) as
				| HTMLInputElement
				| HTMLTextAreaElement;
			await fireEvent.input(field, {
				target: { value: "a\u1100\u1161\u11a8" },
			});
			field.setSelectionRange(1, 1);
			await fireEvent.keyDown(field, { key: "Delete" });
			expect([field.selectionStart, field.selectionEnd], name).toEqual([1, 4]);
		}
	});

	test("a review target with a lone surrogate or NUL starts no review and names the fault on its field", async () => {
		const { session, calls } = activeSession({
			"review/start": () => ({ reviewThreadId: "thread-1", turn: {} }),
		});
		render(ThreadPanels, { props: { session } });
		session.openPanel("review");
		await tick();

		const cases = [
			[
				"Base branch",
				"Base branch name",
				"bad\ud800",
				"This text has an incomplete character. Retype the last character.",
			],
			[
				"Commit",
				"Commit id",
				"\udc00abc",
				"This text has an incomplete character. Retype the last character.",
			],
			[
				"Custom",
				"Review instructions",
				"check\u0000this",
				"This text has a NUL character. Remove it to continue.",
			],
		] as const;
		for (const [radio, name, value, message] of cases) {
			await fireEvent.click(screen.getByRole("radio", { name: radio }));
			const field = screen.getByRole("textbox", { name });
			expect(field.getAttribute("aria-invalid"), name).toBeNull();
			await fireEvent.input(field, { target: { value } });
			await fireEvent.click(
				screen.getByRole("button", { name: "Start review" }),
			);
			await tick();
			const alert = spoken("alert");
			expect(alert?.textContent, name).toBe(message);
			expect(alert?.id, name).not.toBe("");
			expect(field.getAttribute("aria-describedby"), name).toBe(alert?.id);
			expect(field.getAttribute("aria-invalid"), name).toBe("true");
			expect((field as HTMLInputElement).value, name).toBe(value);
		}
		expect(calls.map((call) => call.method)).not.toContain("review/start");
	});

	test("review/start sends typed instructions exactly and refuses blank ones", async () => {
		const { session, calls } = activeSession({
			"review/start": () => ({ reviewThreadId: "thread-1", turn: {} }),
		});
		render(ThreadPanels, { props: { session } });
		session.openPanel("review");
		await tick();

		await fireEvent.click(screen.getByRole("radio", { name: "Custom" }));
		const field = screen.getByRole("textbox", { name: "Review instructions" });
		await fireEvent.input(field, { target: { value: " \u3000\n" } });
		await fireEvent.click(screen.getByRole("button", { name: "Start review" }));
		await tick();
		expect(spoken("alert")?.textContent).toBe("Enter review instructions.");
		expect(calls.map((call) => call.method)).not.toContain("review/start");

		await fireEvent.input(field, { target: { value: "  check the parser\n" } });
		await fireEvent.click(screen.getByRole("button", { name: "Start review" }));
		await tick();
		expect(calls).toContainEqual({
			method: "review/start",
			params: {
				threadId: "thread-1",
				target: { type: "custom", instructions: "  check the parser\n" },
			},
		});
	});

	test.each([
		{
			radio: "Base branch",
			field: "Base branch name",
			message: "Enter a base branch.",
		},
		{ radio: "Commit", field: "Commit id", message: "Enter a commit id." },
	])(
		"review/start refuses a blank $field",
		async ({ radio, field, message }) => {
			const { session, calls } = activeSession({
				"review/start": () => ({ reviewThreadId: "thread-1", turn: {} }),
			});
			render(ThreadPanels, { props: { session } });
			session.openPanel("review");
			await tick();
			await fireEvent.click(screen.getByRole("radio", { name: radio }));
			const start = screen.getByRole("button", { name: "Start review" });
			await fireEvent.click(start);
			await tick();
			expect(spoken("alert")?.textContent).toBe(message);
			await fireEvent.input(screen.getByRole("textbox", { name: field }), {
				target: { value: "\t \u{3000}" },
			});
			await fireEvent.click(start);
			await tick();
			expect(spoken("alert")?.textContent).toBe(message);
			expect(calls.map((call) => call.method)).not.toContain("review/start");
			expect(session.panel).toBe("review");
		},
	);

	test("review/start keeps a typed branch and commit id exactly", async () => {
		const answers: Record<string, Answer> = {
			"review/start": () => ({ reviewThreadId: "thread-1", turn: {} }),
		};
		const { session, calls } = activeSession(answers);
		render(ThreadPanels, { props: { session } });
		session.openPanel("review");
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Base branch" }));
		await fireEvent.input(
			screen.getByRole("textbox", { name: "Base branch name" }),
			{ target: { value: " main\u00a0" } },
		);
		await fireEvent.click(screen.getByRole("button", { name: "Start review" }));
		await tick();
		session.openPanel("review");
		await tick();
		await fireEvent.click(screen.getByRole("radio", { name: "Commit" }));
		await fireEvent.input(screen.getByRole("textbox", { name: "Commit id" }), {
			target: { value: "abc123 " },
		});
		await fireEvent.click(screen.getByRole("button", { name: "Start review" }));
		await tick();
		expect(calls.filter((call) => call.method === "review/start")).toEqual([
			{
				method: "review/start",
				params: {
					threadId: "thread-1",
					target: { type: "baseBranch", branch: " main\u00a0" },
				},
			},
			{
				method: "review/start",
				params: {
					threadId: "thread-1",
					target: { type: "commit", sha: "abc123 " },
				},
			},
		]);
	});

	describe.each([
		{ kind: "fork", action: "Fork here" },
		{ kind: "rewind", action: "Rewind" },
		{ kind: "tree", action: "Switch branch" },
	] as const)("$kind turn choices", ({ kind, action }) => {
		const oldTurn: TreeTurn = {
			turnId: "old",
			preview: "old prompt",
			parentTurnId: null,
			active: true,
		};
		const nextTurn = { ...oldTurn, turnId: "next", preview: "new prompt" };

		test("a late list cannot replace a reopened panel on the same thread", async () => {
			const { session } = activeSession({});
			const old = Promise.withResolvers<readonly TreeTurn[]>();
			vi.spyOn(session, "threadTurns")
				.mockReturnValueOnce(old.promise)
				.mockResolvedValueOnce([nextTurn]);
			render(ThreadPanels, { props: { session } });
			session.openPanel(kind, "old");
			await tick();
			session.closePanel();
			await tick();
			session.openPanel(kind, "next");
			await screen.findByLabelText(/new prompt/);

			old.resolve([oldTurn]);
			await old.promise;
			await tick();
			expect(screen.queryByLabelText(/old prompt/)).toBeNull();
			expect(screen.getByRole("radio", { checked: true })).toBe(
				screen.getByLabelText(/new prompt/),
			);
		});

		test("switching thread clears choices immediately and ignores late errors", async () => {
			const { session } = activeSession({});
			const pending = Promise.withResolvers<readonly TreeTurn[]>();
			vi.spyOn(session, "threadTurns")
				.mockResolvedValueOnce([oldTurn])
				.mockReturnValueOnce(pending.promise)
				.mockResolvedValueOnce([nextTurn]);
			render(ThreadPanels, { props: { session } });
			session.openPanel(kind, "old");
			await screen.findByLabelText(/old prompt/);
			const submit = screen.getByRole("button", { name: action });
			expect(submit.hasAttribute("disabled")).toBe(false);

			session.activeThreadId = "thread-2";
			await tick();
			expect(screen.queryByLabelText(/old prompt/)).toBeNull();
			expect(submit.hasAttribute("disabled")).toBe(true);
			session.activeThreadId = "thread-3";
			await screen.findByLabelText(/new prompt/);
			pending.reject(new Error("old thread failed"));
			await expect(pending.promise).rejects.toThrow("old thread failed");
			await tick();
			expect(screen.queryByText("old thread failed")).toBeNull();
			expect(screen.getByLabelText(/new prompt/)).toBeTruthy();
		});
	});

	test("fork clears a stale turn selection when the panel reopens", async () => {
		const answers: Record<string, Answer> = { "dalgona/thread/tree": tree };
		const { session } = activeSession(answers);
		render(ThreadPanels, { props: { session } });
		session.openPanel("fork");
		const user = userEvent.setup();
		await user.click(await screen.findByLabelText(/first prompt/));
		expect(
			(screen.getByRole("button", { name: "Fork here" }) as HTMLButtonElement)
				.disabled,
		).toBe(false);

		session.closePanel();
		await tick();
		answers["dalgona/thread/tree"] = () => ({
			turns: [
				{
					turnId: "turn-3",
					parentTurnId: null,
					preview: "third prompt",
					active: true,
				},
			],
		});
		session.openPanel("fork");
		await screen.findByLabelText(/third prompt/);
		expect(
			(screen.getByRole("button", { name: "Fork here" }) as HTMLButtonElement)
				.disabled,
		).toBe(true);
	});
});

test("searches conversation text after a pause and ignores cancelled results", async () => {
	vi.useFakeTimers();
	let finishOld: (
		value: readonly {
			threadId: string;
			name: string;
			preview: string;
			snippet: string;
			matches: number;
		}[],
	) => void = () => {};
	const search = vi
		.fn()
		.mockImplementationOnce(
			() =>
				new Promise((resolve) => {
					finishOld = resolve;
				}),
		)
		.mockResolvedValue([
			{
				threadId: "found",
				name: "Deployment",
				preview: "",
				snippet: "needle in conversation",
				matches: 1,
			},
		]);
	const select = vi.fn().mockResolvedValue(undefined);
	const close = vi.fn();
	const session = {
		listThreads: vi.fn().mockResolvedValue({ threads: [], nextCursor: null }),
		searchThreads: search,
		selectThread: select,
		closePanel: close,
		openedPanel: 1,
		closePanelIf: (opened: number) => {
			if (opened === 1) close();
		},
	} as unknown as Session;
	render(ResumePanel, { session, open: true });
	const input = screen.getByRole("searchbox", { name: "Filter threads" });
	await fireEvent.input(input, { target: { value: "ab" } });
	await vi.advanceTimersByTimeAsync(300);
	expect(search).not.toHaveBeenCalled();
	await fireEvent.input(input, { target: { value: "old" } });
	await vi.advanceTimersByTimeAsync(299);
	expect(search).not.toHaveBeenCalled();
	await vi.advanceTimersByTimeAsync(1);
	expect(search).toHaveBeenCalledTimes(1);
	const oldSignal = search.mock.calls[0]?.[1] as AbortSignal;
	await fireEvent.input(input, { target: { value: "need" } });
	await fireEvent.input(input, { target: { value: "needle" } });
	expect(oldSignal.aborted).toBe(true);
	await vi.advanceTimersByTimeAsync(300);
	expect(search).toHaveBeenCalledTimes(2);
	await tick();
	finishOld([
		{
			threadId: "stale",
			name: "Stale result",
			preview: "",
			snippet: "old text",
			matches: 1,
		},
	]);
	await tick();
	expect(screen.queryByText("Stale result")).toBeNull();
	await fireEvent.click(
		screen.getByRole("button", { name: /Deployment.*needle in conversation/ }),
	);
	expect(select).toHaveBeenCalledWith("found");
	expect(close).toHaveBeenCalledOnce();
});

test("the resume filter lists prefix hits, then substring hits, then in-order letters, and drops a typo", async () => {
	const row = (id: string, title: string) => ({
		id,
		title,
		preview: "",
		status: "idle" as const,
		updatedAt: 1,
		model: null,
		cwd: "/work",
	});
	const session = {
		listThreads: vi.fn().mockResolvedValue({
			threads: [
				row("a", "my r_e_v log"),
				row("b", "a preview"),
				row("c", "review it"),
			],
			nextCursor: null,
		}),
		searchThreads: vi.fn().mockResolvedValue([]),
		selectThread: vi.fn(),
		closePanel: vi.fn(),
		openedPanel: 1,
		closePanelIf: vi.fn(),
	} as unknown as Session;
	render(ResumePanel, { session, open: true });
	await screen.findByText("review it");
	const titles = () =>
		[...document.querySelectorAll(".threads .title")].map(
			(node) => node.textContent,
		);
	const input = screen.getByRole("searchbox", { name: "Filter threads" });
	await fireEvent.input(input, { target: { value: "rev" } });
	expect(titles()).toEqual(["review it", "a preview", "my r_e_v log"]);
	await fireEvent.input(input, { target: { value: "reiv" } });
	expect(titles()).toEqual([]);
});

test("a filter paste with a line break inserts nothing", async () => {
	const session = {
		listThreads: vi.fn().mockResolvedValue({ threads: [], nextCursor: null }),
		searchThreads: vi.fn().mockResolvedValue([]),
		closePanel: vi.fn(),
		openedPanel: 1,
		closePanelIf: vi.fn(),
	} as unknown as Session;
	render(ResumePanel, { session, open: true });
	const input = screen.getByRole("searchbox", {
		name: "Filter threads",
	}) as HTMLInputElement;
	await fireEvent.input(input, { target: { value: "abc" } });
	const clipboardData = {
		getData: (type: string) => (type === "text/plain" ? "x\u0085y" : ""),
	};
	expect(await fireEvent.drop(input, { dataTransfer: clipboardData })).toBe(
		false,
	);
	expect(input.value).toBe("abc");
	expect(spoken("alert")?.textContent).toBe(
		"This field takes one line. Nothing was pasted.",
	);
	await fireEvent.input(input, { target: { value: "abc" } });
	expect(spoken("alert")).toBeNull();
	expect(await fireEvent.paste(input, { clipboardData })).toBe(false);
	expect(input.value).toBe("abc");
	expect(spoken("alert")?.textContent).toBe(
		"This field takes one line. Nothing was pasted.",
	);
	expect(input.getAttribute("aria-describedby")).toBe(spoken("alert")?.id);
	expect(input.getAttribute("aria-invalid")).toBe("true");
	await fireEvent.input(input, { target: { value: "abcd" } });
	expect(spoken("alert")).toBeNull();
});

test("Backspace in the thread filter selects the whole conjoining Hangul cluster", async () => {
	const session = {
		listThreads: vi.fn().mockResolvedValue({ threads: [], nextCursor: null }),
		searchThreads: vi.fn().mockResolvedValue([]),
		closePanel: vi.fn(),
		openedPanel: 1,
		closePanelIf: vi.fn(),
	} as unknown as Session;
	render(ResumePanel, { session, open: true });
	const input = screen.getByRole("searchbox", {
		name: "Filter threads",
	}) as HTMLInputElement;
	await fireEvent.input(input, { target: { value: "a\u1100\u1161\u11a8" } });
	input.setSelectionRange(4, 4);
	await fireEvent.keyDown(input, { key: "Backspace" });
	expect([input.selectionStart, input.selectionEnd]).toEqual([1, 4]);
});

test("a filter with a lone surrogate or NUL starts no conversation search and names the fault on the field", async () => {
	vi.useFakeTimers();
	const search = vi.fn().mockResolvedValue([]);
	render(ResumePanel, { session: searchSession(search), open: true });
	const input = screen.getByRole("searchbox", { name: "Filter threads" });
	expect(input.getAttribute("aria-invalid")).toBeNull();
	const cases = [
		[
			"abc\ud800",
			"This text has an incomplete character. Retype the last character.",
		],
		[
			"\udc00abc def",
			"This text has an incomplete character. Retype the last character.",
		],
		["abc\u0000 def", "This text has a NUL character. Remove it to continue."],
	] as const;
	for (const [value, message] of cases) {
		await fireEvent.input(input, { target: { value } });
		await vi.advanceTimersByTimeAsync(300);
		expect(search, JSON.stringify(value)).not.toHaveBeenCalled();
		expect(
			screen.queryByRole("region", { name: "Matches in conversations" }),
		).toBeNull();
		const alert = spoken("alert");
		expect(alert?.textContent).toBe(message);
		expect(alert?.id).not.toBe("");
		expect(input.getAttribute("aria-describedby")).toBe(alert?.id);
		expect(input.getAttribute("aria-invalid")).toBe("true");
	}
	await fireEvent.input(input, { target: { value: "abcd" } });
	await vi.advanceTimersByTimeAsync(300);
	expect(search).toHaveBeenCalledExactlyOnceWith("abcd", expect.anything());
	expect(spoken("alert")).toBeNull();
	expect(input.getAttribute("aria-invalid")).toBeNull();
});

test("conversation search offers retry and distinguishes no matches", async () => {
	vi.useFakeTimers();
	const search = vi
		.fn()
		.mockRejectedValueOnce(new Error("offline"))
		.mockResolvedValue([]);
	const session = {
		listThreads: vi.fn().mockResolvedValue({ threads: [], nextCursor: null }),
		searchThreads: search,
		closePanel: vi.fn(),
		openedPanel: 1,
		closePanelIf: vi.fn(),
	} as unknown as Session;
	render(ResumePanel, { session, open: true });
	await fireEvent.input(screen.getByRole("searchbox"), {
		target: { value: "needle" },
	});
	await vi.advanceTimersByTimeAsync(300);
	await tick();
	expect(spoken("alert")?.textContent).toBe("Search failed: offline.");
	await fireEvent.click(screen.getByRole("button", { name: "Try again" }));
	await vi.advanceTimersByTimeAsync(300);
	await tick();
	expect(
		screen.getByText("No conversations match “needle”. Try another search."),
	).toBeTruthy();
});

function searchSession(search: ReturnType<typeof vi.fn>): Session {
	return {
		listThreads: vi.fn().mockResolvedValue({ threads: [], nextCursor: null }),
		searchThreads: search,
		closePanel: vi.fn(),
		openedPanel: 1,
		closePanelIf: vi.fn(),
	} as unknown as Session;
}

test("conversation search needs three scalars in every term and sends the filter unchanged", async () => {
	vi.useFakeTimers();
	const search = vi.fn().mockResolvedValue([]);
	render(ResumePanel, { session: searchSession(search), open: true });
	const input = screen.getByRole("searchbox", { name: "Filter threads" });
	for (const local of [
		"ab ",
		"abc de",
		" \u3000 ",
		"ab\u00a0cde",
		"\u{1F600}\u{1F600}",
	]) {
		await fireEvent.input(input, { target: { value: local } });
		await vi.advanceTimersByTimeAsync(300);
		expect(search, JSON.stringify(local)).not.toHaveBeenCalled();
		expect(
			screen.queryByRole("region", { name: "Matches in conversations" }),
		).toBeNull();
	}
	await fireEvent.input(input, { target: { value: " abc " } });
	await vi.advanceTimersByTimeAsync(300);
	expect(search).toHaveBeenCalledExactlyOnceWith(" abc ", expect.anything());
	await fireEvent.input(input, {
		target: { value: "\u3000\uac00\ub098\ub2e4 e\u0301e\t" },
	});
	await vi.advanceTimersByTimeAsync(300);
	expect(search).toHaveBeenLastCalledWith(
		"\u3000\uac00\ub098\ub2e4 e\u0301e\t",
		expect.anything(),
	);
});

test("resume closes after the thread loads and focus lands in the enabled message field", async () => {
	const prompt = document.createElement("textarea");
	prompt.id = "prompt";
	document.body.append(prompt);
	prompt.focus();
	let finish: () => void = () => {};
	const select = vi.fn().mockImplementation(() => {
		prompt.disabled = true;
		return new Promise<void>((resolve) => {
			finish = () => {
				prompt.disabled = false;
				resolve();
			};
		});
	});
	let view: ReturnType<typeof render> | undefined;
	const close = vi.fn(() => void view?.rerender({ session, open: false }));
	const session = {
		listThreads: vi.fn().mockResolvedValue({
			threads: [
				{
					id: "thread-2",
					title: "hello",
					preview: "",
					status: "idle",
					updatedAt: 1,
					model: null,
					cwd: "/work",
				},
			],
			nextCursor: null,
		}),
		searchThreads: vi.fn().mockResolvedValue([]),
		selectThread: select,
		closePanel: close,
		openedPanel: 1,
		closePanelIf: (opened: number) => {
			if (opened === 1) close();
		},
	} as unknown as Session;
	view = render(ResumePanel, { session, open: true });
	await tick();
	await fireEvent.click(await screen.findByRole("button", { name: "hello" }));
	expect(select).toHaveBeenCalledWith("thread-2");
	expect(close).not.toHaveBeenCalled();
	expect(document.querySelector("dialog[open]")).not.toBeNull();
	finish();
	await vi.waitFor(() => expect(close).toHaveBeenCalledOnce());
	await tick();
	expect(document.querySelector("dialog[open]")).toBeNull();
	expect(prompt.disabled).toBe(false);
	expect(document.activeElement).toBe(prompt);
});

test("resume keeps focus on the chosen thread, shows one status line and takes no second choice while it loads", async () => {
	let finish: () => void = () => {};
	const select = vi.fn().mockImplementation(
		() =>
			new Promise<void>((resolve) => {
				finish = resolve;
			}),
	);
	let view: ReturnType<typeof render> | undefined;
	const close = vi.fn(() => void view?.rerender({ session, open: false }));
	const session = {
		listThreads: vi.fn().mockResolvedValue({
			threads: [
				{
					id: "thread-2",
					title: "hello",
					preview: "",
					status: "idle",
					updatedAt: 1,
					model: null,
					cwd: "/work",
				},
			],
			nextCursor: null,
		}),
		searchThreads: vi.fn().mockResolvedValue([]),
		selectThread: select,
		closePanel: close,
		openedPanel: 1,
		closePanelIf: (opened: number) => {
			if (opened === 1) close();
		},
	} as unknown as Session;
	view = render(ResumePanel, { session, open: true });
	await tick();
	const choice = (await screen.findByRole("button", {
		name: "hello",
	})) as HTMLButtonElement;
	expect(spoken("status")).toBeNull();
	const statuses = screen.getAllByRole("status");
	const user = userEvent.setup();
	choice.focus();
	await user.keyboard("{Enter}");
	expect(spoken("status")?.textContent).toBe("Opening thread…");
	expect(statuses).toContain(spoken("status"));
	expect(document.activeElement).toBe(choice);
	expect(choice.getAttribute("aria-disabled")).toBe("true");
	expect(choice.disabled).toBe(false);
	await user.keyboard("{Enter}");
	await user.click(choice);
	expect(select).toHaveBeenCalledTimes(1);
	finish();
	await vi.waitFor(() => expect(close).toHaveBeenCalledOnce());
	await tick();
	await view.rerender({ session, open: true });
	await tick();
	expect(spoken("status")).toBeNull();
	const again = (await screen.findByRole("button", {
		name: "hello",
	})) as HTMLButtonElement;
	expect(again.disabled).toBe(false);
	expect(again.hasAttribute("aria-disabled")).toBe(false);
});

test("a resume that ends after Escape leaves the next panel and its sign-in open", async () => {
	const { session, calls } = activeSession({
		"dalgona/auth/cancel": () => ({ status: "cancelled" }),
	});
	session.connection = "connected";
	vi.spyOn(session, "listThreads").mockResolvedValue({
		threads: [
			{
				id: "thread-2",
				title: "hello",
				preview: "",
				status: "idle",
				updatedAt: 1,
				model: null,
				cwd: "/work",
			},
		],
		nextCursor: null,
	});
	const pending = Promise.withResolvers<void>();
	const select = vi
		.spyOn(session, "selectThread")
		.mockReturnValue(pending.promise);
	render(ThreadPanels, { props: { session } });
	session.openPanel("resume");
	const dialog = await screen.findByRole("dialog", {
		name: "Open an earlier thread",
	});
	await fireEvent.click(
		await within(dialog).findByRole("button", { name: "hello" }),
	);
	expect(select).toHaveBeenCalledWith("thread-2");
	await fireEvent.keyDown(dialog, { key: "Escape" });
	expect(session.panel).toBeNull();
	session.openPanel("login");
	session.login = {
		provider: "chatgpt",
		method: "browserCallback",
		transactionId: "tx-1",
		authorizationUrl: "https://auth.example/start",
		verificationUrl: null,
		userCode: null,
		prompt: null,
		error: null,
		pending: true,
	};
	pending.resolve();
	await pending.promise;
	await tick();
	await tick();
	expect(session.panel).toBe("login");
	expect(session.login?.transactionId).toBe("tx-1");
	expect(calls.map((call) => call.method)).not.toContain("dalgona/auth/cancel");
});

test("a resume panel reopened during an earlier attempt starts enabled and keeps its own attempt", async () => {
	const { session } = activeSession({});
	session.connection = "connected";
	vi.spyOn(session, "listThreads").mockResolvedValue({
		threads: [
			{
				id: "thread-2",
				title: "hello",
				preview: "",
				status: "idle",
				updatedAt: 1,
				model: null,
				cwd: "/work",
			},
		],
		nextCursor: null,
	});
	const earlier = Promise.withResolvers<void>();
	const later = Promise.withResolvers<void>();
	vi.spyOn(session, "selectThread")
		.mockReturnValueOnce(earlier.promise)
		.mockReturnValueOnce(later.promise);
	render(ThreadPanels, { props: { session } });
	session.openPanel("resume");
	const dialog = await screen.findByRole("dialog", {
		name: "Open an earlier thread",
	});
	await fireEvent.click(
		await within(dialog).findByRole("button", { name: "hello" }),
	);
	expect(spoken("status", dialog)?.textContent).toBe("Opening thread…");
	await fireEvent.keyDown(dialog, { key: "Escape" });
	expect(session.panel).toBeNull();
	session.openPanel("resume");
	await tick();
	const reopened = await screen.findByRole("dialog", {
		name: "Open an earlier thread",
	});
	const choice = (await within(reopened).findByRole("button", {
		name: "hello",
	})) as HTMLButtonElement;
	expect(spoken("status", reopened)).toBeNull();
	expect(choice.getAttribute("aria-disabled")).toBeNull();
	await fireEvent.click(choice);
	expect(spoken("status", reopened)?.textContent).toBe("Opening thread…");
	earlier.resolve();
	await earlier.promise;
	await tick();
	await tick();
	expect(session.panel).toBe("resume");
	expect(spoken("status", reopened)?.textContent).toBe("Opening thread…");
	expect(choice.getAttribute("aria-disabled")).toBe("true");
	expect(choice.disabled).toBe(false);
	later.resolve();
	await later.promise;
	await vi.waitFor(() => expect(session.panel).toBeNull());
});

type PanelAction = {
	readonly kind: "fork" | "tree" | "rewind" | "clear" | "compact" | "review";
	readonly title: string;
	readonly method:
		| "forkThread"
		| "setLeaf"
		| "rewindTo"
		| "clearContext"
		| "compactThread"
		| "startReview";
	readonly turnId: string | null;
	readonly act: (dialog: HTMLElement) => Promise<void>;
};

const panelActions: readonly PanelAction[] = [
	{
		kind: "fork",
		title: "Fork at a turn",
		method: "forkThread",
		turnId: null,
		act: async (dialog) => {
			await fireEvent.click(
				await within(dialog).findByLabelText(/first prompt/),
			);
			await fireEvent.click(
				within(dialog).getByRole("button", { name: "Fork here" }),
			);
		},
	},
	{
		kind: "tree",
		title: "Move to another branch",
		method: "setLeaf",
		turnId: null,
		act: async (dialog) => {
			await within(dialog).findByLabelText(/first prompt/);
			await tick();
			await fireEvent.click(
				within(dialog).getByRole("button", { name: "Switch branch" }),
			);
		},
	},
	{
		kind: "rewind",
		title: "Rewind to a turn",
		method: "rewindTo",
		turnId: "turn-2",
		act: async (dialog) => {
			await within(dialog).findByLabelText(/second prompt/);
			await tick();
			await fireEvent.click(
				within(dialog).getByRole("button", { name: "Rewind" }),
			);
		},
	},
	{
		kind: "clear",
		title: "Clear the model context?",
		method: "clearContext",
		turnId: null,
		act: async (dialog) => {
			await fireEvent.click(
				within(dialog).getByRole("button", { name: "Clear context" }),
			);
		},
	},
	{
		kind: "compact",
		title: "Compact the context",
		method: "compactThread",
		turnId: null,
		act: async (dialog) => {
			await fireEvent.click(
				within(dialog).getByRole("button", { name: "Compact" }),
			);
		},
	},
	{
		kind: "review",
		title: "Review changes",
		method: "startReview",
		turnId: null,
		act: async (dialog) => {
			await fireEvent.click(
				within(dialog).getByRole("button", { name: "Start review" }),
			);
		},
	},
];

describe("an action that ends after its panel closed MUST NOT close the panel that is open then", () => {
	test.each(["handoff", "preset"] as const)(
		"%s cannot dismiss a later opening of the same panel",
		async (kind) => {
			const { session } = activeSession({});
			const pending = Promise.withResolvers<void>();
			vi.spyOn(session, "listPresets").mockResolvedValue({
				active: "fast",
				presets: [
					{
						name: "fast",
						default: "main",
						slow: "large",
						smol: "small",
						active: true,
						builtin: true,
					},
				],
			});
			const save = vi
				.spyOn(session, "setPreset")
				.mockImplementation(async () => {
					await pending.promise;
					return true;
				});
			const handoff = vi
				.spyOn(session, "handoffThread")
				.mockImplementation(async () => {
					await pending.promise;
					session.activeThreadId = "new-thread";
					return { newThreadId: "new-thread", brief: "summary" };
				});
			render(ThreadPanels, { props: { session } });
			session.openPanel(kind);
			if (kind === "preset")
				await screen.findByRole("button", { name: /fast/ });
			const name = kind === "preset" ? "Apply preset" : "Create handoff thread";
			const submit = await screen.findByRole("button", { name });
			await fireEvent.click(submit);
			expect(kind === "preset" ? save : handoff).toHaveBeenCalledOnce();
			await fireEvent.keyDown(submit, { key: "Escape" });
			expect(session.panel).toBeNull();
			session.openPanel(kind);
			await tick();
			const opened = session.openedPanel;

			pending.resolve();
			await pending.promise;
			await tick();
			expect(session.panel).toBe(kind);
			expect(session.openedPanel).toBe(opened);
			await fireEvent.click(await screen.findByRole("button", { name }));
			await tick();
			expect(session.panel).toBeNull();
		},
	);

	test.each(panelActions)(
		"$kind leaves the next panel open",
		async ({ kind, title, method, turnId, act }) => {
			const { session } = activeSession({ "dalgona/thread/tree": tree });
			const pending = Promise.withResolvers<void>();
			const action = vi.spyOn(session, method).mockReturnValue(pending.promise);
			render(ThreadPanels, { props: { session } });
			session.openPanel(kind, turnId);
			const dialog = await screen.findByRole("dialog", { name: title });
			await act(dialog);
			expect(action).toHaveBeenCalled();
			await fireEvent.keyDown(dialog, { key: "Escape" });
			expect(session.panel).toBeNull();
			session.openPanel("new");
			await tick();
			pending.resolve();
			await pending.promise;
			await tick();
			await tick();
			expect(session.panel).toBe("new");
		},
	);

	test.each(panelActions)(
		"$kind closes its own panel when it ends",
		async ({ kind, title, method, turnId, act }) => {
			const { session } = activeSession({ "dalgona/thread/tree": tree });
			const pending = Promise.withResolvers<void>();
			vi.spyOn(session, method).mockReturnValue(pending.promise);
			render(ThreadPanels, { props: { session } });
			session.openPanel(kind, turnId);
			const dialog = await screen.findByRole("dialog", { name: title });
			await act(dialog);
			expect(session.panel).toBe(kind);
			pending.resolve();
			await pending.promise;
			await tick();
			await tick();
			expect(session.panel).toBeNull();
		},
	);

	test.each([
		{
			kind: "model" as const,
			next: "login" as const,
			save: (session: Session) => session.saveModel("gpt-next", null),
		},
		{
			kind: "settings" as const,
			next: "keys" as const,
			save: (session: Session) =>
				session.saveSettings([{ keyPath: "verbosity", value: "high" }]),
		},
	])(
		"saving $kind and then opening $next from it leaves $next open",
		async ({ kind, next, save }) => {
			const written = Promise.withResolvers<JsonValue>();
			const { port } = recordingPort({});
			const call = port.call;
			port.call = <T>(
				method: string,
				params: JsonValue,
				parse: (value: unknown) => T,
			): Promise<T> =>
				method === "config/batchWrite"
					? written.promise.then(parse)
					: call(method, params, parse);
			const session = new Session(() => port);
			session.start({
				hash: "#token=abc",
				host: "localhost:7437",
				pathname: "/",
				protocol: "http:",
				search: "",
			});
			session.openPanel(kind);
			const saving = save(session);
			session.openPanel(next);
			written.resolve({});
			expect(await saving).toBe(true);
			expect(session.panel).toBe(next);
			session.stop();
		},
	);
});
