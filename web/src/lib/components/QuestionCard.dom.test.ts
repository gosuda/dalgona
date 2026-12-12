import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/svelte";
import userEvent from "@testing-library/user-event";
import { tick } from "svelte";
import { afterEach, describe, expect, type Mock, test, vi } from "vitest";
import App from "#lib/components/App.svelte";
import QuestionCard from "#lib/components/QuestionCard.svelte";
import { type RpcPort, Session } from "#lib/session.svelte.ts";
import type {
	AppNotification,
	JsonValue,
	QuestionRequest,
	QuestionSelection,
	RequestId,
	RpcHandlers,
} from "#lib/types.ts";
import { parseNotification } from "#lib/validation.ts";

afterEach(cleanup);

function shownAlert(): HTMLElement | null {
	const shown = screen
		.queryAllByRole("alert")
		.filter((node) => node.textContent !== "");
	expect(shown.length).toBeLessThanOrEqual(1);
	return shown[0] ?? null;
}

const databaseRequest: QuestionRequest = {
	id: "req-1",
	method: "item/tool/requestUserInput",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "call-q",
	questions: [
		{
			id: "q1",
			header: "Database",
			question: "Which database should the service use?",
			isOther: false,
			multiSelect: false,
			options: [
				{
					label: "SQLite",
					description: "One file, no server to run.",
					preview: null,
				},
				{
					label: "Postgres",
					description: "A server with replication.",
					preview: "services:\n  db:\n    image: postgres:17",
				},
			],
		},
	],
};

const sandboxRequest: QuestionRequest = {
	id: "req-2",
	method: "item/tool/requestUserInput",
	threadId: "thread-1",
	turnId: "turn-1",
	itemId: "sandbox-1",
	questions: [
		{
			id: "sandbox",
			header: "Sandbox",
			question:
				"The harness sandbox is not available: Landlock is not available on this kernel. How should commands in this thread run?",
			isOther: false,
			multiSelect: false,
			options: [
				{
					label: "Accept",
					description:
						"Run without a sandbox. Every command asks for your approval first.",
					preview: null,
				},
				{
					label: "Dangerously accept",
					description: "Run without a sandbox under approval mode auto.",
					preview: null,
				},
			],
		},
	],
};

function props(
	request: QuestionRequest,
	onSubmit: (
		request: QuestionRequest,
		selections: readonly QuestionSelection[],
	) => void,
	onDismiss: (request: QuestionRequest) => void,
) {
	return {
		request,
		position: 1,
		total: 1,
		subagent: null,
		submission: null,
		onSubmit,
		onDismiss,
	};
}

const otherRequest: QuestionRequest = {
	...databaseRequest,
	questions: databaseRequest.questions.map((question) => ({
		...question,
		isOther: true,
	})),
};

function notice(method: string, params: JsonValue): AppNotification {
	const parsed = parseNotification({ method, params });
	if (parsed === null) throw new Error(`${method} did not parse`);
	return parsed;
}

function correction(field: string, reason: string): AppNotification {
	return notice("warning", {
		threadId: "thread-1",
		requestId: "req-1",
		message: `invalid text: ${field}: ${reason}`,
		reason,
		field,
	});
}

function openApp(respond: (id: RequestId, result: JsonValue) => void): {
	handlers: RpcHandlers;
	session: Session;
} {
	let handlers: RpcHandlers | undefined;
	const session = new Session((_url, incoming) => {
		handlers = incoming;
		return { ...port(respond), call: () => new Promise<never>(() => {}) };
	});
	session.start({
		hash: "#token=abc",
		host: "localhost:7437",
		pathname: "/",
		protocol: "http:",
		search: "",
	});
	if (handlers === undefined) throw new Error("the session did not dial");
	session.activeThreadId = "thread-1";
	return { handlers, session };
}

function pasted(text: string) {
	return { getData: (type: string) => (type === "text/plain" ? text : "") };
}

function otherField(): HTMLInputElement {
	return screen.getByRole("textbox", {
		name: "Other answer for Database",
	}) as HTMLInputElement;
}

function port(respond: (id: RequestId, result: JsonValue) => void): RpcPort {
	return {
		call: () => Promise.reject(new Error("no call in this test")),
		notify: (): void => undefined,
		respond,
		open: () => Promise.resolve(),
		close: (): void => undefined,
	};
}

function mockScrolling(details: HTMLElement) {
	const scrollBy = vi.fn();
	const scrollTo = vi.fn();
	const metrics = { scrollBy, scrollTo, scrollHeight: 1000, clientHeight: 200 };
	for (const [name, value] of Object.entries(metrics)) {
		Object.defineProperty(details, name, { value, configurable: true });
	}
	return { scrollBy, scrollTo };
}

function lastTop(scroll: Mock): number {
	const options = scroll.mock.lastCall?.[0] as { top: number } | undefined;
	if (options === undefined) throw new Error("the details did not scroll");
	return options.top;
}

describe("question card", () => {
	test("keeps the actions outside the scrolling details", () => {
		render(QuestionCard, {
			props: props(databaseRequest, vi.fn(), vi.fn()),
		});
		const details = screen.getByRole("region", { name: "Question details" });
		const submit = screen.getByRole("button", { name: "Submit" });
		expect(details.contains(submit)).toBe(false);
	});

	test("scrolls the details from the title and the actions with the keyboard", async () => {
		render(QuestionCard, {
			props: props(databaseRequest, vi.fn(), vi.fn()),
		});
		const { scrollBy, scrollTo } = mockScrolling(
			screen.getByRole("region", { name: "Question details" }),
		);
		const title = screen.getByRole("heading", { name: "Answer this question" });
		const submit = screen.getByRole("button", { name: "Submit" });
		const dismiss = screen.getByRole("button", { name: "Dismiss" });

		expect(await fireEvent.keyDown(title, { key: "ArrowDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(48);
		expect(await fireEvent.keyDown(title, { key: "ArrowUp" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(-48);

		expect(await fireEvent.keyDown(submit, { key: "PageDown" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(152);
		expect(await fireEvent.keyDown(dismiss, { key: "PageUp" })).toBe(false);
		expect(lastTop(scrollBy)).toBe(-152);

		expect(await fireEvent.keyDown(title, { key: "Home" })).toBe(false);
		expect(lastTop(scrollTo)).toBe(0);
		expect(await fireEvent.keyDown(dismiss, { key: "End" })).toBe(false);
		expect(lastTop(scrollTo)).toBe(1000);
	});

	test("names the question as the group description", () => {
		render(QuestionCard, {
			props: props(databaseRequest, vi.fn(), vi.fn()),
		});
		const group = screen.getByRole("group", {
			name: "Database",
			description: "Which database should the service use?",
		});
		const prompt = group.querySelector<HTMLElement>("p.prompt");
		expect(prompt?.id).toBe(group.getAttribute("aria-describedby"));
	});

	test("leaves scrolling keys to a radio and a text field in the details", async () => {
		const [first] = databaseRequest.questions;
		if (first === undefined) throw new Error("no question in the fixture");
		render(QuestionCard, {
			props: props(
				{ ...databaseRequest, questions: [{ ...first, isOther: true }] },
				vi.fn(),
				vi.fn(),
			),
		});
		const { scrollBy, scrollTo } = mockScrolling(
			screen.getByRole("region", { name: "Question details" }),
		);
		const radio = screen.getByRole("radio", { name: /SQLite/ });
		const field = screen.getByRole("textbox", {
			name: "Other answer for Database",
		});
		const title = screen.getByRole("heading", { name: "Answer this question" });

		expect(await fireEvent.keyDown(radio, { key: "ArrowDown" })).toBe(true);
		expect(await fireEvent.keyDown(field, { key: "Home" })).toBe(true);
		expect(await fireEvent.keyDown(field, { key: "PageDown" })).toBe(true);
		expect(
			await fireEvent.keyDown(title, { key: "PageDown", metaKey: true }),
		).toBe(true);
		expect(scrollBy).not.toHaveBeenCalled();
		expect(scrollTo).not.toHaveBeenCalled();
	});

	test("Escape dismisses with the cancel shape", async () => {
		const respond = vi.fn();
		let handlers: RpcHandlers | undefined;
		const session = new Session((_url, incoming) => {
			handlers = incoming;
			return port(respond);
		});
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		if (handlers === undefined) throw new Error("the session did not dial");
		session.activeThreadId = "thread-1";
		handlers.onQuestion(databaseRequest);
		render(App, { props: { session } });
		await tick();
		const details = screen.getByRole("region", { name: "Question details" });
		await fireEvent.keyDown(details, { key: "Escape" });
		expect(respond).toHaveBeenCalledWith("req-1", { answers: {} });
	});

	test("Cancel on the sandbox choice sends {answers: {}}", async () => {
		const respond = vi.fn();
		let handlers: RpcHandlers | undefined;
		const session = new Session((_url, incoming) => {
			handlers = incoming;
			return port(respond);
		});
		session.start({
			hash: "#token=abc",
			host: "localhost:7437",
			pathname: "/",
			protocol: "http:",
			search: "",
		});
		if (handlers === undefined) throw new Error("the session did not dial");
		session.activeThreadId = "thread-1";
		handlers.onQuestion(sandboxRequest);
		render(App, { props: { session } });
		await tick();
		await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
		expect(respond).toHaveBeenCalledWith("req-2", { answers: {} });
	});

	test("answers a question by keyboard alone", async () => {
		const onSubmit = vi.fn();
		const user = userEvent.setup();
		render(QuestionCard, {
			props: props(databaseRequest, onSubmit, vi.fn()),
		});
		await tick();
		await user.tab();
		expect(document.activeElement).toBe(
			screen.getByRole("radio", { name: /SQLite/ }),
		);
		await user.keyboard("{ArrowDown}");
		const submit = screen.getByRole("button", { name: "Submit" });
		for (let step = 0; step < 10 && document.activeElement !== submit; step++) {
			await user.tab();
		}
		await user.keyboard("{Enter}");
		expect(onSubmit).toHaveBeenCalledWith(databaseRequest, [
			{ picked: ["Postgres"], other: "" },
		]);
	});
});

describe("question display", () => {
	test("shows look-alike labels apart and submits the offered label", async () => {
		const onSubmit = vi.fn();
		const request: QuestionRequest = {
			...databaseRequest,
			questions: [
				{
					id: "q1",
					header: "Pick\u202e",
					question: "Which\none?",
					isOther: false,
					multiSelect: false,
					options: [
						{ label: "Yes", description: "a\tb", preview: null },
						{ label: "Yes\u200b", description: "", preview: "\n\tcode\u0000" },
					],
				},
			],
		};
		render(QuestionCard, { props: props(request, onSubmit, vi.fn()) });
		const legend = document.querySelector("legend");
		expect(legend?.textContent).toBe("Pick\u202e");
		expect(legend?.querySelector(".escape")?.getAttribute("data-escape")).toBe(
			"U+202E",
		);
		expect(screen.getByText("Which one?")).toBeTruthy();
		expect(screen.getByText("a b")).toBeTruthy();
		expect(screen.getByText("Yes")).toBeTruthy();
		await fireEvent.click(screen.getByRole("radio", { name: /Yes<U\+200B>/ }));
		const preview = document.querySelector(".preview");
		expect(preview?.textContent).toBe("    code\u0000");
		expect(preview?.querySelector(".escape")?.getAttribute("data-escape")).toBe(
			"U+0000",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(request, [
			{ picked: ["Yes\u200b"], other: "" },
		]);
	});
});

describe("question answer text", () => {
	test("keeps the answer alert mounted and announces the sent status once through onAnnounce", async () => {
		const onAnnounce = vi.fn();
		const { rerender } = render(QuestionCard, {
			props: { ...props(otherRequest, vi.fn(), vi.fn()), onAnnounce },
		});
		const fieldAlert = document.querySelector(".field-error");
		expect(fieldAlert?.getAttribute("role")).toBe("alert");
		expect(fieldAlert?.textContent).toBe("");
		expect(screen.queryByRole("status")).toBeNull();
		await fireEvent.input(otherField(), { target: { value: "a\u0000b" } });
		expect(shownAlert()).toBe(fieldAlert);
		expect(onAnnounce).not.toHaveBeenCalled();
		await rerender({
			submission: {
				selections: [{ picked: [], other: "sent" }],
				correction: null,
			},
		});
		expect(document.querySelector(".sent")?.textContent).toBe(
			"Answer sent. Waiting for the question to close.",
		);
		expect(screen.queryByRole("status")).toBeNull();
		expect(onAnnounce).toHaveBeenCalledExactlyOnceWith(
			"Answer sent. Waiting for the question to close.",
		);
	});

	test("keeps an over-limit answer in the field with an error and does not submit it", async () => {
		const onSubmit = vi.fn();
		render(QuestionCard, { props: props(otherRequest, onSubmit, vi.fn()) });
		expect(otherField().hasAttribute("maxlength")).toBe(false);
		const full = "\u{1F600}".repeat(2000);
		await fireEvent.input(otherField(), { target: { value: `${full}x` } });
		expect(otherField().value).toBe(`${full}x`);
		const alert = shownAlert();
		expect(alert?.textContent).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
		expect(otherField().getAttribute("aria-describedby")).toBe(alert?.id);
		expect(otherField().getAttribute("aria-invalid")).toBe("true");
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).not.toHaveBeenCalled();
		await fireEvent.input(otherField(), { target: { value: full } });
		expect(shownAlert()).toBeNull();
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(otherRequest, [
			{ picked: [], other: full },
		]);
	});

	test("refuses a multiline paste whole and keeps the answer", async () => {
		render(QuestionCard, { props: props(otherRequest, vi.fn(), vi.fn()) });
		await fireEvent.input(otherField(), { target: { value: "keep" } });
		expect(
			await fireEvent.drop(otherField(), { dataTransfer: pasted("a\nb") }),
		).toBe(false);
		expect(otherField().value).toBe("keep");
		expect(shownAlert()?.textContent).toBe(
			"This field takes one line. Nothing was pasted.",
		);
		await fireEvent.input(otherField(), { target: { value: "keep" } });
		expect(shownAlert()).toBeNull();
		expect(
			await fireEvent.paste(otherField(), {
				clipboardData: pasted("a\u2028b"),
			}),
		).toBe(false);
		expect(otherField().value).toBe("keep");
		expect(shownAlert()?.textContent).toBe(
			"This field takes one line. Nothing was pasted.",
		);
		expect(
			await fireEvent.paste(otherField(), {
				clipboardData: pasted("one line"),
			}),
		).toBe(true);
		await fireEvent.input(otherField(), { target: { value: "keep it" } });
		expect(shownAlert()).toBeNull();
	});

	test("Backspace in the Other answer selects the whole conjoining Hangul cluster", async () => {
		render(QuestionCard, { props: props(otherRequest, vi.fn(), vi.fn()) });
		const field = otherField();
		await fireEvent.input(field, { target: { value: "a\u1100\u1161\u11a8" } });
		field.setSelectionRange(4, 4);
		await fireEvent.keyDown(field, { key: "Backspace" });
		expect([field.selectionStart, field.selectionEnd]).toEqual([1, 4]);
	});

	test("refuses a NUL answer and submits whitespace as typed", async () => {
		const onSubmit = vi.fn();
		render(QuestionCard, { props: props(otherRequest, onSubmit, vi.fn()) });
		await fireEvent.input(otherField(), { target: { value: "a\u0000b" } });
		expect(shownAlert()?.textContent).toBe(
			"Remove the NUL character from this answer.",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).not.toHaveBeenCalled();
		await fireEvent.input(otherField(), { target: { value: " \u3000 " } });
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(otherRequest, [
			{ picked: [], other: " \u3000 " },
		]);
	});

	test("sends nothing while a submitted answer waits", async () => {
		const onSubmit = vi.fn();
		const onDismiss = vi.fn();
		render(QuestionCard, {
			props: {
				...props(otherRequest, onSubmit, onDismiss),
				submission: {
					selections: [{ picked: [], other: "sent" }],
					correction: null,
				},
			},
		});
		expect(otherField().value).toBe("sent");
		for (const name of ["Submit", "Skip", "Dismiss"]) {
			const button = screen.getByRole("button", { name });
			expect(button.getAttribute("aria-disabled")).toBe("true");
			await fireEvent.click(button);
		}
		await fireEvent.keyDown(screen.getByRole("heading"), { key: "Escape" });
		expect(onSubmit).not.toHaveBeenCalled();
		expect(onDismiss).not.toHaveBeenCalled();
		expect(document.querySelector(".sent")?.textContent).toBe(
			"Answer sent. Waiting for the question to close.",
		);
	});

	test("restores submitted answers and holds a correction it cannot place until an answer changes", async () => {
		const onSubmit = vi.fn();
		render(QuestionCard, {
			props: {
				...props(databaseRequest, onSubmit, vi.fn()),
				submission: {
					selections: [{ picked: ["Postgres"], other: "" }],
					correction: {
						field: "answers.gone.answers[0]",
						reason: "text_too_large",
						message: "invalid text",
					},
				},
			},
		});
		expect(
			(screen.getByRole("radio", { name: /Postgres/ }) as HTMLInputElement)
				.checked,
		).toBe(true);
		expect(shownAlert()?.textContent).toBe(
			"Shorten this answer to 2000 characters or fewer.",
		);
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).not.toHaveBeenCalled();
		await fireEvent.click(screen.getByRole("radio", { name: /SQLite/ }));
		expect(shownAlert()).toBeNull();
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(databaseRequest, [
			{ picked: ["SQLite"], other: "" },
		]);
	});

	test("keeps the card after Submit until the request resolves and resubmits after a warning", async () => {
		const respond = vi.fn();
		const { handlers, session } = openApp(respond);
		handlers.onQuestion(otherRequest);
		render(App, { props: { session } });
		await tick();
		await fireEvent.input(otherField(), { target: { value: " two words " } });
		const card = within(
			screen.getByRole("region", { name: "Answer this question" }),
		);
		const submit = card.getByRole("button", { name: "Submit" });
		submit.focus();
		await fireEvent.click(submit);
		expect(respond).toHaveBeenCalledWith("req-1", {
			answers: { q1: { answers: [" two words "] } },
		});
		expect(
			card.getByText("Answer sent. Waiting for the question to close."),
		).toBeTruthy();
		expect(submit.getAttribute("aria-disabled")).toBe("true");
		await fireEvent.click(submit);
		await fireEvent.click(card.getByRole("button", { name: "Skip" }));
		await fireEvent.click(card.getByRole("button", { name: "Dismiss" }));
		await fireEvent.keyDown(submit, { key: "Escape" });
		expect(respond).toHaveBeenCalledTimes(1);

		handlers.onNotification(
			correction("answers.q1.answers[0]", "disallowed_control"),
		);
		await tick();
		expect(otherField().value).toBe(" two words ");
		const error = screen.getByText(
			"Remove the NUL character from this answer.",
		);
		expect(otherField().getAttribute("aria-describedby")).toBe(error.id);
		expect(submit.getAttribute("aria-disabled")).toBeNull();
		expect(document.activeElement).toBe(submit);
		await fireEvent.click(submit);
		expect(respond).toHaveBeenCalledTimes(1);

		await fireEvent.input(otherField(), {
			target: { value: " two words, fixed " },
		});
		expect(
			screen.queryByText("Remove the NUL character from this answer."),
		).toBeNull();
		await fireEvent.click(submit);
		expect(respond).toHaveBeenCalledTimes(2);
		expect(respond).toHaveBeenLastCalledWith("req-1", {
			answers: { q1: { answers: [" two words, fixed "] } },
		});

		handlers.onNotification(
			notice("serverRequest/resolved", {
				threadId: "thread-1",
				requestId: "req-1",
				resolution: "answered",
			}),
		);
		await tick();
		expect(
			screen.queryByRole("region", { name: "Question details" }),
		).toBeNull();
		expect(screen.getByText("Question answered")).toBeTruthy();
		handlers.onNotification(
			correction("answers.q1.answers[0]", "disallowed_control"),
		);
		await tick();
		expect(
			screen.queryByRole("region", { name: "Question details" }),
		).toBeNull();
		expect(respond).toHaveBeenCalledTimes(2);
	});

	test("defines narrow-viewport reflow rules for 320px viewports matching ApprovalCard", () => {
		const source = readFileSync(
			resolve(import.meta.dirname, "QuestionCard.svelte"),
			"utf8",
		);
		expect(source).toContain("@media (max-width: 52rem)");
		expect(source).toContain("@media (max-width: 28rem)");
		expect(source).toContain("grid-template-columns: minmax(0, 1fr)");
	});

	test("renders typed sandbox_choice and sandbox_root_grant questions using kind/id without English label matching", async () => {
		const onSubmit = vi.fn();
		const typedChoice: QuestionRequest = {
			id: "req-typed-choice",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-choice-1",
			questions: [
				{
					id: "sandbox",
					kind: "sandbox_choice",
					header: "샌드박스",
					question: "샌드박스 없이 실행할까요?",
					isOther: false,
					multiSelect: false,
					options: [
						{
							id: "dangerously_accept",
							label: "자동 계속",
							description: "자동 승인",
							preview: null,
						},
						{
							id: "accept",
							label: "확인 후 계속",
							description: "매번 확인",
							preview: null,
						},
					],
				},
			],
		};
		const { container, unmount } = render(QuestionCard, {
			props: props(typedChoice, onSubmit, vi.fn()),
		});
		expect(screen.getByText("Sandbox unavailable")).toBeTruthy();
		expect(
			container.querySelector('[data-question-kind="sandbox_choice"]'),
		).toBeTruthy();
		const dangerousOption = container.querySelector(
			'[data-sandbox-option="dangerously_accept"]',
		);
		const acceptOption = container.querySelector(
			'[data-sandbox-option="accept"]',
		);
		expect(dangerousOption?.classList.contains("caution")).toBe(true);
		expect(acceptOption?.textContent).toContain("Recommended");
		expect(dangerousOption?.textContent).not.toContain("Recommended");

		await fireEvent.click(screen.getByRole("radio", { name: /확인 후 계속/ }));
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmit).toHaveBeenCalledWith(typedChoice, [
			{ picked: ["accept"], other: "" },
		]);
		unmount();

		const onSubmitGrant = vi.fn();
		const typedGrant: QuestionRequest = {
			id: "req-typed-grant",
			method: "item/tool/requestUserInput",
			threadId: "thread-1",
			turnId: "turn-1",
			itemId: "sandbox-grant-1",
			questions: [
				{
					id: "root_grant",
					kind: "sandbox_root_grant",
					header: "Root access",
					question: "Allow writing to /tmp/build?",
					isOther: false,
					multiSelect: false,
					options: [
						{
							id: "grant_once",
							label: "Once",
							description: "Allow this command.",
							preview: null,
						},
						{
							id: "grant_thread",
							label: "This thread",
							description: "Allow for this thread.",
							preview: null,
						},
						{
							id: "deny",
							label: "No",
							description: "Keep blocked.",
							preview: null,
						},
					],
				},
			],
		};
		const grantView = render(QuestionCard, {
			props: props(typedGrant, onSubmitGrant, vi.fn()),
		});
		expect(screen.getByText("Sandbox write access")).toBeTruthy();
		expect(
			grantView.container.querySelector(
				'[data-question-kind="sandbox_root_grant"]',
			),
		).toBeTruthy();
		expect(
			grantView.container.querySelector('[data-sandbox-option="grant_once"]')
				?.textContent,
		).toContain("Recommended");
		expect(
			grantView.container.querySelector('[data-sandbox-option="grant_thread"]'),
		).toBeTruthy();
		expect(
			grantView.container.querySelector('[data-sandbox-option="deny"]'),
		).toBeTruthy();
		await fireEvent.click(screen.getByRole("radio", { name: /This thread/ }));
		await fireEvent.click(screen.getByRole("button", { name: "Submit" }));
		expect(onSubmitGrant).toHaveBeenCalledWith(typedGrant, [
			{ picked: ["grant_thread"], other: "" },
		]);
	});
});
